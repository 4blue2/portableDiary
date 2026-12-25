package vault

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"portablediary/internal/crypt"
)

// writeFile replaces path so that a power cut or a pulled USB stick leaves
// either the old content or the new content, never a mixture: the data goes to
// a temporary file, is flushed to the device, and is then renamed into place.
func writeFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := writeSynced(tmp, data); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// rename retries for a moment, because virus scanners and indexers on Windows
// like to hold freshly written files open.
func rename(from, to string) error {
	var err error
	for i := range 8 {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		if runtime.GOOS != "windows" || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(time.Duration(10<<i) * time.Millisecond)
	}
	return err
}

func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return // not supported there, and NTFS journals the rename
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// shred overwrites a file before deleting it. Flash drives may keep old
// blocks regardless, but those only ever contain ciphertext.
func shred(path string) error {
	if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			_, _ = f.Write(crypt.Random(int(min(st.Size(), 1<<20))))
			_ = f.Sync()
			f.Close()
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Writable reports whether files can be created in dir. Permission bits are
// not reliable for this on USB sticks, so it simply tries.
func Writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	return os.Remove(name) == nil
}

func readCapped(fsys fs.FS, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > crypt.MaxPlain+1<<20 {
		return nil, errors.New(name + ": not a diary file")
	}
	return fs.ReadFile(fsys, name)
}
