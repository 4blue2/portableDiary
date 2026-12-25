// Package server connects the window to the diary.
package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"portablediary/internal/crypt"
	"portablediary/internal/vault"
)

const maxBody = 32 << 20

// Server owns the open diary and the one window that may use it.
type Server struct {
	Dir     string
	Version string
	Keep    bool   // keep running without a window (for development)
	Home    string // the folder with the program, or empty if it cannot be updated
	Fresh   bool   // this version has just replaced an older one

	Installed bool // on the system, by a package or by hand, and updated there

	ln    net.Listener
	files fs.FS

	mu          sync.Mutex
	launch      []byte // one-time secret for the first window
	ch          *channel
	live        chan []byte // events for the current window
	liveN       int
	v           *vault.Vault
	sealer      *crypt.Secret // key for live encryption, dies with every lock
	viaRecovery bool
	active      time.Time
	busy        int
	locks       int    // how many times it was locked
	why         string // why the diary was locked last
	updated     bool   // a new version is in place and should be started

	opening sync.Mutex // held while a passphrase is checked, before mu

	connected chan struct{}
	conOnce   sync.Once
	done      chan struct{}
	doneOnce  sync.Once
}

// New starts listening on the loopback interface only.
func New(dir, version string, port string, files fs.FS) (*Server, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		return nil, err
	}
	return &Server{Dir: dir, Version: version, ln: ln, files: files, launch: crypt.Random(32),
		connected: make(chan struct{}), done: make(chan struct{}), active: time.Now()}, nil
}

// URL is the address for the window. The secret sits in the fragment, which
// browsers never send over the network, and works once.
func (s *Server) URL() string {
	return "http://" + s.ln.Addr().String() + "/#" + base64.RawURLEncoding.EncodeToString(s.launch)
}

// Connected is closed once a window has completed the handshake.
func (s *Server) Connected() <-chan struct{} { return s.connected }

// Done is closed when the program should end.
func (s *Server) Done() <-chan struct{} { return s.done }

// Updated reports whether the program should start again as a new version.
func (s *Server) Updated() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updated
}

// Quit locks the diary and ends the program.
func (s *Server) Quit() {
	s.lock("quit")
	s.doneOnce.Do(func() { close(s.done) })
}

// Serve handles requests until the listener closes.
func (s *Server) Serve() error {
	go s.watch()
	h := &http.Server{Handler: http.HandlerFunc(s.handle), ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 32 << 10}
	return h.Serve(s.ln)
}

var types = map[string]string{".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".woff2": "font/woff2", ".svg": "image/svg+xml"}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	addr := s.ln.Addr().String()
	// A foreign Host header means a web site is trying to reach us through DNS
	// tricks; a foreign Origin means one is trying it directly.
	if o := r.Header.Get("Origin"); r.Host != addr || o != "" && o != "http://"+addr {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch {
	case r.Method == http.MethodGet:
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		b, err := fs.ReadFile(s.files, name)
		if err != nil || types[path.Ext(name)] == "" {
			http.NotFound(w, r)
			return
		}
		h.Set("Content-Type", types[path.Ext(name)])
		w.Write(b)
	case r.Method != http.MethodPost:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	case r.URL.Path == "/hello":
		s.hello(w, r)
	case r.URL.Path == "/rpc":
		s.rpc(w, r)
	case r.URL.Path == "/live":
		s.stream(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) hello(w http.ResponseWriter, r *http.Request) {
	var in, out struct {
		Pub   []byte `json:"pub"`
		Proof []byte `json:"proof"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	var ch *channel
	err := errChannel
	if s.launch != nil {
		if ch, out.Pub, out.Proof, err = accept(s.launch, in.Pub, in.Proof); err == nil {
			s.launch = nil
		}
	}
	if err != nil && s.ch != nil && s.ch.resume != nil {
		if ch, out.Pub, out.Proof, err = accept(s.ch.resume, in.Pub, in.Proof); err == nil {
			s.ch.resume = nil
		}
	}
	if err != nil {
		s.mu.Unlock()
		http.Error(w, "this window is not allowed to open the diary", http.StatusForbidden)
		return
	}
	s.ch = ch
	s.active = time.Now()
	s.mu.Unlock()
	s.lock("reload") // a new window always starts locked
	s.conOnce.Do(func() { close(s.connected) })
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (s *Server) request(w http.ResponseWriter, r *http.Request) (*channel, uint64, []byte) {
	s.mu.Lock()
	ch := s.ch
	s.mu.Unlock()
	select {
	case <-s.done: // no answers from a program that is ending
		ch = nil
	default:
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err == nil && ch != nil {
		if n, plain, err := ch.open(r.URL.Path, b); err == nil {
			return ch, n, plain
		}
	}
	http.Error(w, "forbidden", http.StatusForbidden)
	return nil, 0, nil
}

// codedError carries a code the window reacts to.
type codedError struct {
	code string
	error
}

func (s *Server) rpc(w http.ResponseWriter, r *http.Request) {
	ch, n, plain := s.request(w, r)
	if ch == nil {
		return
	}
	var call struct {
		M string          `json:"m"`
		P json.RawMessage `json:"p"`
	}
	var res struct {
		OK   any    `json:"ok,omitempty"`
		Err  string `json:"err,omitempty"`
		Code string `json:"code,omitempty"`
	}
	err := json.Unmarshal(plain, &call)
	if err == nil {
		s.mu.Lock()
		s.active = time.Now()
		s.busy++
		s.mu.Unlock()
		res.OK, err = s.call(call.M, call.P)
		s.mu.Lock()
		s.active = time.Now()
		s.busy--
		s.mu.Unlock()
	}
	if err != nil {
		res.OK, res.Err = nil, err.Error()
		var c codedError
		if errors.As(err, &c) {
			res.Code = c.code
		}
	}
	b, err := json.Marshal(res)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	crypt.Wipe(plain)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write(ch.reply(n, b))
	crypt.Wipe(b)
}

// stream is the life line of the window: it carries events to it, and when it
// breaks and does not come back, the window is gone, so the diary is locked and
// the program ends.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	ch, _, _ := s.request(w, r)
	if ch == nil {
		return
	}
	events := make(chan []byte, 8)
	s.mu.Lock()
	s.live = events
	s.liveN++
	me := s.liveN
	// A window that comes back may have missed that the diary was locked.
	first, _ := json.Marshal(map[string]any{"e": "hello", "open": s.v != nil, "why": s.why})
	s.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain")
	send := func(b []byte) bool {
		_, err := io.WriteString(w, base64.StdEncoding.EncodeToString(ch.event(b))+"\n")
		return err == nil && http.NewResponseController(w).Flush() == nil
	}
	ok := send(first)
	for ok {
		select {
		case <-r.Context().Done():
			ok = false
		case <-s.done:
			return
		case b := <-events:
			ok = send(b)
		}
	}
	if s.Keep {
		s.lock("window closed")
		return
	}
	// Give the window a moment to come back: it may be reloading, or the browser
	// may have cut the line, as it does to save a page.
	time.Sleep(4 * time.Second)
	s.mu.Lock()
	gone := s.liveN == me
	s.mu.Unlock()
	if gone {
		s.Quit()
	}
}

func (s *Server) emit(e string, why string) {
	b, _ := json.Marshal(map[string]string{"e": e, "why": why})
	if s.live != nil {
		select {
		case s.live <- b:
		default:
		}
	}
}

// lock closes the diary and wipes its keys.
func (s *Server) lock(why string) {
	s.mu.Lock()
	v := s.v
	s.v = nil
	s.locks++
	s.sealer.Destroy()
	s.sealer = nil
	s.viaRecovery = false
	if v != nil {
		s.why = why
		s.emit("locked", why)
	}
	s.mu.Unlock()
	if v != nil {
		v.Close()
		debug.FreeOSMemory() // collect what is left of decrypted text
	}
}

// watch locks the diary when it is idle or when the drive is pulled out.
func (s *Server) watch() {
	missing := 0
	for {
		select {
		case <-s.done:
			return
		case <-time.After(time.Second):
		}
		s.mu.Lock()
		v, active, busy := s.v, s.active, s.busy
		s.mu.Unlock()
		if v == nil || busy > 0 {
			missing = 0
			continue
		}
		if _, err := os.Stat(s.Dir); err != nil {
			if missing++; missing >= 2 {
				s.lock("drive")
			}
			continue
		}
		missing = 0
		if limit := time.Duration(v.Settings().AutoLock) * time.Minute; limit > 0 && idle(active, time.Now()) > limit {
			s.lock("idle")
		}
	}
}

// idle takes the larger of the two clocks: the monotonic one may stand still
// while a laptop sleeps, and the wall clock may be set back.
func idle(since, now time.Time) time.Duration {
	return max(now.Sub(since), now.Round(0).Sub(since.Round(0)))
}

func decode[T any](p json.RawMessage) (T, error) {
	var v T
	if len(bytes.TrimSpace(p)) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(p, &v); err != nil {
		return v, errors.New("malformed request")
	}
	return v, nil
}
