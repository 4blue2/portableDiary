package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"portablediary/internal/crypt"
	"portablediary/internal/live"
	"portablediary/internal/spell"
	"portablediary/internal/vault"
)

var errLocked = codedError{"locked", errors.New("the diary is locked")}

type credential struct {
	Kind    string `json:"kind"`
	Secret  []byte `json:"secret"` // base64, so it can be wiped after use
	KeyFile []byte `json:"keyfile"`
}

func (c credential) get() vault.Credential {
	if c.Kind != vault.KindRecovery {
		c.Kind = vault.KindPass
	}
	return vault.Credential{Kind: c.Kind, Secret: c.Secret, KeyFile: c.KeyFile}
}

func (c credential) wipe() { crypt.Wipe(c.Secret); crypt.Wipe(c.KeyFile) }

// seg is a piece of an entry on its way to or from the editor: readable text,
// or a sentence sealed by live encryption.
type seg struct {
	Plain string `json:"p,omitempty"`
	Token string `json:"s,omitempty"`
	Len   int    `json:"n,omitempty"` // UTF-16 length of the sealed text
	Soft  bool   `json:"soft,omitempty"`
	Bad   bool   `json:"bad,omitempty"` // a word in the sealed text may be misspelled
}

// speller returns the checker the user has chosen, or false if it is off.
func speller(v *vault.Vault) (spell.Speller, bool) {
	region, on := map[string]byte{"en": spell.US | spell.UK, "us": spell.US, "uk": spell.UK}[v.Settings().Spell]
	return spell.Speller{Region: region, Own: v.Words()}, on
}

func (s *Server) sealText(t string) (string, error) {
	s.mu.Lock()
	k := s.sealer
	s.mu.Unlock()
	if k.Bytes() == nil {
		return "", errLocked
	}
	b, err := crypt.Seal(k.Bytes(), "live", []byte(t), 32)
	return base64.RawStdEncoding.EncodeToString(b), err
}

func (s *Server) openText(token string) (string, error) {
	s.mu.Lock()
	k := s.sealer
	s.mu.Unlock()
	if k.Bytes() == nil {
		return "", errLocked
	}
	b, err := base64.RawStdEncoding.DecodeString(token)
	if err != nil {
		return "", crypt.ErrOpen
	}
	p, err := crypt.Open(k.Bytes(), "live", b)
	defer crypt.Wipe(p)
	return string(p), err
}

func (s *Server) segs(v *vault.Vault, text string, sealed bool) ([]seg, error) {
	if text == "" {
		return []seg{}, nil
	}
	if !sealed {
		return []seg{{Plain: text}}, nil
	}
	var out []seg
	sp, on := speller(v)
	for _, g := range live.Split(text) {
		if g.Plain {
			out = append(out, seg{Plain: g.Text})
			continue
		}
		t, err := s.sealText(g.Text)
		if err != nil {
			return nil, err
		}
		out = append(out, seg{Token: t, Len: len(utf16.Encode([]rune(g.Text))), Soft: g.Soft, Bad: on && len(sp.Check(g.Text)) > 0})
	}
	return out, nil
}

func (s *Server) join(in []seg) (string, error) {
	var b strings.Builder
	for _, g := range in {
		if g.Token == "" {
			b.WriteString(g.Plain)
			continue
		}
		t, err := s.openText(g.Token)
		if err != nil {
			return "", err
		}
		b.WriteString(t)
	}
	return b.String(), nil
}

// disguise replaces text with random characters for the lists that are shown
// while live encryption is on.
func disguise(t string) string {
	n := len([]rune(t))
	r := []byte(base64.RawStdEncoding.EncodeToString(crypt.Random(n + 1)))
	for i := 5; i < n; i += 6 {
		r[i] = ' '
	}
	return string(r[:n])
}

func (s *Server) opened(v *vault.Vault, recovery bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.v = v
	s.sealer = crypt.NewSecret(crypt.Random(crypt.MasterSize))
	s.viaRecovery = recovery
	s.active = time.Now()
}

func (s *Server) status() any {
	s.mu.Lock()
	v, why := s.v, s.why
	s.mu.Unlock()
	info := vault.Inspect(s.Dir)
	state := "locked"
	switch {
	case v != nil:
		state = "open"
	case !info.Exists:
		state = "new"
	}
	out := map[string]any{"state": state, "info": info, "version": s.Version, "dir": s.Dir, "today": time.Now().Format("2006-01-02"), "why": why, "fresh": s.Fresh}
	if v == nil {
		return out
	}
	out["settings"] = v.Settings()
	out["readonly"] = v.ReadOnly()
	out["problems"] = v.Problems()
	out["checking"] = v.Checking()
	s.mu.Lock()
	out["viaRecovery"] = s.viaRecovery
	s.mu.Unlock()
	if last := v.LastUpdated(); last > time.Now().Add(36*time.Hour).Unix() {
		out["clock"] = "This computer says it is " + time.Now().Format("2 January 2006") + ", but your last entry was saved on " + time.Unix(last, 0).Format("2 January 2006") + ". Its clock may be wrong, so check the date before you write."
	}
	return out
}

func (s *Server) call(m string, p json.RawMessage) (any, error) {
	switch m { // calls that work without an open diary
	case "status":
		return s.status(), nil
	case "touch":
		return true, nil
	case "lock":
		s.lock("you")
		return true, nil
	case "quit":
		s.lock("quit")
		time.AfterFunc(300*time.Millisecond, s.Quit)
		return true, nil
	case "browse":
		in, err := decode[struct {
			Path string `json:"path"`
		}](p)
		if err != nil {
			return nil, err
		}
		return browse(in.Path, s.Dir)
	}
	s.mu.Lock()
	v := s.v
	s.mu.Unlock()
	if v == nil {
		return s.callLocked(m, p)
	}
	out, err := s.callOpen(v, m, p)
	if err != nil {
		s.mu.Lock()
		if s.v != v { // locked meanwhile
			err = errLocked
		}
		s.mu.Unlock()
	}
	return out, err
}

func (s *Server) callLocked(m string, p json.RawMessage) (any, error) {
	switch m {
	case "create":
		in, err := decode[struct {
			credential
			Strength string `json:"strength"`
			Recovery bool   `json:"recovery"`
		}](p)
		if err != nil {
			return nil, err
		}
		defer in.wipe()
		v, code, err := vault.Create(s.Dir, in.get(), in.Strength, in.Recovery)
		if err != nil {
			return nil, err
		}
		s.opened(v, false)
		return map[string]string{"code": code}, nil
	case "unlock":
		in, err := decode[credential](p)
		if err != nil {
			return nil, err
		}
		defer in.wipe()
		v, err := vault.Unlock(s.Dir, in.get())
		if err != nil {
			return nil, err
		}
		s.opened(v, in.Kind == vault.KindRecovery)
		return true, nil
	case "restore":
		in, err := decode[struct {
			Path string `json:"path"`
		}](p)
		if err != nil {
			return nil, err
		}
		return true, vault.Restore(in.Path, s.Dir)
	}
	return nil, errLocked
}

type dayIn struct {
	Date string `json:"date"`
	Live bool   `json:"live"`
	Segs []seg  `json:"segs"`
}

func (s *Server) callOpen(v *vault.Vault, m string, p json.RawMessage) (any, error) {
	switch m {
	case "list":
		in, err := decode[dayIn](p)
		if err != nil {
			return nil, err
		}
		days := v.List()
		if in.Live {
			for i := range days {
				days[i].Title = disguise(days[i].Title)
			}
		}
		return days, nil

	case "load", "previous":
		in, err := decode[dayIn](p)
		if err != nil {
			return nil, err
		}
		var e *vault.Entry
		var fallback bool
		if m == "load" {
			e, fallback, err = v.Get(in.Date)
		} else {
			e, err = v.Previous(in.Date)
		}
		if err != nil {
			return nil, err
		}
		segs, err := s.segs(v, e.Text, in.Live)
		if err != nil {
			return nil, err
		}
		return map[string]any{"segs": segs, "updated": e.Updated, "fallback": fallback}, nil

	case "save":
		in, err := decode[dayIn](p)
		if err != nil {
			return nil, err
		}
		text, err := s.join(in.Segs)
		if err != nil {
			return nil, err
		}
		d, err := v.Put(in.Date, text)
		if err != nil {
			return nil, err
		}
		if d == nil {
			d = &vault.Day{}
		}
		return map[string]any{"words": d.Words, "updated": d.Updated}, nil

	case "delete":
		in, err := decode[dayIn](p)
		if err != nil {
			return nil, err
		}
		return true, v.Delete(in.Date)

	case "seal":
		in, err := decode[struct{ T []string }](p)
		if err != nil {
			return nil, err
		}
		out := make([]seg, len(in.T))
		sp, on := speller(v)
		for i, t := range in.T {
			if out[i].Token, err = s.sealText(t); err != nil {
				return nil, err
			}
			out[i].Bad = on && len(sp.Check(t)) > 0
		}
		return out, nil

	case "spell": // which words in these lines are misspelled
		in, err := decode[struct{ T []string }](p)
		if err != nil {
			return nil, err
		}
		out := make([][]int, len(in.T))
		sp, on := speller(v)
		for i, t := range in.T {
			if out[i] = []int{}; on {
				out[i] = sp.Check(t)
			}
		}
		return out, nil

	case "doubtful": // whether sealed sentences still contain a mistake
		in, err := decode[struct{ S []string }](p)
		if err != nil {
			return nil, err
		}
		out := make([]bool, len(in.S))
		sp, on := speller(v)
		for i, t := range in.S {
			text, err := s.openText(t)
			if err != nil {
				return nil, err
			}
			out[i] = on && len(sp.Check(text)) > 0
		}
		return out, nil

	case "suggest":
		in, err := decode[struct{ W string }](p)
		if err != nil {
			return nil, err
		}
		sp, _ := speller(v)
		return sp.Suggest(in.W), nil

	case "learn", "forget":
		in, err := decode[struct{ W string }](p)
		if err != nil {
			return nil, err
		}
		return true, v.Learn(in.W, m == "learn")

	case "words":
		return append([]string{}, v.Words()...), nil

	case "open":
		in, err := decode[struct{ S []string }](p)
		if err != nil {
			return nil, err
		}
		out := make([]string, len(in.S))
		for i, t := range in.S {
			if out[i], err = s.openText(t); err != nil {
				return nil, err
			}
		}
		return out, nil

	case "search":
		in, err := decode[struct {
			Words string `json:"words"`
			Dates string `json:"dates"`
			Live  bool   `json:"live"`
		}](p)
		if err != nil {
			return nil, err
		}
		from, to, err := vault.ParseDates(in.Dates, time.Now())
		if err != nil {
			return nil, err
		}
		hits, err := v.Search(in.Words, from, to)
		if err != nil {
			return nil, err
		}
		total := len(hits)
		hits = hits[:min(total, 300)]
		if in.Live {
			for _, h := range hits {
				for _, sn := range h.Snips {
					for i := range sn {
						if !sn[i].Hit {
							sn[i].Text = disguise(sn[i].Text)
						}
					}
				}
			}
		}
		return map[string]any{"hits": hits, "total": total, "from": from, "to": to}, nil

	case "settings":
		in, err := decode[vault.Settings](p)
		if err != nil {
			return nil, err
		}
		if err := v.SetSettings(in); err != nil {
			return nil, err
		}
		return v.Settings(), nil

	case "newer": // whether a new version lies where the last one came from
		out := map[string]any{"version": s.Version, "can": s.Home != "" && !v.ReadOnly(), "installed": s.Installed}
		if p := s.newer(v.Settings().Updates); p != nil {
			out["found"], out["path"] = p.Version, p.Path
			p.Close()
		}
		return out, nil

	case "update":
		in, err := decode[struct {
			Path string `json:"path"`
		}](p)
		if err != nil {
			return nil, err
		}
		return s.update(v, in.Path)

	case "verify":
		n, problems, err := v.Verify()
		return map[string]any{"checked": n, "problems": problems}, err

	case "backup":
		in, err := decode[struct {
			Path string `json:"path"`
		}](p)
		if err != nil {
			return nil, err
		}
		return v.Backup(in.Path)

	case "merge":
		in, err := decode[struct {
			credential
			Path string `json:"path"`
		}](p)
		if err != nil {
			return nil, err
		}
		defer in.wipe()
		return v.Merge(in.Path, in.get())

	case "export":
		in, err := decode[struct {
			credential
			Path string `json:"path"`
		}](p)
		if err != nil {
			return nil, err
		}
		defer in.wipe()
		if err := s.confirm(v, in.credential, false); err != nil {
			return nil, err
		}
		root, n, err := v.Export(in.Path)
		return map[string]any{"path": root, "days": n}, err

	case "newcode":
		in, err := decode[credential](p)
		if err != nil {
			return nil, err
		}
		defer in.wipe()
		if err := s.confirm(v, in, true); err != nil {
			return nil, err
		}
		code, err := v.NewRecoveryCode()
		return map[string]string{"code": code}, err

	case "changepass":
		in, err := decode[struct {
			Old      credential `json:"old"`
			New      credential `json:"new"`
			Strength string     `json:"strength"`
			Recovery bool       `json:"recovery"`
		}](p)
		if err != nil {
			return nil, err
		}
		defer in.Old.wipe()
		defer in.New.wipe()
		if err := s.confirm(v, in.Old, true); err != nil {
			return nil, err
		}
		code, err := v.ChangePassphrase(in.New.get(), in.Strength, in.Recovery)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.viaRecovery = false
		s.mu.Unlock()
		return map[string]string{"code": code}, nil
	}
	return nil, errors.New("unknown request")
}

// confirm asks for the passphrase again before sensitive actions, so nobody can
// use a diary that was left open to take it over. Someone who came in with the
// recovery code has already shown the stronger secret.
func (s *Server) confirm(v *vault.Vault, c credential, orRecovery bool) error {
	s.mu.Lock()
	via := s.viaRecovery
	s.mu.Unlock()
	if via && (orRecovery || len(c.Secret) == 0) {
		return nil
	}
	if err := v.CheckCredential(c.get()); err != nil {
		if errors.Is(err, vault.ErrWrongKey) {
			return errors.New("that is not the current passphrase")
		}
		return err
	}
	return nil
}

type place struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// browse lists folders and backup archives for the location picker.
func browse(p, dataDir string) (any, error) {
	home, _ := os.UserHomeDir()
	if p == "" {
		if p = home; p == "" {
			p = filepath.Dir(dataDir)
		}
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return nil, err
	}
	list, err := os.ReadDir(p)
	if err != nil {
		return nil, errors.New("that folder cannot be opened")
	}
	dirs, zips := []string{}, []string{}
	for _, d := range list {
		n := d.Name()
		if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "$") {
			continue
		}
		isDir := d.IsDir()
		if d.Type()&os.ModeSymlink != 0 {
			st, err := os.Stat(filepath.Join(p, n))
			isDir = err == nil && st.IsDir()
		}
		if isDir {
			dirs = append(dirs, n)
		} else if strings.HasSuffix(strings.ToLower(n), ".zip") {
			zips = append(zips, n)
		}
	}
	fold := func(l []string) {
		sort.Slice(l, func(i, j int) bool { return strings.ToLower(l[i]) < strings.ToLower(l[j]) })
	}
	fold(dirs)
	fold(zips)
	places := []place{{"This program", filepath.Dir(dataDir)}}
	for _, n := range []string{"", "Desktop", "Documents", "Downloads"} {
		if d := filepath.Join(home, n); home != "" && isDir(d) {
			if n == "" {
				n = "Home"
			}
			places = append(places, place{n, d})
		}
	}
	switch runtime.GOOS {
	case "windows":
		for c := 'A'; c <= 'Z'; c++ {
			if d := string(c) + `:\`; isDir(d) {
				places = append(places, place{string(c) + ":", d})
			}
		}
	case "darwin":
		places = append(places, under("/Volumes")...)
	default:
		u := os.Getenv("USER")
		places = append(append(places, under("/media/"+u)...), under("/run/media/"+u)...)
	}
	parent := filepath.Dir(p)
	if parent == p {
		parent = ""
	}
	return map[string]any{"path": p, "parent": parent, "dirs": dirs, "zips": zips, "places": places, "sep": string(filepath.Separator)}, nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func under(root string) (out []place) {
	list, _ := os.ReadDir(root)
	for _, d := range list {
		if p := filepath.Join(root, d.Name()); isDir(p) {
			out = append(out, place{d.Name(), p})
		}
	}
	return out
}
