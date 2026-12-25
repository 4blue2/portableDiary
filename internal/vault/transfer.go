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
	"time"

	"portablediary/internal/crypt"
)

const archiveRoot = "diary"

var archiveRe = regexp.MustCompile(`^diary/(vault\.json|e-[a-z2-7]{10}/(key\.json|index\.pde)|e-[a-z2-7]{10}/[a-z2-7]/[a-z2-7]{32}\.(pde|old))$`)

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

// Backup writes the still-encrypted diary into one zip archive in dst and
// reads it back to make sure it is good.
func (v *Vault) Backup(dst string) (string, error) {
	if err := v.outside(dst); err != nil {
		return "", err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return "", errClosed
	}
	if err := v.flushLocked(); err != nil {
		return "", friendly(err)
	}
	final := filepath.Join(dst, "portableDiary-backup-"+stamp()+".zip")
	part := final + ".partial"
	n, err := v.writeArchive(part)
	if err == nil {
		err = checkArchive(part, n)
	}
	if err == nil {
		err = rename(part, final)
	}
	if err != nil {
		os.Remove(part)
		return "", fmt.Errorf("the backup failed: %w", err)
	}
	clear(v.stamped)
	return final, nil
}

func (v *Vault) writeArchive(name string) (n int, err error) {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	z := zip.NewWriter(f)
	err = fs.WalkDir(v.fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !archiveRe.MatchString(path.Join(archiveRoot, p)) {
			return err
		}
		if p != headerFile && !strings.HasPrefix(p, v.head.Gen+"/") {
			return nil // not part of the open diary
		}
		b, err := readCapped(v.fsys, p)
		if err != nil {
			return err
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
	if err != nil {
		return n, err
	}
	if err = z.Close(); err != nil {
		return n, err
	}
	return n, f.Sync()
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

// Restore unpacks a backup into dir, which must not contain a diary yet.
func Restore(archive, dir string) error {
	if Inspect(dir).Exists {
		return errors.New("there already is a diary here. Open it and use Merge instead")
	}
	z, err := zip.OpenReader(archive)
	if err != nil {
		return errors.New("that is not a readable backup file")
	}
	defer z.Close()
	var heads, rest []*zip.File
	for _, f := range z.File {
		if !archiveRe.MatchString(f.Name) || f.UncompressedSize64 > crypt.MaxPlain+1<<20 {
			continue // never write anything a diary would not contain
		}
		if strings.HasSuffix(f.Name, ".json") {
			heads = append(heads, f)
		} else {
			rest = append(rest, f)
		}
	}
	if len(heads) == 0 {
		return errors.New("there is no diary in that file")
	}
	// Key files last: until they are there, the folder does not count as a diary.
	for _, f := range append(rest, heads...) {
		r, err := f.Open()
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(r, crypt.MaxPlain+1<<20))
		r.Close()
		if err != nil {
			return errors.New("the backup file is damaged")
		}
		to := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(f.Name, archiveRoot+"/")))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := writeFile(to, b); err != nil {
			return friendly(err)
		}
	}
	return nil
}

// OpenCopy locates a diary in a folder or a backup archive.
func OpenCopy(p string) (fsys fs.FS, closer func(), err error) {
	st, err := os.Stat(p)
	if err != nil {
		return nil, nil, errors.New("nothing was found at that location")
	}
	if !st.IsDir() {
		z, err := zip.OpenReader(p)
		if err != nil {
			return nil, nil, errors.New("that is not a readable backup file")
		}
		sub, err := fs.Sub(z, archiveRoot)
		if err != nil {
			z.Close()
			return nil, nil, err
		}
		return sub, func() { z.Close() }, nil
	}
	for _, d := range []string{p, filepath.Join(p, archiveRoot)} {
		if Inspect(d).Exists {
			return os.DirFS(d), func() {}, nil
		}
	}
	return nil, nil, errors.New("there is no diary in that folder")
}

// MergeResult lists what a merge did, by day.
type MergeResult struct {
	Added      []string `json:"added"`
	Updated    []string `json:"updated"`
	Combined   []string `json:"combined"`
	Unreadable int      `json:"unreadable"`
	Same       int      `json:"same"`
}

// Merge brings in the days of another copy, such as the one on the PC. Nothing
// is ever lost: where both copies changed independently, both texts are kept.
func (v *Vault) Merge(p string, c Credential) (*MergeResult, error) {
	if a, err := os.Stat(v.dir); err == nil {
		for _, d := range []string{p, filepath.Join(p, archiveRoot)} {
			if b, err := os.Stat(d); err == nil && os.SameFile(a, b) {
				return nil, errors.New("that is the diary you have open right now")
			}
		}
	}
	fsys, closer, err := OpenCopy(p)
	if err != nil {
		return nil, err
	}
	defer closer()
	other, err := openStore(fsys, c)
	if err != nil {
		return nil, err
	}
	defer other.master.Destroy()
	names, err := other.names(".pde")
	if err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return nil, errClosed
	}
	if v.readOnly {
		return nil, ErrReadOnly
	}
	res := &MergeResult{Added: []string{}, Updated: []string{}, Combined: []string{}}
	for _, n := range names {
		theirs, _, err := other.entry(n, ".pde")
		if err != nil {
			res.Unreadable++
			continue
		}
		how, text := v.weighLocked(theirs)
		if how == same {
			res.Same++
			continue
		}
		if err := v.takeLocked(theirs, text); err != nil {
			return res, err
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
	return res, v.flushLocked()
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

// Export writes the whole diary as readable text files, sorted into folders by
// year and month. The result is not encrypted.
func (v *Vault) Export(dst string) (string, int, error) {
	if err := v.outside(dst); err != nil {
		return "", 0, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.closed {
		return "", 0, errClosed
	}
	root := filepath.Join(dst, "portableDiary-export-"+stamp())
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
