// Package vault stores the diary: one encrypted file per day, plus an
// encrypted index. File names are keyed hashes, so the drive does not reveal
// which days were written about.
package vault

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"portablediary/internal/crypt"
)

const (
	bucket     = 4096    // every file size is a multiple of this
	maxText    = 8 << 20 // per day
	maxHistory = 64
	indexName  = "index.pde"
	shards     = "abcdefghijklmnopqrstuvwxyz234567"
)

// Settings are the user's preferences. They live inside the encrypted index.
type Settings struct {
	Theme    string `json:"theme"`
	AutoLock int    `json:"autolock"` // minutes, 0 = never
	Live     bool   `json:"live"`     // live sentence encryption
	Lag      bool   `json:"lag"`      // seal one sentence later
	Size     int    `json:"size"`     // text size in px
	Spell    string `json:"spell"`    // en (American and British), us, uk or off
	Updates  string `json:"updates"`  // where the last new version of the program was
	Exports  string `json:"exports"`  // where the diary was exported to last
}

func defaults() Settings { return Settings{Theme: "contrast", AutoLock: 5, Size: 16, Spell: "en"} }

func (s Settings) clean() Settings {
	d := defaults()
	if s.AutoLock < 0 || s.AutoLock > 240 {
		s.AutoLock = d.AutoLock
	}
	if s.Size < 12 || s.Size > 28 {
		s.Size = d.Size
	}
	if s.Theme == "" || len(s.Theme) > 20 {
		s.Theme = d.Theme
	}
	if len(s.Updates) > 4096 {
		s.Updates = ""
	}
	if len(s.Exports) > 4096 {
		s.Exports = ""
	}
	switch s.Spell {
	case "en", "us", "uk", "off":
	default:
		s.Spell = d.Spell
	}
	return s
}

// Day is what the index knows about one day.
type Day struct {
	Rev     uint64 `json:"r"`
	Words   int    `json:"w"`
	Chars   int    `json:"c"`
	Updated int64  `json:"u"`
	Title   string `json:"t"`
	Sum     string `json:"s"` // which version of the file this is
}

type index struct {
	Days     map[string]*Day   `json:"days"`
	Deleted  map[string]int64  `json:"deleted"`
	Settings Settings          `json:"settings"`
	Words    []string          `json:"words,omitempty"`    // the user's own dictionary, sorted
	Packs    map[string]string `json:"packs,omitempty"`    // shard -> file with its spare copies
	Replaced []string          `json:"replaced,omitempty"` // earlier generations, safe to remove
}

func newIndex() *index {
	return &index{Days: map[string]*Day{}, Deleted: map[string]int64{}, Packs: map[string]string{}, Settings: defaults()}
}

// Entry is one day of the diary.
type Entry struct {
	Date    string   `json:"d"`
	Rev     uint64   `json:"r"`
	Created int64    `json:"c"`
	Updated int64    `json:"u"`
	History []string `json:"h,omitempty"` // digests of earlier texts, for merging
	Text    string   `json:"t"`
}

func (e *Entry) day() *Day {
	d := &Day{Rev: e.Rev, Updated: e.Updated, Words: len(strings.Fields(e.Text)), Chars: len([]rune(e.Text))}
	for line := range strings.Lines(e.Text) {
		if line = strings.TrimSpace(line); line != "" {
			if r := []rune(line); len(r) > 90 {
				line = string(r[:89]) + "…"
			}
			d.Title = line
			break
		}
	}
	return d
}

// Problem is something the integrity check found.
type Problem struct {
	Date string `json:"date"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// store reads one generation of a diary from any file system: a folder, or the
// inside of an exported file.
type store struct {
	fsys   fs.FS
	head   *header
	master *crypt.Secret
}

func (s *store) name(date string) string {
	n := crypt.Name(s.master.Bytes(), date)
	return path.Join(s.head.Gen, n[:1], n)
}

func (s *store) open(name, label string) ([]byte, []byte, error) {
	raw, err := readCapped(s.fsys, name)
	if err != nil {
		return nil, nil, err
	}
	plain, err := crypt.Open(s.master.Bytes(), label, raw)
	return plain, raw, err
}

func entryLabel(name string) string { return "entry|" + path.Base(name) }

func decodeEntry(plain []byte) (*Entry, error) {
	defer crypt.Wipe(plain)
	var e Entry
	if err := json.Unmarshal(plain, &e); err != nil || !ValidDate(e.Date) {
		return nil, crypt.ErrOpen
	}
	return &e, nil
}

func (s *store) entry(name, ext string) (*Entry, []byte, error) {
	plain, raw, err := s.open(name+ext, entryLabel(name))
	if err != nil {
		return nil, nil, err
	}
	e, err := decodeEntry(plain)
	return e, raw, err
}

// names lists the entry files of this generation, without extension.
func (s *store) names(ext string) ([]string, error) {
	var out []string
	for _, c := range shards {
		dir := path.Join(s.head.Gen, string(c))
		list, err := fs.ReadDir(s.fsys, dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, f := range list {
			if n, ok := strings.CutSuffix(f.Name(), ext); ok && len(n) == 32 {
				out = append(out, path.Join(dir, n))
			}
		}
	}
	return out, nil
}

func (s *store) index() (*index, error) {
	plain, _, err := s.open(path.Join(s.head.Gen, indexName), "index")
	if err != nil {
		return nil, err
	}
	defer crypt.Wipe(plain)
	ix := newIndex()
	if err := json.Unmarshal(plain, ix); err != nil {
		return nil, crypt.ErrOpen
	}
	if ix.Days == nil {
		ix.Days = map[string]*Day{}
	}
	if ix.Deleted == nil {
		ix.Deleted = map[string]int64{}
	}
	if ix.Packs == nil {
		ix.Packs = map[string]string{}
	}
	ix.Settings = ix.Settings.clean()
	slices.Sort(ix.Words)
	return ix, nil
}

// openStore finds a header copy that the credential fits.
func openStore(fsys fs.FS, c Credential) (*store, error) {
	heads, err := readHeaders(fsys)
	if err != nil {
		return nil, err
	}
	for _, h := range heads {
		var master []byte
		if master, err = h.unwrap(c); err == nil {
			return &store{fsys: fsys, head: h, master: crypt.NewSecret(master)}, nil
		}
	}
	return nil, err
}

// Vault is an open diary.
type Vault struct {
	mu        sync.RWMutex
	store            // guarded by mu, replaced when the passphrase changes
	dir       string // on disk
	ix        *index
	dirty     bool
	flushed   time.Time
	cache     map[string][]byte // date -> ciphertext, so search never waits for a slow stick
	rotated   map[string]bool   // days whose previous version was saved this session
	stamped   map[string]bool   // days whose starting point is in the merge history
	problems  []Problem
	readOnly  bool
	lock      *os.File
	closed    bool
	checked   map[string]bool // days whose file was compared with the index
	packed    map[byte]int    // up-to-date packs, by shard
	stray     map[byte]bool   // shards with packs that the index does not know
	keepPacks bool            // some hold text that could not be put back yet
	stop      chan struct{}
	packs     chan struct{} // closed once the packs are in the cache
	loaded    chan struct{} // closed once every file is checked

	knownMu sync.Mutex
	known   map[string]string // date -> file name
}

// Info describes a diary without opening it.
type Info struct {
	Exists   bool   `json:"exists"`
	KeyFile  bool   `json:"keyfile"`
	Recovery bool   `json:"recovery"`
	Error    string `json:"error"`
}

// Inspect reports what is in dir.
func Inspect(dir string) Info {
	heads, err := readHeaders(os.DirFS(dir))
	if errors.Is(err, ErrNoVault) {
		return Info{}
	}
	if err != nil {
		return Info{Exists: true, Error: err.Error()}
	}
	p := heads[0].slot(KindPass)
	return Info{Exists: true, KeyFile: p != nil && p.KeyFile, Recovery: heads[0].slot(KindRecovery) != nil}
}

func newGen() string { return "e-" + crypt.Name(crypt.Random(crypt.MasterSize), "gen")[:10] }

// Create starts a new diary. If recovery is set, it also returns a one-time
// printable code that opens the diary without the passphrase.
func Create(dir string, c Credential, strength string, recovery bool) (*Vault, string, error) {
	if Inspect(dir).Exists {
		return nil, "", errors.New("there already is a diary in this folder")
	}
	if err := CheckPassphrase(c.Secret); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", err
	}
	if !Writable(dir) {
		return nil, "", ErrReadOnly
	}
	h := &header{Format: formatName, Version: version, ID: crypt.Random(16), Gen: newGen()}
	master := crypt.Random(crypt.MasterSize)
	defer crypt.Wipe(master)
	c.Kind = KindPass
	code, err := h.fill(c, strength, recovery, master)
	if err != nil {
		return nil, "", err
	}
	st := store{fsys: os.DirFS(dir), head: h, master: crypt.NewSecret(slices.Clone(master))}
	if err := st.makeDirs(dir); err != nil {
		return nil, "", err
	}
	if err := st.writeIndex(dir, newIndex()); err != nil {
		return nil, "", err
	}
	if err := writeHeader(dir, h); err != nil {
		return nil, "", err
	}
	v, err := start(dir, st)
	return v, code, err
}

func (h *header) fill(c Credential, strength string, recovery bool, master []byte) (string, error) {
	if err := h.wrap(c, strength, master); err != nil {
		return "", err
	}
	if !recovery {
		h.drop(KindRecovery)
		return "", nil
	}
	code := crypt.NewRecoveryCode()
	return code, h.wrap(Credential{Kind: KindRecovery, Secret: []byte(code)}, crypt.Standard, master)
}

func (s *store) makeDirs(dir string) error {
	for _, c := range shards {
		if err := os.MkdirAll(filepath.Join(dir, s.head.Gen, string(c)), 0o700); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) writeIndex(dir string, ix *index) error {
	plain, err := json.Marshal(ix)
	if err != nil {
		return err
	}
	defer crypt.Wipe(plain)
	raw, err := crypt.Seal(s.master.Bytes(), "index", plain, bucket)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, s.head.Gen, indexName), raw)
}

// Unlock opens an existing diary.
func Unlock(dir string, c Credential) (*Vault, error) {
	st, err := openStore(os.DirFS(dir), c)
	if err != nil {
		return nil, err
	}
	return start(dir, *st)
}

func start(dir string, st store) (_ *Vault, err error) {
	v := &Vault{store: st, dir: dir, cache: map[string][]byte{}, rotated: map[string]bool{}, stamped: map[string]bool{},
		flushed: time.Now(), checked: map[string]bool{}, packed: map[byte]int{}, stray: map[byte]bool{}, known: map[string]string{},
		stop: make(chan struct{}), packs: make(chan struct{}), loaded: make(chan struct{})}
	defer func() {
		if err != nil {
			v.master.Destroy()
			if v.lock != nil {
				v.lock.Close()
			}
		}
	}()
	v.readOnly = !Writable(dir)
	if !v.readOnly {
		if v.lock, err = os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600); err != nil {
			return nil, err
		}
		if err = lockFile(v.lock); err != nil {
			return nil, err
		}
		if err = v.tidy(); err != nil {
			return nil, err
		}
	}
	if err = v.loadIndex(); err != nil {
		return nil, err
	}
	go v.load()
	return v, nil
}

// tidy finishes or undoes whatever an interrupted earlier run left behind.
func (v *Vault) tidy() error {
	sweepImports(v.dir)
	// Both key file copies should be equal to the one that just worked.
	for _, name := range []string{headerFile, path.Join(v.head.Gen, headerCopy)} {
		if h, err := readHeader(v.fsys, name); err != nil || !sameHeader(h, v.head) {
			if err := writeHeader(v.dir, v.head); err != nil {
				return err
			}
			break
		}
	}
	// Other generations. Only remove what is provably unfinished (it has no
	// key file yet) or provably superseded (our index says so). Anything else
	// may be the only copy of somebody's days, so it stays.
	list, err := os.ReadDir(v.dir)
	if err != nil {
		return err
	}
	var replaced []string
	if ix, err := v.index(); err == nil {
		replaced = ix.Replaced
	}
	for _, d := range list {
		if !d.IsDir() || !genRe.MatchString(d.Name()) || d.Name() == v.head.Gen {
			continue
		}
		dir := filepath.Join(v.dir, d.Name())
		if !exists(filepath.Join(dir, headerCopy)) || slices.Contains(replaced, d.Name()) {
			os.RemoveAll(dir)
			continue
		}
		v.problems = append(v.problems, Problem{Kind: "other", Text: "The folder " + d.Name() + " holds another set of entries under a different passphrase. It was left alone. To see it, lock the diary and unlock it with that passphrase."})
	}
	if err := v.makeDirs(v.dir); err != nil {
		return err
	}
	// A complete temporary file means the rename was interrupted: keep it if
	// it is newer than what is there.
	tmps, err := v.names(".pde.tmp")
	if err != nil {
		return err
	}
	for _, n := range tmps {
		full := filepath.Join(v.dir, filepath.FromSlash(n))
		if t, _, err := v.entry(n, ".pde.tmp"); err == nil {
			if cur, _, err := v.entry(n, ".pde"); err != nil || cur.Rev < t.Rev {
				if err := rename(full+".pde.tmp", full+".pde"); err != nil {
					return err
				}
				continue
			}
		}
		os.Remove(full + ".pde.tmp")
	}
	return nil
}

// loadIndex reads the index and reconciles it with the files on the drive. It
// needs the lock, unless nobody else knows the vault yet.
func (v *Vault) loadIndex() error {
	ix, err := v.index()
	if err != nil {
		ix = newIndex()
		v.dirty = true
	}
	names, listErr := v.names(".pde")
	if listErr != nil {
		return listErr
	}
	if err != nil && len(names) > 0 {
		v.problems = append(v.problems, Problem{Kind: "index", Text: "The index was missing or damaged. It has been rebuilt from the entries."})
	}
	known := map[string]string{}
	for d := range ix.Days {
		known[v.nameOf(d)] = d
	}
	var unknown []string
	for _, n := range names {
		if known[n] == "" {
			unknown = append(unknown, n)
		}
	}
	// Written after the index was last saved, for example before a crash.
	var mu sync.Mutex
	parallel(len(unknown), func(i int) {
		e, raw, err := v.entry(unknown[i], ".pde")
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			v.problems = append(v.problems, Problem{Kind: "damaged", Text: "An unreadable file was found: " + path.Base(unknown[i]) + ".pde"})
			return
		}
		ix.Days[e.Date] = e.sealedDay(raw)
		v.cache[e.Date] = raw
		v.dirty = true
	})
	v.ix = ix
	v.rescueLocked()
	return nil
}

// load works in the background: it warms the search cache from the packs, then
// checks every single file against the index.
func (v *Vault) load() {
	defer close(v.loaded)
	v.loadPacks()
	close(v.packs)
	v.mu.RLock()
	dates := v.datesLocked()
	v.mu.RUnlock()
	parallel(len(dates), func(i int) {
		select {
		case <-v.stop:
			return
		default:
		}
		v.checkDay(dates[i])
	})
}

func (v *Vault) checkDay(date string) {
	v.mu.RLock()
	d := v.ix.Days[date]
	if v.closed || v.checked[date] || d == nil {
		v.mu.RUnlock()
		return
	}
	n, spare := v.nameOf(date), v.cache[date]
	var e *Entry
	raw, err := readCapped(v.fsys, n+".pde")
	same := err == nil && spare != nil && bytes.Equal(raw, spare)
	if err == nil && !same {
		e, raw, err = v.entry(n, ".pde")
	}
	v.mu.RUnlock()

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed || v.ix.Days[date] != d {
		return // changed meanwhile
	}
	v.checked[date] = true
	p := Problem{Date: date}
	switch {
	case same:
		return
	case errors.Is(err, fs.ErrNotExist):
		p.Kind, p.Text = "missing", "The file for this day has disappeared from the drive."
	case err != nil:
		p.Kind, p.Text = "damaged", "The file for this day is damaged or was tampered with."
	case e.Date != date:
		p.Kind, p.Text = "damaged", "The file for this day belongs to another day."
	case e.Rev < d.Rev:
		p.Kind, p.Text = "rollback", "The file for this day is older than the index says. Someone may have replaced it with an old copy."
	default:
		if sum(raw) != d.Sum { // saved after the index, for example before a crash
			v.ix.Days[date] = e.sealedDay(raw)
			v.dirty = true
			delete(v.packed, path.Base(n)[0]) // the spare copy is behind, too
		}
		v.cache[date] = raw
		return
	}
	if spare != nil && v.repairLocked(date) {
		p.Kind, p.Text = "repaired", p.Text+" It has been repaired from the spare copy, and nothing is lost."
	} else if spare == nil && p.Kind == "rollback" {
		v.cache[date] = raw // the best there is
	} else if spare == nil {
		if _, _, err := v.entry(n, ".old"); err == nil {
			p.Text += " The previous version is still there."
		}
	}
	v.problems = append(v.problems, p)
}

func parallel(n int, f func(int)) {
	workers := min(n, max(2, runtime.NumCPU()))
	next := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range next {
				f(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

func (v *Vault) datesLocked() []string {
	out := make([]string, 0, len(v.ix.Days))
	for d := range v.ix.Days {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// ReadOnly reports whether the drive is write-protected.
func (v *Vault) ReadOnly() bool { return v.readOnly }

// ListedDay is a Day with its date.
type ListedDay struct {
	Date    string `json:"date"`
	Words   int    `json:"words"`
	Title   string `json:"title"`
	Updated int64  `json:"updated"`
}

// List returns all days that have text, oldest first.
func (v *Vault) List() []ListedDay {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := []ListedDay{}
	if v.closed {
		return out
	}
	for _, d := range v.datesLocked() {
		if e := v.ix.Days[d]; e.Chars > 0 {
			out = append(out, ListedDay{d, e.Words, e.Title, e.Updated})
		}
	}
	return out
}

// LastUpdated is the time of the most recent change, to spot a wrong clock.
func (v *Vault) LastUpdated() int64 {
	v.mu.RLock()
	defer v.mu.RUnlock()
	var last int64
	for _, d := range v.ix.Days {
		last = max(last, d.Updated)
	}
	return last
}

// Problems returns what the integrity check has found so far.
func (v *Vault) Problems() []Problem {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return append([]Problem{}, v.problems...)
}

var errClosed = errors.New("the diary is locked")

// getLocked returns the current entry of a day, or nil if there is none. If
// the current file is unreadable it falls back to the previous version.
func (v *Vault) getLocked(date string) (e *Entry, raw []byte, fallback bool, err error) {
	n := v.nameOf(date)
	if raw = v.cache[date]; raw != nil {
		if plain, err := crypt.Open(v.master.Bytes(), entryLabel(n), raw); err == nil {
			e, err = decodeEntry(plain)
			return e, raw, false, err
		}
	}
	if e, raw, err = v.entry(n, ".pde"); err == nil {
		return e, raw, false, nil
	}
	missing := errors.Is(err, fs.ErrNotExist)
	if missing && v.ix.Days[date] == nil {
		return nil, nil, false, nil
	}
	if old, _, oldErr := v.entry(n, ".old"); oldErr == nil {
		return old, nil, true, nil
	}
	if missing {
		return nil, nil, false, nil
	}
	return nil, nil, false, err
}

// Get returns the text of a day. The second result is true if the current
// version was unreadable and this is the previous one.
func (v *Vault) Get(date string) (*Entry, bool, error) {
	if !ValidDate(date) {
		return nil, false, errBadDate
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.closed {
		return nil, false, errClosed
	}
	e, _, fb, err := v.getLocked(date)
	if err != nil {
		return nil, false, fmt.Errorf("the entry for %s cannot be read: %w", date, err)
	}
	if e == nil {
		e = &Entry{Date: date}
	}
	return e, fb, nil
}

// Previous returns the version of a day from before this session, if any.
func (v *Vault) Previous(date string) (*Entry, error) {
	if !ValidDate(date) {
		return nil, errBadDate
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.closed {
		return nil, errClosed
	}
	e, _, err := v.entry(v.name(date), ".old")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("there is no earlier version of this day")
	}
	return e, err
}

// Put stores the text of a day.
func (v *Vault) Put(date, text string) (*Day, error) {
	if !ValidDate(date) {
		return nil, errBadDate
	}
	text = strings.ToValidUTF8(strings.ReplaceAll(text, "\r\n", "\n"), "\uFFFD")
	if len(text) > maxText {
		return nil, errors.New("one day can hold up to 8 MB of text")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.putLocked(date, text, nil, 0)
}

func (v *Vault) putLocked(date, text string, extraHistory []string, updated int64) (*Day, error) {
	if v.closed {
		return nil, errClosed
	}
	if v.readOnly {
		return nil, ErrReadOnly
	}
	cur, raw, fallback, err := v.getLocked(date)
	if err != nil {
		cur = nil // unreadable: keep .old as it is and write a fresh file
	}
	if cur == nil && text == "" && err == nil {
		return &Day{}, nil
	}
	if cur != nil && !fallback && cur.Text == text {
		return v.ix.Days[date], nil
	}
	now := time.Now().Unix()
	if updated == 0 {
		updated = now
	}
	e := &Entry{Date: date, Rev: 1, Created: now, Updated: updated, Text: text}
	if d := v.ix.Days[date]; d != nil {
		e.Rev = d.Rev + 1
	}
	if cur != nil {
		e.Rev = max(e.Rev, cur.Rev+1)
		e.Created = cur.Created
		e.History = cur.History
		// Copies are made between sessions or by Export, so those are the
		// versions a merge has to recognise. Not every autosave.
		if !v.stamped[date] {
			e.History = append([]string{digest(cur.Text)}, cur.History...)
		}
	}
	e.History = append(e.History, extraHistory...)
	e.History = e.History[:min(len(e.History), maxHistory)]

	full := filepath.Join(v.dir, filepath.FromSlash(v.name(date)))
	// Keep the version from before this session. Also keep the current one if
	// most of it is about to vanish, which may well be an accident.
	shrinks := cur != nil && len(cur.Text) > 200 && len(text) < len(cur.Text)/2
	if raw != nil && cur.Text != "" && (!v.rotated[date] || shrinks) {
		if err := writeFile(full+".old", raw); err != nil {
			return nil, friendly(err)
		}
	}
	sealed, err := v.sealEntry(e)
	if err != nil {
		return nil, err
	}
	if err := writeFile(full+".pde", sealed); err != nil {
		return nil, friendly(err)
	}
	v.rotated[date], v.stamped[date] = true, true
	v.cache[date] = sealed
	delete(v.packed, path.Base(v.nameOf(date))[0])
	v.checked[date] = true
	d := e.sealedDay(sealed)
	v.ix.Days[date] = d
	delete(v.ix.Deleted, date)
	v.problems = slices.DeleteFunc(v.problems, func(p Problem) bool { return p.Date == date })
	v.dirty = true
	// The index can always be rebuilt, so spare the stick some writes.
	if time.Since(v.flushed) > 20*time.Second {
		if err := v.flushLocked(); err != nil {
			return nil, friendly(err)
		}
	}
	return d, nil
}

func (s *store) sealEntry(e *Entry) ([]byte, error) {
	plain, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	defer crypt.Wipe(plain)
	return crypt.Seal(s.master.Bytes(), entryLabel(s.name(e.Date)), plain, bucket)
}

func digest(text string) string {
	h := sha256.Sum256([]byte(text))
	return base64.RawStdEncoding.EncodeToString(h[:9])
}

func friendly(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("the drive is gone. Plug it back in to keep writing")
	}
	return fmt.Errorf("could not save (is the drive full or write-protected?): %w", err)
}

// Delete removes a day for good, including its previous version.
func (v *Vault) Delete(date string) error {
	if !ValidDate(date) {
		return errBadDate
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return errClosed
	}
	if v.readOnly {
		return ErrReadOnly
	}
	full := filepath.Join(v.dir, filepath.FromSlash(v.name(date)))
	for _, ext := range []string{".pde", ".old", ".pde.tmp", ".old.tmp"} {
		if err := shred(full + ext); err != nil {
			return err
		}
	}
	if err := v.dropPack(date); err != nil {
		return err
	}
	delete(v.ix.Days, date)
	delete(v.cache, date)
	v.ix.Deleted[date] = time.Now().Unix()
	v.problems = slices.DeleteFunc(v.problems, func(p Problem) bool { return p.Date == date })
	v.dirty = true
	return v.flushLocked()
}

// Settings returns the preferences.
func (v *Vault) Settings() Settings {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.ix.Settings
}

// SetSettings stores the preferences.
func (v *Vault) SetSettings(s Settings) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return errClosed
	}
	if s = s.clean(); s == v.ix.Settings {
		return nil
	}
	v.ix.Settings = s
	v.dirty = true
	return v.flushLocked()
}

// Words returns the user's own dictionary. It is sorted and never modified.
func (v *Vault) Words() []string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.ix.Words
}

// Learn adds a word to the user's own dictionary, or removes it.
func (v *Vault) Learn(w string, keep bool) error {
	w = strings.TrimSpace(w)
	if w == "" || len(w) > 200 || strings.ContainsFunc(w, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return errors.New("only single words can be added to the dictionary")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return errClosed
	}
	if v.readOnly {
		return ErrReadOnly
	}
	at, known := slices.BinarySearch(v.ix.Words, w)
	switch {
	case known == keep:
		return nil
	case keep:
		v.ix.Words = slices.Insert(slices.Clone(v.ix.Words), at, w)
	default:
		v.ix.Words = slices.Delete(slices.Clone(v.ix.Words), at, at+1)
	}
	v.dirty = true
	return v.flushLocked()
}

func (v *Vault) flushLocked() error {
	if !v.dirty || v.readOnly {
		return nil
	}
	if err := v.writeIndex(v.dir, v.ix); err != nil {
		return err
	}
	v.dirty, v.flushed = false, time.Now()
	return nil
}

// Wait blocks until every file has been checked.
func (v *Vault) Wait() { <-v.loaded }

// Checking reports whether files are still being checked.
func (v *Vault) Checking() bool {
	select {
	case <-v.loaded:
		return false
	default:
		return true
	}
}

// Verify re-reads every file from the drive and reports what is wrong.
func (v *Vault) Verify() (checked int, problems []Problem, err error) {
	v.Wait()
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return 0, nil, errClosed
	}
	if err := v.flushLocked(); err != nil {
		v.mu.Unlock()
		return 0, nil, friendly(err)
	}
	v.problems, v.cache, v.checked, v.packed = nil, map[string][]byte{}, map[string]bool{}, map[byte]int{}
	err = v.loadIndex()
	dates := v.datesLocked()
	v.mu.Unlock()
	if err != nil {
		return 0, nil, err
	}
	v.loadPacks()
	parallel(len(dates), func(i int) { v.checkDay(dates[i]) })
	return len(dates), v.Problems(), nil
}

// Close saves the index, wipes the keys, and then brings the packs up to date.
func (v *Vault) Close() error {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return nil
	}
	var packs []packJob
	if !v.readOnly {
		packs = v.packsLocked()
	}
	err := v.flushLocked()
	if err != nil {
		packs = nil
	}
	v.closed = true
	close(v.stop)
	v.master.Destroy()
	v.ix, v.cache, v.known = newIndex(), nil, nil
	v.mu.Unlock()
	<-v.loaded
	writePacks(packs)
	if v.lock != nil {
		v.lock.Close() // last, so nobody opens the diary while it is written to
	}
	return err
}

// CheckPassphrase enforces a sensible minimum.
func CheckPassphrase(p []byte) error {
	if len([]rune(string(p))) < 12 {
		return errors.New("use at least 12 characters. A few random words work well")
	}
	return nil
}
