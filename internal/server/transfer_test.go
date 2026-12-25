package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestImportAndExport(t *testing.T) {
	t.Parallel()
	s, url, secret := start(t)
	c, _ := hello(t, url, secret)
	drive := t.TempDir()
	c.must("create", secretPass)
	c.must("save", map[string]any{"date": "2026-12-24", "segs": []seg{{Plain: "Hello there."}}})
	var out struct {
		Path string
		Days int
		Lost int
	}
	json.Unmarshal(c.must("export", map[string]any{"path": ` "` + drive + `" `}), &out)
	if out.Days != 1 || out.Lost != 0 || filepath.Dir(out.Path) != drive || filepath.Ext(out.Path) != ".diary" {
		t.Fatalf("%+v", out)
	}
	if raw := c.must("exportto", nil); !strings.Contains(string(raw), `"to":`+quoted(drive)) {
		t.Fatalf("the location is not remembered: %s", raw)
	}
	s.lock("you")
	if _, e := c.call("import", map[string]any{"path": out.Path}); !strings.Contains(e, "Open it first") {
		t.Fatal(e)
	}
	if _, e := c.call("export", map[string]any{"path": drive}); e == "" {
		t.Fatal("exported while locked")
	}

	// On the other computer: the window learns that it has to ask for a passphrase.
	s2, url, secret := start(t)
	c2, _ := hello(t, url, secret)
	if _, e := c2.call("import", map[string]any{"path": "somewhere"}); !strings.Contains(e, "whole path") {
		t.Fatal(e)
	}
	if _, e := c2.call("import", map[string]any{"path": drive}); !strings.Contains(e, "passphrase of its own") {
		t.Fatal(e)
	}
	with := func(secret string) map[string]any {
		return map[string]any{"path": drive, "kind": "passphrase", "secret": []byte(secret)}
	}
	if _, e := c2.call("import", with("not the passphrase")); !strings.Contains(e, "does not open") || s2.v != nil {
		t.Fatal(e)
	}
	raw := c2.must("import", with(string(secretPass["secret"].([]byte))))
	if !strings.Contains(string(raw), `"added":["2026-12-24"]`) || s2.v == nil {
		t.Fatalf("%s", raw)
	}
	if raw = c2.must("load", map[string]any{"date": "2026-12-24"}); !strings.Contains(string(raw), "Hello there.") {
		t.Fatalf("%s", raw)
	}
	if raw = c2.must("import", map[string]any{"path": drive}); !strings.Contains(string(raw), `"same":1`) {
		t.Fatalf("a copy of the same diary needs no passphrase: %s", raw)
	}
}

func quoted(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestCleanPath(t *testing.T) {
	t.Parallel()
	home, _ := os.UserHomeDir()
	want := map[string]string{"~": home, "~/My days": filepath.Join(home, "My days"), "": "", "  ": "", "days": "", "./days": ""}
	if runtime.GOOS == "windows" {
		for in, out := range map[string]string{`E:`: `E:\`, `e:\`: `e:\`, `"E:\My days\"`: `E:\My days`, `E:/a/../b`: `E:\b`, `file:///E:/My%20days`: `E:\My days`,
			`\\server\share\days`: `\\server\share\days`, `\days`: "", `E:days`: ""} {
			want[in] = out
		}
	} else {
		for in, out := range map[string]string{"/": "/", " '/run/media/me/MY STICK/' ": "/run/media/me/MY STICK", "file:///run/media/me/MY%20STICK": "/run/media/me/MY STICK"} {
			want[in] = out
		}
	}
	for in, out := range want {
		if got, err := cleanPath(in); got != out || (err == nil) != (out != "") {
			t.Errorf("%q: %q, not %q (%v)", in, got, out, err)
		}
	}
}

func TestSourcesFindsTheStick(t *testing.T) { // changes the home folder, so not parallel
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	s, url, secret := start(t)
	c, _ := hello(t, url, secret)
	c.must("create", secretPass)
	os.Mkdir(filepath.Join(home, "Documents"), 0o700)
	os.Mkdir(filepath.Join(home, "Downloads"), 0o700)
	c.must("export", map[string]any{"path": filepath.Join(home, "Downloads")})
	os.WriteFile(filepath.Join(home, "Downloads", "holiday.zip"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(home, "Documents", "cut.diary"), []byte("PK\x03\x04"), 0o600)
	var mine int
	for _, f := range sources(s.Dir) {
		if strings.HasPrefix(f.Path, s.Dir) {
			t.Fatal("offered the open diary", f)
		}
		if strings.HasPrefix(f.Path, home) {
			if mine++; !f.File || filepath.Dir(f.Path) != filepath.Join(home, "Downloads") {
				t.Fatal(f)
			}
		}
	}
	if mine != 1 {
		t.Fatal(mine)
	}
	if to := exportTo(filepath.Join(home, "gone"), places(s.Dir)); to != filepath.Join(home, "Documents") {
		t.Fatal(to)
	}
}
