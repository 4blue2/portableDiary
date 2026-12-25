package vault

import (
	"archive/zip"
	"bytes"
	"cmp"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"portablediary/internal/crypt"
)

// exportExt is the extension of an exported diary. Inside it is a zip archive
// of the encrypted files, but one that nobody takes for a new version of the
// program, or unpacks by accident.
const exportExt = ".diary"

// Source is a diary that can be imported: a folder, or a file made by Export.
type Source struct {
	Path    string `json:"path"`
	File    bool   `json:"file"`
	Changed int64  `json:"changed"` // Unix time
}

// NeedsKey is the error for a diary that does not open with the key of ours,
// and says what it has to be opened with.
type NeedsKey struct{ KeyFile, Recovery bool }

func (NeedsKey) Error() string { return "that diary has a passphrase of its own" }

// Locate finds the diary at a place that somebody typed or chose: the diary
// itself, a folder or drive that it is in, or an exported file. It is never our
// own, which is in the folder own.
func Locate(p, own string) (Source, error) {
	st, err := os.Stat(p)
	if err != nil {
		return Source{}, errors.New("nothing was found at that location")
	}
	if b := filepath.Base(p); st.IsDir() && genRe.MatchString(b) || !st.IsDir() && (b == headerFile || b == headerCopy) {
		return Locate(filepath.Dir(p), own) // somebody looked inside
	}
	if !st.IsDir() {
		_, done, err := openFile(p)
		if err != nil {
			return Source{}, err
		}
		done()
		return Source{p, true, st.ModTime().Unix()}, nil
	}
	mine := false
	for _, d := range []string{p, filepath.Join(p, archiveRoot), filepath.Join(p, "portableDiary", archiveRoot)} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			continue // the program may be a file with the same name
		}
		switch info := Inspect(d); {
		case !info.Exists:
		case sameFolder(d, own):
			mine = true
		case info.Error != "":
			return Source{}, errors.New(info.Error)
		default:
			return folder(d), nil
		}
	}
	if list := Look(p, own); len(list) > 0 {
		return list[0], nil
	}
	if mine {
		return Source{}, errors.New("that is the diary you have open right now")
	}
	return Source{}, errors.New("there is no diary in that folder")
}

// Look lists the diaries and exported files in a folder and in the folders
// right inside it, the latest first.
func Look(p, own string) []Source {
	var out []Source
	dirs := []string{p}
	list, _ := os.ReadDir(p)
	for _, d := range list[:min(len(list), 1000)] {
		n, full := d.Name(), filepath.Join(p, d.Name())
		switch {
		case strings.HasPrefix(n, "."), strings.HasPrefix(n, "$"):
		case d.IsDir(), d.Type()&os.ModeSymlink != 0:
			dirs = append(dirs, full, filepath.Join(full, archiveRoot))
		case strings.EqualFold(filepath.Ext(n), exportExt), strings.HasPrefix(n, "portableDiary-backup-") && strings.EqualFold(filepath.Ext(n), ".zip"):
			if _, done, err := openFile(full); err == nil {
				done()
				if st, err := d.Info(); err == nil {
					out = append(out, Source{full, true, st.ModTime().Unix()})
				}
			}
		}
	}
	for _, d := range dirs {
		if exists(filepath.Join(d, headerFile)) && !sameFolder(d, own) && Inspect(d).Error == "" {
			out = append(out, folder(d))
		}
	}
	slices.SortStableFunc(out, func(a, b Source) int { return cmp.Compare(b.Changed, a.Changed) })
	return out
}

func folder(d string) Source {
	s := Source{Path: d}
	list, _ := os.ReadDir(d)
	for _, f := range list { // the index is written with every change
		if st, err := os.Stat(filepath.Join(d, f.Name(), indexName)); err == nil {
			s.Changed = max(s.Changed, st.ModTime().Unix())
		}
	}
	return s
}

func sameFolder(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

func (s Source) open() (fs.FS, func() error, error) {
	if s.File {
		return openFile(s.Path)
	}
	return os.DirFS(s.Path), func() error { return nil }, nil
}

// openFile opens an exported file. An archive of a diary folder that somebody
// made by hand will do as well.
func openFile(p string) (fs.FS, func() error, error) {
	z, err := zip.OpenReader(p)
	if err != nil {
		if f, err := os.Open(p); err == nil {
			defer f.Close()
			start := make([]byte, 4)
			if io.ReadFull(f, start); bytes.Equal(start, []byte("PK\x03\x04")) {
				return nil, nil, errors.New("that file is not complete, perhaps because the drive was removed too early. Export the diary again")
			}
		}
		return nil, nil, errors.New("that file is not a diary exported by portableDiary")
	}
	root, depth, program := "", 1<<30, false
	for _, f := range z.File {
		program = program || path.Base(f.Name) == "VERSION.sig"
		if n := strings.Count(f.Name, "/"); path.Base(f.Name) == headerFile && fs.ValidPath(f.Name) && n < depth {
			root, depth = path.Dir(f.Name), n
		}
	}
	var sub fs.FS
	switch {
	case root != "":
		if sub, err = fs.Sub(z, root); err == nil {
			_, err = readHeaders(sub)
		}
	case program:
		err = errors.New("that is a version of the program and not a diary. To install it, use Update")
	default:
		err = errors.New("there is no diary in that file")
	}
	if err != nil {
		z.Close()
		return nil, nil, err
	}
	return sub, z.Close, nil
}

// unlockOther opens a diary that is to be imported. A copy of ours has the same
// key, so it needs no passphrase.
func unlockOther(fsys fs.FS, c Credential, ours *store) (*store, error) {
	heads, err := readHeaders(fsys)
	if err != nil {
		return nil, err
	}
	for _, h := range heads {
		if ours == nil || h.Gen != ours.head.Gen || !bytes.Equal(h.ID, ours.head.ID) {
			continue
		}
		s := &store{fsys: fsys, head: h, master: crypt.NewSecret(slices.Clone(ours.master.Bytes()))}
		if s.readable() {
			return s, nil
		}
		s.master.Destroy()
	}
	p := heads[0].slot(KindPass)
	need := NeedsKey{KeyFile: p != nil && p.KeyFile, Recovery: heads[0].slot(KindRecovery) != nil}
	if len(c.Secret) == 0 {
		return nil, need
	}
	if c.Kind != KindRecovery && need.KeyFile && len(c.KeyFile) == 0 {
		return nil, errors.New("that diary also needs its key file")
	}
	return openStore(fsys, c)
}

// readable reports whether the key really opens something.
func (s *store) readable() bool {
	if _, err := s.index(); err == nil {
		return true
	}
	names, _ := s.names(".pde")
	return slices.ContainsFunc(names, func(n string) bool { _, _, err := s.entry(n, ".pde"); return err == nil })
}
