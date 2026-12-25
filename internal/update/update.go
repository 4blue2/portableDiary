// Package update puts a new version of the program over this one.
//
// The program sees the passphrase, so it must never be replaced by something
// else. Every version therefore carries a list of its files with their SHA-256,
// signed by the one who builds the program, and this package installs nothing
// that does not match it. The diary is not part of a version and is not touched.
package update

import (
	"archive/zip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	listName = "bin/VERSION.txt" // the version, and the files with their sums
	sigName  = "bin/VERSION.sig"
	purpose  = "portableDiary update\n" // what the signature is for
	maxFile  = 256 << 20
)

//go:embed public.key
var publicKey string

// Trusted is the key that new versions must be signed with.
var Trusted = func() ed25519.PublicKey {
	b, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKey))
	return b
}()

var (
	errNotOurs = errors.New("this is not a genuine version of portableDiary, or it is damaged, so it was not installed")
	errNothing = errors.New("there is no version of portableDiary there that can be installed from here. Choose the file portableDiary-….zip, or the folder it is in")

	firstRe = regexp.MustCompile(`^portableDiary (\d{1,4}\.\d{1,4}\.\d{1,4})$`)
	lineRe  = regexp.MustCompile(`^([0-9a-f]{64})  (\S.*)$`)
	stageRe = regexp.MustCompile(`^\.update-\d+$`)
)

// Package is a genuine version of the program, in a folder or a zip file.
type Package struct {
	Version string
	Path    string

	fsys      fs.FS
	closer    io.Closer
	list, sig []byte
	files     []file
}

type file struct{ name, sum string }

// Close releases the zip file.
func (p *Package) Close() {
	if p != nil && p.closer != nil {
		p.closer.Close()
	}
}

// Newer reports whether version a is later than version b.
func Newer(a, b string) bool { return slices.Compare(numbers(a), numbers(b)) > 0 }

func numbers(v string) []int {
	v, _, _ = strings.Cut(v, "-")
	out := make([]int, 3)
	for i, s := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(s)
	}
	return out
}

// Open finds the latest version at a location: a zip file, an unpacked folder,
// or a folder that contains either.
func Open(location string) (*Package, error) {
	location = strings.Trim(strings.TrimSpace(location), `"'`) // Windows copies paths with quotes
	if location == "" {
		return nil, errors.New("enter where the new version is")
	}
	location, err := filepath.Abs(location)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(location)
	if err != nil {
		return nil, errors.New("nothing was found at that location")
	}
	if !st.IsDir() {
		return openZip(location)
	}
	best, err := openFS(os.DirFS(location), location, nil)
	list, _ := os.ReadDir(location)
	for _, d := range list {
		n, full := d.Name(), filepath.Join(location, d.Name())
		if !strings.HasPrefix(n, "portableDiary") || strings.HasPrefix(n, "portableDiary-backup-") {
			continue
		}
		var p *Package
		var e error
		if d.IsDir() {
			p, e = openFS(os.DirFS(full), full, nil)
		} else if strings.EqualFold(filepath.Ext(n), ".zip") {
			p, e = openZip(full)
		} else {
			continue
		}
		switch {
		case e != nil:
			if errors.Is(e, errNotOurs) {
				err = e
			}
		case best == nil || Newer(p.Version, best.Version):
			best.Close()
			best = p
		default:
			p.Close()
		}
	}
	if best != nil {
		return best, nil
	}
	return nil, err
}

func openZip(name string) (*Package, error) {
	z, err := zip.OpenReader(name)
	if err != nil {
		return nil, errors.New("that is not a readable zip file")
	}
	p, err := openFS(z, name, z)
	if err != nil {
		z.Close()
	}
	return p, err
}

// openFS reads and checks the signed list. In a zip file everything is inside
// one folder.
func openFS(fsys fs.FS, location string, closer io.Closer) (*Package, error) {
	if _, err := fs.Stat(fsys, listName); err != nil {
		in, _ := fs.Glob(fsys, "portableDiary*/"+listName)
		if closer == nil || len(in) != 1 {
			return nil, errNothing
		}
		if fsys, err = fs.Sub(fsys, strings.TrimSuffix(in[0], "/"+listName)); err != nil {
			return nil, errNothing
		}
	}
	p := &Package{Path: location, fsys: fsys, closer: closer}
	var err error
	if p.list, err = readSmall(fsys, listName); err != nil {
		return nil, errNothing
	}
	if p.sig, err = readSmall(fsys, sigName); err != nil {
		return nil, errNotOurs
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(p.sig)))
	if err != nil || len(Trusted) != ed25519.PublicKeySize || !ed25519.Verify(Trusted, append([]byte(purpose), p.list...), sig) {
		return nil, errNotOurs
	}
	lines := strings.Split(strings.TrimSuffix(string(p.list), "\n"), "\n")
	m := firstRe.FindStringSubmatch(lines[0])
	if m == nil {
		return nil, errNotOurs
	}
	p.Version = m[1]
	for _, l := range lines[1:] {
		m := lineRe.FindStringSubmatch(l)
		if m == nil || !allowed(m[2]) {
			return nil, errNotOurs
		}
		p.files = append(p.files, file{m[2], m[1]})
	}
	return p, nil
}

// allowed keeps an update inside the program's folder and away from the diary,
// whatever the list says.
func allowed(name string) bool {
	top, _, _ := strings.Cut(name, "/")
	return fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, `\:`) &&
		!strings.HasPrefix(name, ".") && !strings.EqualFold(top, "diary")
}

func readSmall(fsys fs.FS, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	return b, err
}

// Sign writes the signed list for a finished folder.
func Sign(root, version string, key ed25519.PrivateKey) error {
	var b strings.Builder
	fmt.Fprintf(&b, "portableDiary %s\n", version)
	err := fs.WalkDir(os.DirFS(root), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || name == listName || name == sigName {
			return err
		}
		if !allowed(name) {
			return errors.New(name + " cannot be part of a version")
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(data), name)
		return err
	})
	if err != nil {
		return err
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(purpose+b.String()))) + "\n"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(listName)), []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, filepath.FromSlash(sigName)), []byte(sig), 0o644)
}

// Main is the program file for this system, inside the program's folder.
func Main() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/amd64":
		return "portableDiary.exe"
	case "darwin/amd64", "darwin/arm64":
		return "portableDiary.app/Contents/MacOS/portableDiary"
	case "linux/amd64":
		return "bin/portableDiary-linux-x64"
	case "linux/arm64":
		return "bin/portableDiary-linux-arm64"
	}
	return ""
}

// Install replaces the program in root. It first puts all new files next to it
// and checks them. Only then are files exchanged, by renaming, which is the one
// way that also works for a running program on Windows. If anything goes wrong,
// the old files go back.
func (p *Package) Install(root string) (err error) {
	stage, err := os.MkdirTemp(root, ".update-")
	if err != nil {
		return errors.New("the folder of the program cannot be written to. Is the drive write-protected?")
	}
	defer os.RemoveAll(stage) // what is still in use on Windows goes with the next start
	fresh, old := filepath.Join(stage, "new"), filepath.Join(stage, "old")
	for _, f := range p.files {
		if err := p.unpack(f, fresh); err != nil {
			return err
		}
	}
	for name, data := range map[string][]byte{listName: p.list, sigName: p.sig} {
		if err := writeSynced(filepath.Join(fresh, filepath.FromSlash(name)), strings.NewReader(string(data)), 0o644); err != nil {
			return full(err)
		}
	}
	if err := starts(filepath.Join(fresh, filepath.FromSlash(Main())), p.Version); err != nil {
		return err
	}
	// The program that is running comes last. Until then the old one is complete.
	names := []string{listName, sigName}
	for _, f := range p.files {
		if f.name != Main() {
			names = append(names, f.name)
		}
	}
	names = append(names, Main())
	var done []string
	defer func() {
		if err == nil {
			return
		}
		for _, n := range slices.Backward(done) {
			to := filepath.Join(root, n)
			_ = rename(to, filepath.Join(fresh, n))
			_ = rename(filepath.Join(old, n), to)
		}
	}()
	for _, n := range names {
		n = filepath.FromSlash(n)
		to, keep := filepath.Join(root, n), filepath.Join(old, n)
		for _, d := range []string{filepath.Dir(to), filepath.Dir(keep)} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return full(err)
			}
		}
		if err := rename(to, keep); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return inUse(n, err)
		}
		done = append(done, n)
		if err := rename(filepath.Join(fresh, n), to); err != nil {
			return inUse(n, err)
		}
	}
	for _, d := range []string{root, filepath.Join(root, "bin"), filepath.Dir(filepath.Join(root, filepath.FromSlash(Main())))} {
		if f, err := os.Open(d); err == nil {
			_ = f.Sync()
			f.Close()
		}
	}
	return nil
}

func full(err error) error {
	return fmt.Errorf("the new version could not be copied (is the drive full?), so the old one stays: %w", err)
}

func inUse(name string, err error) error {
	return fmt.Errorf("%s could not be replaced, so the old version stays: %w", filepath.Base(name), err)
}

// unpack copies one file, and makes sure that what arrived is what was signed.
func (p *Package) unpack(f file, dir string) error {
	in, err := p.fsys.Open(f.name)
	if err != nil {
		return errNotOurs
	}
	defer in.Close()
	mode := fs.FileMode(0o644)
	if base := path.Base(f.name); strings.HasPrefix(base, "portableDiary") || strings.HasSuffix(base, ".sh") {
		mode = 0o755
	}
	to := filepath.Join(dir, filepath.FromSlash(f.name))
	from := &watched{Reader: io.LimitReader(in, maxFile)}
	if err := writeSynced(to, from, mode); from.err != nil {
		return errNotOurs // a damaged zip file, or its drive is gone
	} else if err != nil {
		return full(err)
	}
	out, err := os.Open(to)
	if err != nil {
		return fmt.Errorf("%s disappeared while it was copied. A virus scanner may have removed it. The old version stays", path.Base(f.name))
	}
	defer out.Close()
	h := sha256.New()
	if _, err := io.Copy(h, out); err != nil || hex.EncodeToString(h.Sum(nil)) != f.sum {
		return errNotOurs
	}
	return nil
}

// watched remembers whether reading failed, as opposed to writing.
type watched struct {
	io.Reader
	err error
}

func (w *watched) Read(b []byte) (int, error) {
	n, err := w.Reader.Read(b)
	if err != nil && err != io.EOF {
		w.err = err
	}
	return n, err
}

func writeSynced(name string, r io.Reader, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// starts runs the new program once to see whether it works on this computer.
// Some Linux systems run nothing from a USB stick; that is not its fault.
var starts = func(name, version string) error {
	limit, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(limit, name, "--version").Output()
	if errors.Is(err, fs.ErrPermission) && runtime.GOOS == "linux" {
		return nil
	}
	if err != nil || strings.TrimSpace(string(out)) != "portableDiary "+version {
		return errors.New("the new version does not start on this computer, so the old one stays")
	}
	return nil
}

// rename retries for a moment, because virus scanners on Windows like to hold
// new files open.
func rename(from, to string) error {
	var err error
	for i := range 8 {
		if err = os.Rename(from, to); err == nil || runtime.GOOS != "windows" || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(time.Duration(10<<i) * time.Millisecond)
	}
	return err
}

// Sweep removes what an update left behind: on Windows the old program, which
// could not be deleted while it was running. If an update was cut short, for
// example because the stick was pulled out, missing files are put back first.
func Sweep(root string) {
	for i := range 15 {
		left := false
		list, _ := os.ReadDir(root)
		for _, d := range list {
			if !d.IsDir() || !stageRe.MatchString(d.Name()) {
				continue
			}
			stage := filepath.Join(root, d.Name())
			old := filepath.Join(stage, "old")
			_ = filepath.WalkDir(old, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				rel, _ := filepath.Rel(old, p)
				if to := filepath.Join(root, rel); allowed(filepath.ToSlash(rel)) {
					if _, err := os.Lstat(to); errors.Is(err, fs.ErrNotExist) {
						_ = os.Rename(p, to)
					}
				}
				return nil
			})
			left = os.RemoveAll(stage) != nil || left
		}
		if !left {
			return
		}
		time.Sleep(time.Duration(i+1) * 100 * time.Millisecond)
	}
}
