package vault

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"portablediary/internal/crypt"
)

const archiveRoot = "diary"

// fileRe matches everything that makes up a diary, apart from the spare copies.
var fileRe = regexp.MustCompile(`^(vault\.json|e-[a-z2-7]{10}/(key\.json|index\.pde)|e-[a-z2-7]{10}/[a-z2-7]/[a-z2-7]{32}\.(pde|old))$`)

// importing starts the name of a folder for a diary that is not complete yet.
const importing = ".import-"

func stamp() string { return time.Now().Format("2006-01-02-150405") }

func (v *Vault) outside(dst string) error {
	st, err := os.Stat(dst)
	if err != nil || !st.IsDir() {
		return errors.New("that folder does not exist")
	}
	home, _ := filepath.EvalSymlinks(v.dir)
	there, _ := filepath.EvalSymlinks(dst)
	home, _ = filepath.Abs(home)
	there, _ = filepath.Abs(there)
	if rel, err := filepath.Rel(home, there); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("choose a folder outside the diary's own data folder")
	}
	return nil
}

// Export writes the diary, still encrypted, into one file and reads it back to
// make sure it is good. The file goes into the folder to, or is called that. A
// failing drive must not keep the rest from being saved, so files that cannot
// be read are left out and counted.
func (v *Vault) Export(to string) (file string, lost int, err error) {
	dir, name := to, ""
	if st, err := os.Stat(to); strings.EqualFold(filepath.Ext(to), exportExt) && (err != nil || !st.IsDir()) {
		if err == nil {
			return "", 0, errors.New("there already is a file with that name")
		}
		dir, name = filepath.Split(to)
	}
	if err := v.outside(dir); err != nil {
		return "", 0, err
	}
	if !Writable(dir) {
		return "", 0, errors.New("nothing can be saved in that folder. Choose another one")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return "", 0, errClosed
	}
	if err := v.flushLocked(); err != nil {
		return "", 0, friendly(err)
	}
	if name == "" {
		name = "portableDiary-" + stamp() + exportExt
	}
	final := filepath.Join(dir, name)
	part := final + ".partial"
	os.Remove(part) // of an attempt that was interrupted
	n, lost, err := v.writeArchive(part)
	if err == nil {
		err = checkArchive(part, n)
	}
	if err == nil {
		err = rename(part, final)
	}
	if err != nil {
		os.Remove(part)
		return "", 0, fmt.Errorf("the export failed. Is the drive full, or was it removed? (%w)", err)
	}
	syncDir(dir)
	clear(v.stamped)
	return final, lost, nil
}

func (v *Vault) writeArchive(name string) (n, lost int, err error) {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return 0, 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	z := zip.NewWriter(f)
	err = fs.WalkDir(v.fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !fileRe.MatchString(p) {
			return err
		}
		if p != headerFile && !strings.HasPrefix(p, v.head.Gen+"/") {
			return nil // not part of the open diary
		}
		b, err := readCapped(v.fsys, p)
		if err != nil && strings.HasSuffix(p, ".json") {
			return err
		} else if err != nil {
			if strings.HasSuffix(p, ".pde") && path.Base(p) != indexName {
				lost++
			}
			return nil
		}
		// Ciphertext does not compress, so just store it.
		w, err := z.CreateHeader(&zip.FileHeader{Name: path.Join(archiveRoot, p), Method: zip.Store})
		if err != nil {
			return err
		}
		n++
		_, err = w.Write(b)
		return err
	})
	if err == nil && v.gone() {
		err = fs.ErrNotExist
	}
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		return n, lost, err
	}
	return n, lost, f.Sync()
}

func checkArchive(name string, want int) error {
	z, err := zip.OpenReader(name)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) != want {
		return errors.New("the archive is incomplete")
	}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, r) // verifies the checksum
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// Imported lists what an import did, by day.
type Imported struct {
	From       string   `json:"from"`
	Added      []string `json:"added"`
	Updated    []string `json:"updated"`
	Combined   []string `json:"combined"`
	Unreadable int      `json:"unreadable"`
	Same       int      `json:"same"`
}

var errVanished = errors.New("the other diary disappeared in the middle. Connect its drive again, and repeat the import")

// ImportNew copies a diary into dir, where there is none yet, and opens it. It
// keeps its passphrase. Until everything is there, dir does not count as a diary.
func ImportNew(dir string, from Source, c Credential) (_ *Vault, _ *Imported, err error) {
	if Inspect(dir).Exists {
		return nil, nil, errors.New("there already is a diary here. Open it first, and then import")
	}
	fsys, done, err := from.open()
	if err != nil {
		return nil, nil, err
	}
	defer done()
	other, err := unlockOther(fsys, c, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			other.master.Destroy()
		}
	}()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, friendly(err)
	}
	defer os.Remove(dir) // only works if it is still empty
	if !Writable(dir) {
		return nil, nil, ErrReadOnly
	}
	sweepImports(dir)
	work, err := os.MkdirTemp(dir, importing)
	if err != nil {
		return nil, nil, friendly(err)
	}
	defer os.RemoveAll(work)
	if err := other.copyTo(work); err != nil {
		return nil, nil, err
	}
	if err := writeHeader(work, other.head); err != nil {
		return nil, nil, friendly(err)
	}
	// This rename is the moment it becomes a diary: it has a key file inside.
	for _, n := range []string{other.head.Gen, headerFile} {
		if err := rename(filepath.Join(work, n), filepath.Join(dir, n)); err != nil {
			return nil, nil, friendly(err)
		}
	}
	syncDir(dir)
	v, err := start(dir, store{fsys: os.DirFS(dir), head: other.head, master: other.master})
	if err != nil {
		return nil, nil, err
	}
	// These places are on the computer that the diary comes from.
	set := v.Settings()
	set.Updates, set.Exports = "", ""
	_ = v.SetSettings(set)
	v.Wait()
	res := &Imported{From: from.Path, Added: []string{}, Updated: []string{}, Combined: []string{}}
	for _, d := range v.List() {
		res.Added = append(res.Added, d.Date)
	}
	for _, p := range v.Problems() {
		if p.Kind == "damaged" || p.Kind == "missing" {
			res.Unreadable++
		}
	}
	return v, res, nil
}

// sweepImports removes what an interrupted import left. Its source still exists.
func sweepImports(dir string) {
	list, _ := os.ReadDir(dir)
	for _, d := range list {
		if d.IsDir() && strings.HasPrefix(d.Name(), importing) {
			os.RemoveAll(filepath.Join(dir, d.Name()))
		}
	}
}

// copyTo writes the files of this diary to dir, except the key files. What
// cannot be read is left out: the spare copies may still have it, and otherwise
// the check after unlocking says what is missing.
func (s *store) copyTo(dir string) error {
	if err := s.makeDirs(dir); err != nil {
		return friendly(err)
	}
	files := []string{path.Join(s.head.Gen, indexName)}
	for _, c := range shards {
		in := path.Join(s.head.Gen, string(c))
		list, err := fs.ReadDir(s.fsys, in)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return errVanished
		}
		for _, f := range list {
			if n := path.Join(in, f.Name()); fileRe.MatchString(n) || packRe.MatchString(f.Name()) {
				files = append(files, n)
			}
		}
	}
	var failed atomic.Pointer[error]
	parallel(len(files), func(i int) {
		if failed.Load() != nil {
			return
		}
		read := readCapped
		if packRe.MatchString(path.Base(files[i])) {
			read = fs.ReadFile // these hold many days, and may be larger
		}
		b, err := read(s.fsys, files[i])
		if err != nil {
			return
		}
		if err := writeSynced(filepath.Join(dir, filepath.FromSlash(files[i])), b); err != nil {
			failed.Store(&err)
		}
	})
	if err := failed.Load(); err != nil {
		return friendly(*err)
	}
	if s.gone() {
		return errVanished
	}
	return nil
}

// gone reports whether the drive with this diary is not there any more.
func (s *store) gone() bool {
	_, err := readHeaders(s.fsys)
	return err != nil
}

// second looks for another copy of a day whose file is damaged: the same text
// among the spare copies, or else the previous version.
func (s *store) second(name string) (e *Entry, whole bool) {
	list, _ := fs.ReadDir(s.fsys, path.Dir(name))
	for _, f := range list {
		if !packRe.MatchString(f.Name()) {
			continue
		}
		b, _ := fs.ReadFile(s.fsys, path.Join(path.Dir(name), f.Name()))
		plain, err := crypt.Open(s.master.Bytes(), entryLabel(name), unpack(b)[path.Base(name)])
		if err != nil {
			continue
		}
		if t, err := decodeEntry(plain); err == nil && (e == nil || t.Updated > e.Updated) {
			e = t
		}
	}
	if e != nil {
		return e, true
	}
	e, _, _ = s.entry(name, ".old")
	return e, false
}

// Import brings in the days of another diary, such as the one on a stick.
// Nothing is ever lost: where both changed on their own, both texts are kept.
func (v *Vault) Import(from Source, c Credential) (*Imported, error) {
	if sameFolder(from.Path, v.dir) {
		return nil, errors.New("that is the diary you have open right now")
	}
	fsys, done, err := from.open()
	if err != nil {
		return nil, err
	}
	defer done()
	v.mu.RLock()
	if v.closed {
		v.mu.RUnlock()
		return nil, errClosed
	}
	ours := &store{head: v.head, master: crypt.NewSecret(slices.Clone(v.master.Bytes()))}
	v.mu.RUnlock()
	defer ours.master.Destroy()
	other, err := unlockOther(fsys, c, ours)
	if err != nil {
		return nil, err
	}
	defer other.master.Destroy()
	names, err := other.names(".pde")
	if err != nil {
		return nil, errVanished
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return nil, errClosed
	}
	if v.readOnly {
		return nil, ErrReadOnly
	}
	res := &Imported{From: from.Path, Added: []string{}, Updated: []string{}, Combined: []string{}}
	for _, n := range names {
		theirs, _, err := other.entry(n, ".pde")
		if err != nil {
			var whole bool
			if theirs, whole = other.second(n); !whole {
				res.Unreadable++
			}
			if theirs == nil {
				continue
			}
		}
		how, text := v.weighLocked(theirs)
		if how == same {
			res.Same++
			continue
		}
		if err := v.takeLocked(theirs, text); err != nil {
			return nil, err
		}
		list := map[outcome]*[]string{added: &res.Added, updated: &res.Updated, combined: &res.Combined}[how]
		*list = append(*list, theirs.Date)
	}
	for _, l := range [][]string{res.Added, res.Updated, res.Combined} {
		slices.Sort(l)
	}
	if ix, err := other.index(); err == nil && len(ix.Words) > 0 {
		all := append(slices.Clone(v.ix.Words), ix.Words...)
		slices.Sort(all)
		if all = slices.Compact(all); len(all) != len(v.ix.Words) {
			v.ix.Words, v.dirty = all, true
		}
	}
	if err := v.flushLocked(); err != nil {
		return nil, friendly(err)
	}
	if res.Unreadable > 0 && other.gone() {
		return nil, errVanished
	}
	return res, nil
}

type outcome int

const (
	same     outcome = iota // ours is the same or newer
	added                   // we do not have this day
	updated                 // theirs is a later version of ours
	combined                // both changed independently
)

// weighLocked compares a day from another copy with ours, and returns the text
// that the day should have.
func (v *Vault) weighLocked(theirs *Entry) (outcome, string) {
	if theirs.Text == "" || theirs.Updated <= v.ix.Deleted[theirs.Date] {
		return same, ""
	}
	mine, _, _, err := v.getLocked(theirs.Date)
	if err != nil {
		mine = nil
	}
	switch {
	case mine == nil || mine.Text == "" && !slices.Contains(mine.History, digest(theirs.Text)):
		return added, theirs.Text
	case mine.Text == theirs.Text, slices.Contains(mine.History, digest(theirs.Text)):
		return same, ""
	case slices.Contains(theirs.History, digest(mine.Text)): // also if something was taken out
		return updated, theirs.Text
	case strings.Contains(mine.Text, theirs.Text):
		return same, ""
	case strings.Contains(theirs.Text, mine.Text):
		return updated, theirs.Text
	}
	when := time.Unix(theirs.Updated, 0).Format("2006-01-02 15:04")
	return combined, strings.TrimRight(mine.Text, "\n") + "\n\n--- from the other copy, " + when + " ---\n\n" + theirs.Text
}

// takeLocked stores the text that weighLocked came up with.
func (v *Vault) takeLocked(theirs *Entry, text string) error {
	_, err := v.putLocked(theirs.Date, text, append([]string{digest(theirs.Text)}, theirs.History...), theirs.Updated)
	delete(v.stamped, theirs.Date)
	return err
}

// SaveText writes the whole diary as readable text files, sorted into folders by
// year and month. The result is not encrypted.
func (v *Vault) SaveText(dst string) (string, int, error) {
	if err := v.outside(dst); err != nil {
		return "", 0, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.closed {
		return "", 0, errClosed
	}
	root := filepath.Join(dst, "portableDiary-text-"+stamp())
	n := 0
	for _, d := range v.datesLocked() {
		e, _, _, err := v.getLocked(d)
		if err != nil {
			return root, n, fmt.Errorf("the entry for %s cannot be read: %w", d, err)
		}
		if e == nil || e.Text == "" {
			continue
		}
		t, _ := time.Parse(iso, d)
		dir := filepath.Join(root, t.Format("2006"), t.Format("01-January"))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return root, n, err
		}
		if err := os.WriteFile(filepath.Join(dir, d+".txt"), []byte(e.Text), 0o600); err != nil {
			return root, n, err
		}
		n++
	}
	if n == 0 {
		return "", 0, errors.New("the diary is empty")
	}
	return root, n, nil
}
