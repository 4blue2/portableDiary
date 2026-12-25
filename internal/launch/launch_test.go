package launch

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"portablediary/internal/vault"
)

func TestDataDirIsNextToTheProgram(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	want := filepath.Join(root, "diary")
	for _, exe := range []string{"portableDiary.exe", "bin/portableDiary-linux-x64", "portableDiary.app/Contents/MacOS/portableDiary"} {
		p := filepath.Join(root, filepath.FromSlash(exe))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if got, err := DataDir(p, home); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", exe, got, err, want)
		}
	}
	// A place that cannot be written to, here one that does not exist.
	if vault.Writable(filepath.Join(root, "missing")) {
		t.Fatal("a missing folder counts as writable")
	}
	if got, _ := DataDir(filepath.Join(root, "missing", "portableDiary"), home); got != filepath.Join(home, "portableDiary", "diary") {
		t.Errorf("fell back to %q", got)
	}
	if _, err := DataDir("/private/var/folders/x/AppTranslocation/1/d/portableDiary.app/Contents/MacOS/portableDiary", home); !errors.Is(err, ErrTranslocated) {
		t.Errorf("translocated app: %v", err)
	}
}

// Whoever may write to /usr, such as an administrator, must not get a diary
// there, and a program in ~/.local/bin must not leave one in ~/.local.
func TestAnInstalledProgramUsesTheHomeFolder(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "bin", "portablediary")
	if got, err := DataDir(exe, home); err != nil || got != filepath.Join(home, "portableDiary", "diary") {
		t.Errorf("%q %v", got, err)
	}
	// Earlier versions did make one there. It must still open.
	old := filepath.Join(root, "diary")
	if err := os.CopyFS(old, os.DirFS(filepath.FromSlash("../vault/testdata/v1.3.0"))); err != nil {
		t.Fatal(err)
	}
	if got, err := DataDir(exe, home); err != nil || got != old {
		t.Errorf("does not open the diary that is there: %q %v", got, err)
	}
	for exe, want := range map[string]bool{
		"/usr/bin/portablediary": true, "/home/me/.local/bin/portablediary": true, "/media/stick/portableDiary/bin/portableDiary-linux-x64": false,
		"/media/stick/portableDiary/portableDiary.app/Contents/MacOS/portableDiary": false, "/home/me/portableDiary/portableDiary.exe": false,
	} {
		if Installed(filepath.FromSlash(exe)) != want {
			t.Errorf("%s: installed is not %v", exe, want)
		}
	}
}

func TestFindPutsTheChosenBrowserFirst(t *testing.T) {
	list := Find("/opt/firefox/firefox")
	if list[0].Path != "/opt/firefox/firefox" || list[0].kind != firefox || !list[0].Isolated() {
		t.Errorf("first: %+v", list[0])
	}
	if last := list[len(list)-1]; last.Isolated() {
		t.Errorf("the system's default must come last: %+v", last)
	}
}

func TestEveryWindowIsPrivateAndTemporary(t *testing.T) {
	for exe, want := range map[string][]string{
		"chrome": {"--incognito", "--user-data-dir=PROFILE", "--disable-extensions", "--proxy-server=127.0.0.1:9"}, "msedge": {"--inprivate", "--user-data-dir=PROFILE"},
		"firefox": {"--profile", "PROFILE", "--private-window", "--no-remote"},
	} {
		_, args := classify(exe).args("http://127.0.0.1:1/#x", "PROFILE")
		for _, w := range want {
			if !slices.Contains(args, w) {
				t.Errorf("%s: %s is missing in %q", exe, w, args)
			}
		}
	}
}

func TestSnapFolder(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("snaps exist only on Linux")
	}
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	file := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	link := filepath.Join(dir, "chromium")
	if err := os.Symlink(file("snap", "\x7fELF"), link); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		link: "snap/chromium/common",
		file("firefox", "#!/bin/sh\nif ! [ -x /snap/bin/firefox ]; then exit 1; fi\nexec /snap/bin/firefox \"$@\"\n"): "snap/firefox/common",
		file("chrome", "#!/bin/bash\nexec /opt/google/chrome/chrome \"$@\"\n"):                                        "",
		file("empty", ""): "", filepath.Join(dir, "missing"): "",
	} {
		if want != "" {
			want = filepath.Join(home, want)
		}
		if got := snapFolder(p); got != want {
			t.Errorf("%s: %q, want %q", filepath.Base(p), got, want)
		}
	}
	// Left over from a crash long ago, and one that may still be in use.
	old, now := filepath.Join(home, "snap/firefox/common", tempPrefix+"1"), filepath.Join(home, "snap/firefox/common", tempPrefix+"2")
	os.MkdirAll(old, 0o700)
	os.MkdirAll(now, 0o700)
	long := time.Now().Add(-30 * 24 * time.Hour)
	os.Chtimes(old, long, long)
	Sweep()
	if _, err := os.Stat(old); err == nil {
		t.Error("the old profile is still there")
	}
	if _, err := os.Stat(now); err != nil {
		t.Error("a recent profile was removed")
	}
}
