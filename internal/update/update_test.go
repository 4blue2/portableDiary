package update

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var key ed25519.PrivateKey

func TestMain(m *testing.M) {
	if len(Trusted) != ed25519.PublicKeySize {
		fmt.Println("public.key is missing or damaged; run go run ./tools/build")
		os.Exit(1)
	}
	Trusted, key, _ = ed25519.GenerateKey(rand.Reader)
	starts = func(string, string) error { return nil }
	os.Exit(m.Run())
}

func put(t *testing.T, root, name, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// program makes a folder with a version of the program.
func program(t *testing.T, dir, version string) string {
	t.Helper()
	for _, n := range []string{"README.txt", "start-linux.sh", "portableDiary.exe", "bin/portableDiary-linux-x64", "bin/portableDiary-linux-arm64", "portableDiary.app/Contents/MacOS/portableDiary", "portableDiary.app/Contents/Info.plist"} {
		put(t, dir, n, n+" of "+version)
	}
	if err := Sign(dir, version, key); err != nil {
		t.Fatal(err)
	}
	return dir
}

func zipped(t *testing.T, dir, to, top string) string {
	t.Helper()
	f, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		b, _ := os.ReadFile(p)
		w, _ := z.Create(top + "/" + filepath.ToSlash(rel))
		w.Write(b)
		return nil
	})
	z.Close()
	f.Close()
	return to
}

// state lists every file with its content.
func state(root string) string {
	var b strings.Builder
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(root, p)
			fmt.Fprintf(&b, "%s: %s\n", filepath.ToSlash(rel), data)
		}
		return nil
	})
	return b.String()
}

func installed(t *testing.T) string {
	root := program(t, filepath.Join(t.TempDir(), "portableDiary"), "1.3.0")
	put(t, root, "diary/vault.json", "the diary")
	put(t, root, "my notes.txt", "something of the user")
	return root
}

func TestUpdateFromEveryKindOfPlace(t *testing.T) {
	base := t.TempDir()
	program(t, filepath.Join(base, "portableDiary-1.4.0"), "1.4.0")
	other := t.TempDir()
	z := zipped(t, filepath.Join(base, "portableDiary-1.4.0"), filepath.Join(other, "portableDiary-1.4.0.zip"), "portableDiary-1.4.0")
	program(t, filepath.Join(other, "portableDiary"), "1.3.5")
	put(t, other, "portableDiary-backup-2026-01-01-101010.zip", "not a zip")
	for _, from := range []string{z, `"` + z + `"`, " " + z + "\n", other, base, filepath.Join(base, "portableDiary-1.4.0")} {
		root := installed(t)
		p, err := Open(from)
		if err != nil {
			t.Fatal(from, err)
		}
		if p.Version != "1.4.0" {
			t.Fatal(from, p.Version)
		}
		if err := p.Install(root); err != nil {
			t.Fatal(from, err)
		}
		p.Close()
		s := state(root)
		if strings.Contains(s, "of 1.3.0") || strings.Count(s, " of 1.4.0") != 7 || !strings.Contains(s, "portableDiary 1.4.0") || !strings.Contains(s, "vault.json: the diary\n") || !strings.Contains(s, "something of the user") || strings.Contains(s, ".update") {
			t.Fatal(from, s)
		}
		if st, _ := os.Stat(filepath.Join(root, "bin", "portableDiary-linux-x64")); runtime.GOOS != "windows" && st.Mode()&0o100 == 0 {
			t.Fatal("not executable")
		}
		// What was installed can be the source for the next copy.
		if again, err := Open(root); err != nil || again.Version != "1.4.0" {
			t.Fatal(err)
		}
	}
}

func TestOnlyGenuineVersionsAreInstalled(t *testing.T) {
	replace := func(name, from, to string) func(string) {
		return func(d string) {
			p := filepath.Join(d, filepath.FromSlash(name))
			b, _ := os.ReadFile(p)
			os.WriteFile(p, []byte(strings.ReplaceAll(string(b), from, to)), 0o644)
		}
	}
	for what, spoil := range map[string]func(string){
		"changed program":   replace("portableDiary.exe", "1.4.0", "evil!"),
		"changed on other":  replace("bin/portableDiary-linux-arm64", "1.4.0", "evil!"),
		"changed version":   replace(listName, "1.4.0", "9.9.9"),
		"missing file":      func(d string) { os.Remove(filepath.Join(d, "README.txt")) },
		"missing signature": func(d string) { os.Remove(filepath.Join(d, filepath.FromSlash(sigName))) },
		"empty signature":   func(d string) { put(t, d, sigName, "") },
		"signed by another": func(d string) {
			_, k, _ := ed25519.GenerateKey(rand.Reader)
			Sign(d, "1.4.0", k)
		},
	} {
		for _, asZip := range []bool{false, true} {
			root := installed(t)
			before := state(root)
			from := program(t, filepath.Join(t.TempDir(), "portableDiary-1.4.0"), "1.4.0")
			spoil(from)
			if asZip {
				from = zipped(t, from, from+".zip", "portableDiary-1.4.0")
			}
			p, err := Open(from)
			if err == nil {
				err = p.Install(root)
				p.Close()
			}
			if !errors.Is(err, errNotOurs) {
				t.Errorf("%s (zip %v): %v", what, asZip, err)
			}
			if state(root) != before {
				t.Errorf("%s: files were changed", what)
			}
		}
	}
	for _, from := range []string{"", t.TempDir(), filepath.Join(t.TempDir(), "nothing"), zipped(t, t.TempDir(), filepath.Join(t.TempDir(), "x.zip"), "x")} {
		if p, err := Open(from); err == nil {
			t.Error(from, p.Version)
		}
	}
}

func TestNamesThatLeadOutside(t *testing.T) {
	for _, n := range []string{"../x", "/x", "a/../../x", `..\x`, `a\b`, "C:x", "diary/vault.json", "Diary/x", "diary", ".", "", ".update-1/x", "a//b"} {
		if allowed(n) {
			t.Error(n)
		}
	}
	if !allowed("bin/portableDiary-linux-x64") || !allowed("portableDiary.app/Contents/Info.plist") {
		t.Error("normal names are refused")
	}
}

// Whatever fails in the middle, the old version has to be complete afterwards.
func TestFailuresLeaveTheOldVersion(t *testing.T) {
	from := program(t, filepath.Join(t.TempDir(), "portableDiary-1.4.0"), "1.4.0")
	try := func(what string, root string) {
		t.Helper()
		before := state(root)
		p, err := Open(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Install(root); err == nil {
			t.Error(what, "went unnoticed")
		}
		if after := state(root); after != before {
			t.Errorf("%s:\n%s\ninstead of\n%s", what, after, before)
		}
	}
	// A folder with content where a file belongs cannot be replaced by a file on
	// any system once it is in use; here the last step of all fails.
	root := installed(t)
	real := starts
	starts = func(string, string) error {
		os.Remove(filepath.Join(newest(root), "new", filepath.FromSlash(Main())))
		return nil
	}
	try("the last file disappears", root)
	starts = func(string, string) error {
		os.Remove(filepath.Join(newest(root), "new", "start-linux.sh"))
		return nil
	}
	try("a file in the middle disappears", root)
	starts = func(string, string) error { return errors.New("does not start") }
	try("the new version does not start", root)
	starts = real
}

func newest(root string) string {
	l, _ := filepath.Glob(filepath.Join(root, ".update-*"))
	return l[len(l)-1]
}

func TestSweepRepairsAnInterruptedUpdate(t *testing.T) {
	root := installed(t)
	whole := state(root)
	stage := filepath.Join(root, ".update-123")
	put(t, stage, "new/README.txt", "README.txt of 1.4.0")
	put(t, stage, "old/README.txt", "stale, the new one is in place already")
	os.MkdirAll(filepath.Join(stage, "old", "bin"), 0o755)
	os.Rename(filepath.Join(root, "bin", "portableDiary-linux-x64"), filepath.Join(stage, "old", "bin", "portableDiary-linux-x64"))
	put(t, root, ".update-notes/x", "not ours")
	Sweep(root)
	if got := state(root); got != ".update-notes/x: not ours\n"+whole {
		t.Fatal(got)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.3.1", "1.3.0", true}, {"1.10.0", "1.9.9", true}, {"2.0.0", "1.99.99", true}, {"1.3.0", "1.3.0", false}, {"1.2.9", "1.3.0", false}, {"1.3.0", "1.3.0-dev", false}, {"1.3.0", "dev", true}} {
		if Newer(c.a, c.b) != c.want {
			t.Error(c)
		}
	}
}
