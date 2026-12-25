package vault

import (
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const oldPass = "brave new passphrase for tests" // of the diaries in testdata

// paste copies a folder over another one like a file manager does: files with
// the same name are replaced, everything else stays.
func paste(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), 0o700)
		}
		if d.Name() == "lock" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func unlock(t *testing.T, dir, p string) *Vault {
	t.Helper()
	v, err := Unlock(dir, cred(p))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	v.Wait()
	return v
}

func kinds(v *Vault) string {
	var out []string
	for _, p := range v.Problems() {
		out = append(out, p.Kind)
	}
	return strings.Join(out, " ")
}

// Every released version leaves a diary in testdata. They have to open, with
// everything in them, in all later versions. tools/build refuses to touch the
// finished program if this fails.
func TestDiariesOfEarlierVersions(t *testing.T) {
	t.Parallel()
	if name := os.Getenv("MAKE_DIARY"); name != "" {
		makeDiary(t, filepath.Join("testdata", name))
	}
	list, _ := os.ReadDir("testdata")
	if len(list) < 2 {
		t.Fatal("the diaries of earlier versions are missing")
	}
	for _, f := range list {
		dir := t.TempDir()
		paste(t, filepath.Join("testdata", f.Name()), dir)
		v := unlock(t, dir, oldPass)
		texts := map[string]string{}
		for _, d := range v.List() {
			texts[d.Date] = text(t, v, d.Date)
		}
		if len(v.Problems()) != 0 {
			t.Fatal(f.Name(), v.Problems())
		}
		switch f.Name() {
		case "v1.0.0":
			if len(texts) != 28 || !strings.HasPrefix(texts["2025-03-02"], "Long walk by the sea with Maria.") {
				t.Fatal(f.Name(), texts)
			}
		default:
			if len(texts) != 2 || texts["2026-01-01"] != "First day, second text." || texts["2026-02-03"] != "Καλημέρα, Zorbas! 🙂\n\nSecond paragraph." {
				t.Fatal(f.Name(), texts)
			}
			if p, err := v.Previous("2026-01-01"); err != nil || p.Text != "First day, first text." {
				t.Fatal(f.Name(), "previous version", err)
			}
			if !slices.Equal(v.Words(), []string{"Zorbas"}) || v.Settings().Spell != "uk" {
				t.Fatal(f.Name(), v.Words(), v.Settings())
			}
		}
		// Go on writing with this version, twice.
		for i, s := range []string{"after the update", "and later"} {
			texts["2027-01-01"] = s
			put(t, v, "2027-01-01", s)
			v.Close()
			v = unlock(t, dir, oldPass)
			for d, want := range texts {
				if got := text(t, v, d); got != want {
					t.Fatalf("%s, %s, round %d: %q", f.Name(), d, i, got)
				}
			}
			if len(v.List()) != len(texts) || len(v.Problems()) != 0 {
				t.Fatal(f.Name(), len(v.List()), v.Problems())
			}
			if n, bad, err := v.Verify(); n != len(texts) || len(bad) != 0 || err != nil {
				t.Fatal(f.Name(), n, bad, err)
			}
		}
		v.Close()
		old, _ := filepath.Glob(filepath.Join(dir, "e-*", "*", packName))
		all, _ := filepath.Glob(filepath.Join(dir, "e-*", "*", packName+"*"))
		if len(old) != 0 || len(all) == 0 || len(all) > len(texts) {
			t.Fatal(f.Name(), "spare copies were not renamed", old, all)
		}
	}
}

// makeDiary leaves a diary of this version for later versions to open.
func makeDiary(t *testing.T, dir string) {
	v, _, err := Create(dir, cred(oldPass), Standard, false)
	if err != nil {
		t.Fatal(err)
	}
	put(t, v, "2026-01-01", "First day, first text.")
	put(t, v, "2026-01-02", "A day that will be deleted.")
	put(t, v, "2026-02-03", "Καλημέρα, Zorbas! 🙂\n\nSecond paragraph.")
	v = reopen(t, v, dir, oldPass)
	put(t, v, "2026-01-01", "First day, second text.")
	s := v.Settings()
	s.Spell = "uk"
	for _, err := range []error{v.Delete("2026-01-02"), v.Learn("Zorbas", true), v.SetSettings(s), v.Close(), os.Remove(filepath.Join(dir, "lock"))} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// The accident: a folder with an older copy of the diary is copied over the one
// in use, for example together with a new version of the program.
func TestOlderCopyPastedOver(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"folder", "backup", "from 1.1.0"} {
		dir, old, p := filepath.Join(t.TempDir(), "diary"), t.TempDir(), pass
		if how == "from 1.1.0" {
			p, old = oldPass, filepath.Join("testdata", "v1.1.0")
			paste(t, old, dir)
		} else {
			v, _, err := Create(dir, cred(p), Standard, false)
			if err != nil {
				t.Fatal(err)
			}
			put(t, v, "2026-01-01", "First day, second text.")
			put(t, v, "2026-02-03", "written by both")
			if how == "backup" {
				name, _, err := v.Export(old)
				if err != nil {
					t.Fatal(err)
				}
				to := t.TempDir()
				w, _, err := ImportNew(to, Source{Path: name, File: true}, cred(p))
				if err != nil {
					t.Fatal(err)
				}
				w.Close()
				old = to
			}
			v.Close()
			if how == "folder" {
				paste(t, dir, old)
			}
		}
		v := unlock(t, dir, p)
		first := text(t, v, "2026-02-03")
		put(t, v, "2026-02-03", first+" And more.")
		put(t, v, "2026-03-01", "only in the newer copy")
		v = reopen(t, v, dir, p)
		put(t, v, "2026-01-01", "Rewritten from scratch.")
		put(t, v, "2026-03-01", "only in the newer copy, edited")
		v.Close()

		paste(t, old, dir)
		v = unlock(t, dir, p)
		want := map[string]string{"2026-01-01": "Rewritten from scratch.", "2026-02-03": first + " And more.", "2026-03-01": "only in the newer copy, edited"}
		for round := range 3 {
			for d, s := range want {
				if got := text(t, v, d); got != s {
					t.Fatalf("%s, round %d, %s: %q", how, round, d, got)
				}
			}
			if k := kinds(v); round == 0 && k != "rescued" || round > 0 && k != "" {
				t.Fatalf("%s, round %d: %v", how, round, v.Problems())
			}
			if round == 0 {
				if e, err := v.Previous("2026-01-01"); err != nil || e.Text != "First day, second text." {
					t.Fatal(how, "the pasted text should be the previous version", e, err)
				}
			}
			v = reopen(t, v, dir, p)
		}
		all, _ := filepath.Glob(filepath.Join(dir, "e-*", "*", packName+"*"))
		if len(all) > 3 {
			t.Fatal("old spare copies pile up", all)
		}
	}
}

func TestPastedCopyWithItsOwnChanges(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-01-01", "shared")
	put(t, v, "2026-01-02", "stays here")
	v.Close()
	pc := t.TempDir()
	paste(t, dir, pc)

	v = unlock(t, dir, pass)
	put(t, v, "2026-01-01", "written on the stick")
	v.Close()
	p := unlock(t, pc, pass)
	put(t, p, "2026-01-01", "written on the computer")
	if err := p.Delete("2026-01-02"); err != nil {
		t.Fatal(err)
	}
	p.Close()

	paste(t, pc, dir)
	v = unlock(t, dir, pass)
	got := text(t, v, "2026-01-01")
	if !strings.Contains(got, "on the stick") || !strings.Contains(got, "on the computer") || strings.Contains(got, "shared") {
		t.Fatalf("%q", got)
	}
	// Copying files over does not remove any, and neither does the program.
	if got := text(t, v, "2026-01-02"); got != "stays here" || kinds(v) != "rescued" {
		t.Fatalf("%q %v", got, v.Problems())
	}
}

func TestRescueOnAWriteProtectedDrive(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-01-01", "old")
	v.Close()
	old := t.TempDir()
	paste(t, dir, old)
	v = unlock(t, dir, pass)
	put(t, v, "2026-01-01", "new")
	v.Close()
	paste(t, old, dir)
	st, err := openStore(os.DirFS(dir), cred(pass))
	if err != nil {
		t.Fatal(err)
	}
	r := &Vault{store: *st, dir: dir, readOnly: true, cache: map[string][]byte{}, checked: map[string]bool{}, packed: map[byte]int{}, stray: map[byte]bool{}, known: map[string]string{}, stop: make(chan struct{}), packs: make(chan struct{}), loaded: make(chan struct{})}
	if err := r.loadIndex(); err != nil {
		t.Fatal(err)
	}
	go r.load()
	r.Wait()
	if got := text(t, r, "2026-01-01"); got != "new" {
		t.Fatalf("%q", got)
	}
	r.Close()
	v = unlock(t, dir, pass) // and later, where it can be written
	if got := text(t, v, "2026-01-01"); got != "new" || kinds(v) != "rescued" {
		t.Fatalf("%q %v", got, v.Problems())
	}
}

func TestDeletingRemovesEverySpareCopy(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-01-01", "private")
	n := v.nameOf("2026-01-01")
	shard := filepath.Join(dir, filepath.FromSlash(filepath.Dir(n)))
	v.Close()
	for _, extra := range []string{"pack", "pack-aaaaaaaa"} { // of an earlier version, or pasted
		b, _ := filepath.Glob(filepath.Join(shard, "pack-*"))
		raw, _ := os.ReadFile(b[0])
		os.WriteFile(filepath.Join(shard, extra), raw, 0o600)
	}
	v = unlock(t, dir, pass)
	if err := v.Delete("2026-01-01"); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(shard); len(left) != 0 {
		t.Fatal("still there:", left)
	}
	if v = reopen(t, v, dir, pass); len(v.List()) != 0 || len(v.Problems()) != 0 {
		t.Fatal(v.List(), v.Problems())
	}
}

// Random days in the life of a diary: writing, locking, crashing, changing the
// passphrase, and now and then an older copy pasted over it. Whatever was there
// when the diary was last locked has to survive all of it.
func TestNothingIsLostByPasting(t *testing.T) {
	t.Parallel()
	length := 4 * time.Second
	if s, err := time.ParseDuration(os.Getenv("SOAK")); err == nil {
		length = s
	}
	for part := range uint64(6) {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			for seed := part*1000 + 1; time.Since(start) < length; seed++ {
				randomLife(t, seed)
			}
		})
	}
}

func randomLife(t *testing.T, seed uint64) {
	r := rand.New(rand.NewPCG(seed, 7))
	dir := filepath.Join(t.TempDir(), "diary")
	v, _, err := Create(dir, cred(pass), Standard, false)
	if err != nil {
		t.Fatal(err)
	}
	now, safe := map[string]string{}, map[string]string{}
	var copies []string
	var log []string
	serial := 0
	for range 25 {
		switch n := r.IntN(10); {
		case n < 6:
			d := fmt.Sprintf("2026-01-%02d", 1+r.IntN(6))
			serial++
			s := fmt.Sprintf("<%d>", serial)
			switch r.IntN(4) {
			case 0, 1:
				s = now[d] + s
			case 2: // take the last word out again
				if i := strings.LastIndex(now[d], "<"); i > 0 {
					s = now[d][:i]
				}
			}
			log = append(log, d+"="+s)
			put(t, v, d, s)
			now[d] = s
		case n < 8:
			log = append(log, "lock")
			v = reopen(t, v, dir, pass)
			if k := kinds(v); k != "" {
				t.Fatalf("seed %d %v: %v", seed, log, v.Problems())
			}
			safe = maps.Clone(now)
		case n < 9: // a crash: go on with what is on the drive right now
			log = append(log, "crash")
			to := filepath.Join(t.TempDir(), "diary")
			paste(t, dir, to)
			v.Close()
			dir = to
			v = unlock(t, dir, pass)
			if k := kinds(v); k != "" {
				t.Fatalf("seed %d %v: %v", seed, log, v.Problems())
			}
		default:
			v.Close()
			safe = maps.Clone(now)
			if len(copies) > 0 && r.IntN(2) == 0 {
				log = append(log, "paste")
				paste(t, copies[r.IntN(len(copies))], dir)
			} else {
				log = append(log, "copy")
				c := t.TempDir()
				paste(t, dir, c)
				copies = append(copies, c)
			}
			v = unlock(t, dir, pass)
		}
		for d, s := range safe {
			if got := text(t, v, d); got != now[d] && got != s {
				t.Fatalf("seed %d, %s: %q instead of %q\n%v\n%v", seed, d, got, now[d], log, v.Problems())
			}
		}
	}
	v.Close()
}
