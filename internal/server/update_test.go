package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"portablediary/internal/update"
)

func TestUpdating(t *testing.T) {
	user := t.TempDir() // so that nobody's real downloads are searched
	t.Setenv("HOME", user)
	t.Setenv("USERPROFILE", user)
	var key ed25519.PrivateKey
	real := update.Trusted
	update.Trusted, key, _ = ed25519.GenerateKey(rand.Reader)
	defer func() { update.Trusted = real }()
	version := func(dir, v string) string {
		p := filepath.Join(dir, filepath.FromSlash(update.Main()))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.MkdirAll(filepath.Join(dir, "bin"), 0o755)
		os.WriteFile(p, []byte("not really a program, "+v), 0o755)
		if err := update.Sign(dir, v, key); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	s, url, secret := start(t)
	s.Version = "1.3.0"
	c, _ := hello(t, url, secret)
	if _, err := c.call("update", map[string]string{"path": user}); err == "" {
		t.Fatal("updates while the diary is locked")
	}
	c.must("create", map[string]any{"kind": "passphrase", "secret": []byte("a long enough passphrase")})
	look := func() (r struct {
		Can         bool
		Found, Path string
	}) {
		json.Unmarshal(c.must("newer", nil), &r)
		return r
	}
	if r := look(); r.Can || r.Found != "" {
		t.Fatal("a copy without its folder cannot be updated", r)
	}

	stick := t.TempDir()
	s.Home = version(filepath.Join(stick, "portableDiary"), "1.3.0")
	if r := look(); !r.Can || r.Found != "" {
		t.Fatal("found itself", r)
	}
	// Next to the program, in the downloads, and where the last one came from:
	// the latest wins, wherever it is.
	version(filepath.Join(stick, "portableDiary-1.4.0"), "1.4.0")
	if r := look(); r.Found != "1.4.0" {
		t.Fatal(r)
	}
	version(filepath.Join(user, "Downloads", "portableDiary-1.5.0"), "1.5.0")
	if r := look(); r.Found != "1.5.0" {
		t.Fatal(r)
	}
	last := t.TempDir()
	want := version(filepath.Join(last, "portableDiary-1.10.0"), "1.10.0")
	set := s.v.Settings()
	set.Updates = last
	if err := s.v.SetSettings(set); err != nil {
		t.Fatal(err)
	}
	if r := look(); r.Found != "1.10.0" || r.Path != want {
		t.Fatal(r)
	}

	// What cannot be installed leaves the program, and the diary open.
	for from, says := range map[string]string{
		s.Home: "already have", version(filepath.Join(t.TempDir(), "portableDiary-1.2.0"), "1.2.0"): "older than yours",
		t.TempDir(): "no version", filepath.Join(stick, "missing"): "nothing was found", want: "does not start",
	} {
		if _, err := c.call("update", map[string]string{"path": from}); !strings.Contains(err, says) {
			t.Errorf("%s: %q, want %q", from, err, says)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(s.Home, filepath.FromSlash(update.Main()))); !strings.HasSuffix(string(b), "1.3.0") || s.Updated() {
		t.Fatalf("%s", b)
	}
	c.must("list", nil)
}
