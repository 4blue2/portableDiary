package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"portablediary/internal/crypt"
	"portablediary/internal/vault"
)

// client is what web/channel.js does, in Go.
type client struct {
	t        *testing.T
	url      string
	out, in  cipher.AEAD
	events   cipher.AEAD
	resume   []byte
	n        uint64
	lastBody []byte
}

func gcm(k []byte) cipher.AEAD { b, _ := aes.NewCipher(k); g, _ := cipher.NewGCM(b); return g }

func start(t *testing.T) (*Server, string, []byte) {
	t.Helper()
	s, err := New(filepath.Join(t.TempDir(), "diary"), "test", "0", fstest.MapFS{"index.html": {Data: []byte("hi")}, "secret.txt": {Data: []byte("x")}})
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve()
	t.Cleanup(func() { s.Quit(); s.ln.Close() })
	base, frag, _ := strings.Cut(s.URL(), "/#")
	secret, _ := base64.RawURLEncoding.DecodeString(frag)
	return s, base, secret
}

func hello(t *testing.T, url string, secret []byte) (*client, int) {
	t.Helper()
	own, _ := ecdh.P256().GenerateKey(rand.Reader)
	pub := own.PublicKey().Bytes()
	b, _ := json.Marshal(map[string][]byte{"pub": pub, "proof": proof(secret, "window", pub)})
	r, err := http.Post(url+"/hello", "", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, r.StatusCode
	}
	var a struct{ Pub, Proof []byte }
	json.NewDecoder(r.Body).Decode(&a)
	if !bytes.Equal(a.Proof, proof(secret, "core", pub, a.Pub)) {
		t.Fatal("the server did not prove itself")
	}
	peer, _ := ecdh.P256().NewPublicKey(a.Pub)
	shared, _ := own.ECDH(peer)
	salt := sha256.Sum256(append(bytes.Clone(pub), a.Pub...))
	k, _ := hkdf.Key(sha256.New, append(shared, secret...), salt[:], "portableDiary/channel", 128)
	return &client{t: t, url: url, out: gcm(k[:32]), in: gcm(k[32:64]), events: gcm(k[64:96]), resume: k[96:]}, 200
}

func (c *client) body(path, msg string) []byte {
	c.n++
	head := binary.BigEndian.AppendUint64(nil, c.n)
	return c.out.Seal(head, nonce(c.n), []byte(msg), []byte(path))
}

func (c *client) call(m string, p any) (json.RawMessage, string) {
	c.t.Helper()
	q, _ := json.Marshal(map[string]any{"m": m, "p": p})
	c.lastBody = c.body("/rpc", string(q))
	r, err := http.Post(c.url+"/rpc", "", bytes.NewReader(c.lastBody))
	if err != nil {
		c.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	plain, err := c.in.Open(nil, nonce(c.n), b, nil)
	if err != nil {
		c.t.Fatalf("%s: status %d, undecryptable reply", m, r.StatusCode)
	}
	var a struct {
		OK  json.RawMessage
		Err string
	}
	json.Unmarshal(plain, &a)
	return a.OK, a.Err
}

func (c *client) must(m string, p any) json.RawMessage {
	c.t.Helper()
	ok, e := c.call(m, p)
	if e != "" {
		c.t.Fatalf("%s: %s", m, e)
	}
	return ok
}

var secretPass = map[string]any{"kind": "passphrase", "secret": []byte("a long test passphrase")}

func TestOnlyOurWindowGetsIn(t *testing.T) {
	t.Parallel()
	_, url, secret := start(t)
	if _, code := hello(t, url, []byte("a wrong secret of the right size")); code != 403 {
		t.Fatalf("wrong secret: %d", code)
	}
	c, code := hello(t, url, secret)
	if code != 200 {
		t.Fatalf("right secret: %d", code)
	}
	if _, code := hello(t, url, secret); code != 403 {
		t.Fatalf("the one-time secret worked twice: %d", code)
	}
	c.must("status", nil)
	post := func(path string, body []byte) int {
		r, err := http.Post(url+path, "", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if post("/rpc", c.lastBody) != 403 {
		t.Fatal("a recorded request could be replayed")
	}
	if post("/live", c.body("/rpc", "live")) != 403 {
		t.Fatal("a request was accepted at another path")
	}
	bad := c.body("/rpc", `{"m":"status"}`)
	bad[len(bad)-1] ^= 1
	if post("/rpc", bad) != 403 || post("/rpc", nil) != 403 {
		t.Fatal("a forged request was accepted")
	}
	// A reload may reconnect once, and the old window is cut off.
	if _, code := hello(t, url, c.resume); code != 200 {
		t.Fatalf("resume: %d", code)
	}
	if _, code := hello(t, url, c.resume); code != 403 {
		t.Fatal("resume worked twice")
	}
	if post("/rpc", c.body("/rpc", `{"m":"status"}`)) != 403 {
		t.Fatal("the old window still works")
	}
}

func TestWebSitesCannotReachIt(t *testing.T) {
	t.Parallel()
	_, url, _ := start(t)
	get := func(path string, f func(*http.Request)) *http.Response {
		r, _ := http.NewRequest("GET", url+path, nil)
		if f != nil {
			f(r)
		}
		a, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		a.Body.Close()
		return a
	}
	ok := get("/", nil)
	if ok.StatusCode != 200 || !strings.Contains(ok.Header.Get("Content-Security-Policy"), "default-src 'none'") || ok.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", ok.StatusCode, ok.Header)
	}
	for name, a := range map[string]*http.Response{
		"rebinding": get("/", func(r *http.Request) { r.Host = "evil.example" }),
		"origin":    get("/", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }),
		"localhost": get("/", func(r *http.Request) { r.Host = "localhost" }),
	} {
		if a.StatusCode != 403 {
			t.Errorf("%s: %d", name, a.StatusCode)
		}
	}
	for _, p := range []string{"/secret.txt", "/../go.mod", "/nothing.js"} {
		if a := get(p, nil); a.StatusCode != 404 {
			t.Errorf("%s: %d", p, a.StatusCode)
		}
	}
}

func TestDiaryLife(t *testing.T) {
	t.Parallel()
	s, url, secret := start(t)
	c, _ := hello(t, url, secret)
	if _, e := c.call("list", nil); e == "" {
		t.Fatal("list worked without a diary")
	}
	c.must("create", secretPass)
	c.must("save", map[string]any{"date": "2026-12-24", "segs": []seg{{Plain: "Hello there. "}, {Plain: "Second one."}}})

	// Loaded with live encryption on, the page must not see the text.
	raw := c.must("load", map[string]any{"date": "2026-12-24", "live": true})
	if strings.Contains(string(raw), "Hello") {
		t.Fatalf("plain text sent to the page: %s", raw)
	}
	var got struct{ Segs []seg }
	json.Unmarshal(raw, &got)
	if len(got.Segs) != 3 || got.Segs[0].Len != len("Hello there.") {
		t.Fatalf("%+v", got)
	}
	// Saving the sealed pieces again gives the same text.
	c.must("save", map[string]any{"date": "2026-12-25", "segs": got.Segs})
	if raw = c.must("load", map[string]any{"date": "2026-12-25"}); !strings.Contains(string(raw), "Hello there. Second one.") {
		t.Fatalf("%s", raw)
	}
	raw = c.must("search", map[string]any{"words": "second", "live": true})
	if strings.Contains(string(raw), "Hello") || !strings.Contains(string(raw), "Second") {
		t.Fatalf("search while live: %s", raw)
	}
	raw = c.must("list", map[string]any{"live": true})
	if strings.Contains(string(raw), "Hello") {
		t.Fatalf("list while live: %s", raw)
	}
	// Taking over an open diary needs the passphrase.
	for _, m := range []string{"newcode", "savetext", "changepass"} {
		if _, e := c.call(m, map[string]any{"secret": []byte("guess"), "path": t.TempDir()}); !strings.Contains(e, "not the current passphrase") {
			t.Errorf("%s: %q", m, e)
		}
	}
	// Tokens die with the lock, even after unlocking again.
	c.must("lock", nil)
	if s.sealer != nil || s.v != nil {
		t.Fatal("still open after lock")
	}
	if _, e := c.call("open", map[string]any{"s": []string{got.Segs[0].Token}}); e == "" {
		t.Fatal("opened a sentence while locked")
	}
	if _, e := c.call("unlock", map[string]any{"kind": "passphrase", "secret": []byte("not the passphrase")}); e == "" {
		t.Fatal("wrong passphrase accepted")
	}
	c.must("unlock", secretPass)
	if _, e := c.call("open", map[string]any{"s": []string{got.Segs[0].Token}}); e == "" {
		t.Fatal("an old token still works")
	}
}

func TestClosingTheWindowEndsTheProgram(t *testing.T) {
	t.Parallel()
	s, url, secret := start(t)
	c, _ := hello(t, url, secret)
	c.must("create", secretPass)
	ctx, cancel := context.WithCancel(context.Background())
	r, _ := http.NewRequestWithContext(ctx, "POST", url+"/live", bytes.NewReader(c.body("/live", "live")))
	a, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	bufio.NewReader(a.Body).ReadString('\n')
	cancel()
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("still running")
	}
	if s.v != nil {
		t.Fatal("still open")
	}
}

// line opens the life line. cut breaks it, and next waits for an event.
func (c *client) line() (next func() string, cut func()) {
	c.t.Helper()
	ctx, cut := context.WithCancel(context.Background())
	r, _ := http.NewRequestWithContext(ctx, "POST", c.url+"/live", bytes.NewReader(c.body("/live", "live")))
	a, err := http.DefaultClient.Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	lines := bufio.NewReader(a.Body)
	return func() string {
		c.t.Helper()
		s, err := lines.ReadString('\n')
		if err != nil {
			c.t.Fatal(err)
		}
		b, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
		plain, err := c.events.Open(nil, nonce(binary.BigEndian.Uint64(b)), b[8:], nil)
		if err != nil {
			c.t.Fatal(err)
		}
		return string(plain)
	}, cut
}

// A browser cuts all connections of a page when it saves it. The window comes
// back at once, and must learn what it missed.
func TestTheWindowCanComeBack(t *testing.T) {
	t.Parallel()
	s, url, secret := start(t)
	c, _ := hello(t, url, secret)
	c.must("create", secretPass)
	_, cut := c.line()
	cut()
	next, cut := c.line()
	if e := next(); !strings.Contains(e, `"open":true`) {
		t.Error(e)
	}
	cut()
	c.must("lock", nil)
	next, cut = c.line()
	defer cut()
	if e := next(); !strings.Contains(e, `"open":false`) || !strings.Contains(e, `"why":"you"`) {
		t.Error("the window does not learn that the diary was locked:", e)
	}
	select {
	case <-s.Done():
		t.Fatal("the program ended, although the window was there")
	case <-time.After(5 * time.Second):
	}
	s.Quit()
	r, err := http.Post(url+"/rpc", "", bytes.NewReader(c.body("/rpc", `{"m":"status"}`)))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 403 {
		t.Error("a program that is ending must not look alive")
	}
}

// Locking gives the memory of the key back to the system. A sentence that is
// being encrypted right then must not reach for it.
func TestLockingWhileSentencesAreEncrypted(t *testing.T) {
	s := &Server{}
	for range 300 {
		s.mu.Lock()
		s.sealer = crypt.NewSecret(crypt.Random(crypt.MasterSize))
		s.mu.Unlock()
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for {
					token, err := s.sealText("This is one ordinary sentence.")
					if err == nil {
						_, err = s.openText(token)
					}
					if err != nil {
						if err.Error() != errLocked.Error() {
							t.Error(err)
						}
						return
					}
				}
			})
		}
		time.Sleep(200 * time.Microsecond)
		s.lock("you")
		wg.Wait()
	}
}

// The window is reloaded while the passphrase is being checked. The new window
// has not shown that it knows the passphrase, so for it the diary is locked.
func TestReloadWhileUnlocking(t *testing.T) { // not parallel: each unlock takes much memory
	s, url, secret := start(t)
	c, _ := hello(t, url, secret)
	c.must("create", secretPass)
	c.must("lock", nil)
	first := make(chan string)
	go func() { _, e := c.call("unlock", secretPass); first <- e }()
	for busy := 0; busy == 0; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		busy = s.busy
		s.mu.Unlock()
	}
	time.Sleep(20 * time.Millisecond)
	d, code := hello(t, url, c.resume)
	if code != 200 {
		t.Fatal(code)
	}
	// Even a passphrase that comes before the first one is dealt with is accepted.
	second := make(chan string)
	go func() { _, e := d.call("unlock", secretPass); second <- e }()
	if e := <-first; e != errLocked.Error() {
		t.Errorf("the old window got the diary: %q", e)
	}
	if e := <-second; e != "" {
		t.Errorf("the new window cannot unlock: %s", e)
	}
	d.must("list", nil)
}

func TestReloadedWindowStaysLocked(t *testing.T) { // not parallel: each unlock takes much memory
	s, url, secret := start(t)
	c, _ := hello(t, url, secret)
	c.must("create", secretPass)
	c.must("lock", nil)
	s.mu.Lock()
	locks := s.locks
	s.mu.Unlock()
	v, err := vault.Unlock(s.Dir, vault.Credential{Kind: vault.KindPass, Secret: []byte("a long test passphrase")})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := hello(t, url, c.resume)
	if s.opened(v, false, locks) == nil {
		t.Error("the diary opened for a window that never sent the passphrase")
	}
	if st := string(d.must("status", nil)); !strings.Contains(st, `"state":"locked"`) {
		t.Error(st)
	}
	d.must("unlock", secretPass) // it was closed properly, so this works
}

// The answer to an unlock can get lost on its way to the window, which then asks again.
func TestUnlockingTwice(t *testing.T) { // not parallel: each unlock takes much memory
	_, url, secret := start(t)
	c, _ := hello(t, url, secret)
	c.must("create", secretPass)
	if _, e := c.call("unlock", map[string]any{"kind": "passphrase", "secret": []byte("not the right passphrase")}); !strings.Contains(e, "does not open") {
		t.Errorf("a wrong passphrase: %q", e)
	}
	c.must("unlock", secretPass)
	c.must("list", nil)
}

func TestLocksWhenDriveIsPulled(t *testing.T) {
	t.Parallel()
	s, url, secret := start(t)
	c, _ := hello(t, url, secret)
	c.must("create", secretPass)
	s.mu.Lock()
	s.Dir += "-gone" // as if the stick was no longer there
	s.mu.Unlock()
	for range 80 {
		time.Sleep(100 * time.Millisecond)
		s.mu.Lock()
		v, why := s.v, s.why
		s.mu.Unlock()
		if v == nil {
			if why != "drive" {
				t.Fatal(why)
			}
			return
		}
	}
	t.Fatal("not locked")
}

func TestIdleSurvivesSleepAndClockChanges(t *testing.T) {
	t.Parallel()
	now := time.Now()
	if d := idle(now.Add(-time.Hour), now); d != time.Hour {
		t.Fatal(d)
	}
	// After sleep only the wall clock has moved on: strip the monotonic part.
	if d := idle(now, now.Round(0).Add(2*time.Hour)); d != 2*time.Hour {
		t.Fatal(d)
	}
}

func TestBrowse(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	os.Mkdir(filepath.Join(d, "sub"), 0o700)
	os.WriteFile(filepath.Join(d, "b.zip"), nil, 0o600)
	os.WriteFile(filepath.Join(d, "c.diary"), nil, 0o600)
	os.WriteFile(filepath.Join(d, "private.txt"), nil, 0o600)
	r, err := browse(d, filepath.Join(d, "diary"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), `"dirs":["sub"]`) || !strings.Contains(string(b), `"files":["b.zip","c.diary"]`) || strings.Contains(string(b), "private") {
		t.Fatal(string(b))
	}
}

func TestSpelling(t *testing.T) {
	_, url, secret := start(t)
	c, _ := hello(t, url, secret)
	want := func(m string, p any, res string) {
		t.Helper()
		if got, err := c.call(m, p); err != "" || string(got) != res {
			t.Errorf("%s %v: %s %q, want %s", m, p, got, err, res)
		}
	}
	if _, err := c.call("spell", map[string]any{"t": []string{"teh"}}); err == "" {
		t.Error("the checker works while the diary is locked")
	}
	if _, err := c.call("create", map[string]any{"kind": "passphrase", "secret": []byte("a long enough passphrase")}); err != "" {
		t.Fatal(err)
	}
	line := map[string]any{"t": []string{"I beleive Zorbas", "", "all good"}}
	want("spell", line, `[[2,9,10,16],[],[]]`)
	if got, _ := c.call("suggest", map[string]any{"w": "beleive"}); !strings.HasPrefix(string(got), `["believe"`) {
		t.Errorf("suggest: %s", got)
	}
	want("learn", map[string]any{"w": "Zorbas"}, `true`)
	want("words", nil, `["Zorbas"]`)
	want("spell", line, `[[2,9],[],[]]`)

	// A sealed sentence only tells that something in it is wrong.
	c.call("save", map[string]any{"date": "2026-12-24", "segs": []seg{{Plain: "I beleive. All good."}}})
	sealed := func(call string, p any) (bad []bool) {
		t.Helper()
		got, err := c.call(call, p)
		if err != "" || strings.Contains(string(got), "beleive") {
			t.Fatalf("%s: %s %s", call, got, err)
		}
		var list []seg
		if call == "load" {
			var r struct{ Segs []seg }
			json.Unmarshal(got, &r)
			list = r.Segs
		} else {
			json.Unmarshal(got, &list)
		}
		for _, g := range list {
			if g.Token != "" {
				bad = append(bad, g.Bad)
			}
		}
		return bad
	}
	load, seal := map[string]any{"date": "2026-12-24", "live": true}, map[string]any{"t": []string{"I beleive.", "All good."}}
	for _, got := range [][]bool{sealed("load", load), sealed("seal", seal)} {
		if len(got) != 2 || !got[0] || got[1] {
			t.Errorf("sealed sentences: %v", got)
		}
	}
	got, _ := c.call("seal", seal)
	var list []seg
	json.Unmarshal(got, &list)
	tokens := map[string]any{"s": []string{list[0].Token, list[1].Token}}
	want("doubtful", tokens, `[true,false]`)
	want("learn", map[string]any{"w": "beleive"}, `true`)
	want("doubtful", tokens, `[false,false]`)
	want("forget", map[string]any{"w": "beleive"}, `true`)
	c.call("settings", map[string]any{"spell": "off", "autolock": 5})
	want("spell", line, `[[],[],[]]`)
	if got := sealed("load", load); got[0] {
		t.Error("marked although the checker is off")
	}
	want("forget", map[string]any{"w": "Zorbas"}, `true`)
	want("words", nil, `[]`)
}
