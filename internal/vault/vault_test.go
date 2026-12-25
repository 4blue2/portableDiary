package vault

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"portablediary/internal/crypt"
)

const pass = "correct horse battery"

func TestMain(m *testing.M) {
	testKDF = func(k *crypt.KDF) { k.ArgonTime, k.ArgonMemKiB, k.ScryptLogN = 1, 8<<10, 12 }
	os.Exit(m.Run())
}

func cred(p string) Credential { return Credential{Kind: KindPass, Secret: []byte(p)} }

func create(t *testing.T) (*Vault, string, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "diary")
	v, code, err := Create(dir, cred(pass), Standard, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	return v, dir, code
}

const Standard = crypt.Standard

func put(t *testing.T, v *Vault, date, text string) {
	t.Helper()
	if _, err := v.Put(date, text); err != nil {
		t.Fatal(err)
	}
}

func text(t *testing.T, v *Vault, date string) string {
	t.Helper()
	e, _, err := v.Get(date)
	if err != nil {
		t.Fatal(err)
	}
	return e.Text
}

func reopen(t *testing.T, v *Vault, dir, p string) *Vault {
	t.Helper()
	v.Close()
	w, err := Unlock(dir, cred(p))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	w.Wait()
	return w
}

func file(v *Vault, date, ext string) string {
	return filepath.Join(v.dir, filepath.FromSlash(v.name(date))) + ext
}

func TestRoundTripAndCredentials(t *testing.T) {
	t.Parallel()
	v, dir, code := create(t)
	put(t, v, "2026-12-24", "Dear diary.\r\nToday was good. ✓ ημερολόγιο")
	if _, err := Unlock(dir, cred(pass)); !errors.Is(err, ErrInUse) {
		t.Fatalf("second open: %v", err)
	}
	v = reopen(t, v, dir, pass)
	if got := text(t, v, "2026-12-24"); got != "Dear diary.\nToday was good. ✓ ημερολόγιο" {
		t.Fatalf("%q", got)
	}
	v.Close()
	if _, err := Unlock(dir, cred("wrong horse battery")); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	r, err := Unlock(dir, Credential{Kind: KindRecovery, Secret: []byte(strings.ToLower(code))})
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
}

func TestKeyFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	kf := bytes.Repeat([]byte{9}, 64)
	v, _, err := Create(dir, Credential{Secret: []byte(pass), KeyFile: kf}, Standard, false)
	if err != nil {
		t.Fatal(err)
	}
	v.Close()
	if i := Inspect(dir); !i.KeyFile || i.Recovery {
		t.Fatalf("%+v", i)
	}
	if _, err := Unlock(dir, cred(pass)); !errors.Is(err, ErrWrongKey) {
		t.Fatal("opened without the key file")
	}
	v, err = Unlock(dir, Credential{Kind: KindPass, Secret: []byte(pass), KeyFile: kf})
	if err != nil {
		t.Fatal(err)
	}
	v.Close()
}

// Nothing readable may ever reach the drive: no text, no dates, no names.
func TestNothingLeaks(t *testing.T) {
	t.Parallel()
	v, dir, code := create(t)
	put(t, v, "2026-12-24", "TOPSECRET words here")
	put(t, v, "2026-12-24", "TOPSECRET words changed")
	s := v.Settings()
	s.Theme = "SECRETTHEME"
	v.SetSettings(s)
	v.Close()
	n := 0
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() || d.Name() == "lock" {
			return nil
		}
		b, _ := os.ReadFile(p)
		n++
		for _, bad := range []string{"SECRET", "2026", "words", pass, code, "\"d\""} {
			if bytes.Contains(b, []byte(bad)) || strings.Contains(p[len(dir):], bad) {
				t.Errorf("%s contains %q", p, bad)
			}
		}
		if strings.HasSuffix(p, ".pde") && len(b)%4096 != 0 {
			t.Errorf("%s has a telling size of %d", p, len(b))
		}
		return nil
	})
	if n < 4 {
		t.Fatalf("only %d files checked", n)
	}
}

func TestPreviousVersionAndDelete(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	d := "2026-01-02"
	put(t, v, d, "first")
	v = reopen(t, v, dir, pass)
	put(t, v, d, "second")
	put(t, v, d, "third")
	if e, err := v.Previous(d); err != nil || e.Text != "first" {
		t.Fatalf("previous: %v %v", e, err)
	}
	long := strings.Repeat("a long day. ", 50)
	put(t, v, d, long)
	put(t, v, d, "") // an accident
	if len(v.List()) != 0 {
		t.Fatal("an empty day is listed")
	}
	if e, err := v.Previous(d); err != nil || e.Text != long {
		t.Fatal("the text from before the accident is gone")
	}
	if err := v.Delete(d); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Previous(d); err == nil {
		t.Fatal("previous version survived a delete")
	}
	if exists(file(v, d, ".pde")) || exists(file(v, d, ".old")) {
		t.Fatal("files survived a delete")
	}
}

func TestCrashRecovery(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	d := "2026-03-01"
	put(t, v, d, "old text")
	v = reopen(t, v, dir, pass)

	// Power fails after the temporary file was flushed, before the rename.
	e, _, _, _ := v.getLocked(d)
	e.Rev, e.Text = e.Rev+1, "new text"
	raw, _ := v.sealEntry(e)
	p := file(v, d, ".pde")
	os.WriteFile(p+".tmp", raw, 0o600)
	v = reopen(t, v, dir, pass)
	if got := text(t, v, d); got != "new text" {
		t.Fatalf("complete temp file ignored: %q", got)
	}
	// Power fails while the temporary file is being written.
	os.WriteFile(p+".tmp", raw[:1000], 0o600)
	v = reopen(t, v, dir, pass)
	if got := text(t, v, d); got != "new text" || exists(p+".tmp") {
		t.Fatalf("torn temp file: %q", got)
	}
	// The rename on a FAT stick loses the target, only the temp file is left.
	os.Rename(p, p+".tmp")
	v = reopen(t, v, dir, pass)
	if got := text(t, v, d); got != "new text" || len(v.Problems()) != 0 {
		t.Fatalf("lost rename: %q %v", got, v.Problems())
	}
	// The program dies without saving the index.
	put(t, v, "2026-03-02", "not in the index")
	v.dirty = false
	v = reopen(t, v, dir, pass)
	if got := v.List(); len(got) != 2 || got[1].Title != "not in the index" {
		t.Fatalf("unindexed day not adopted: %+v", got)
	}
	// The index itself is destroyed.
	v.Close()
	os.WriteFile(filepath.Join(dir, v.head.Gen, indexName), []byte("garbage"), 0o600)
	v = reopen(t, v, dir, pass)
	if len(v.List()) != 2 || len(v.Problems()) != 1 || v.Problems()[0].Kind != "index" {
		t.Fatalf("index rebuild: %+v %+v", v.List(), v.Problems())
	}
}

func TestDamagedKeyFiles(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-03-01", "x")
	gen := v.head.Gen
	for _, broken := range []string{headerFile, filepath.Join(gen, headerCopy)} {
		v.Close()
		os.WriteFile(filepath.Join(dir, broken), []byte("{"), 0o600)
		v = reopen(t, v, dir, pass)
		if _, err := readHeader(os.DirFS(dir), filepath.ToSlash(broken)); err != nil {
			t.Fatalf("%s was not repaired: %v", broken, err)
		}
	}
}

func TestTamperingIsReported(t *testing.T) {
	t.Parallel()
	for _, spare := range []bool{false, true} {
		v, dir, _ := create(t)
		for i := 1; i <= 5; i++ {
			put(t, v, fmt.Sprintf("2026-05-%02d", i), fmt.Sprintf("day %d", i))
		}
		stale, _ := os.ReadFile(file(v, "2026-05-01", ".pde"))
		put(t, v, "2026-05-01", "day 1, edited")
		f := func(n int) string { return file(v, fmt.Sprintf("2026-05-%02d", n), ".pde") }
		files := []string{"", f(1), f(2), f(3), f(4), f(5)}
		v.Close()
		packs, _ := filepath.Glob(filepath.Join(dir, "e-*", "*", packName+"-*"))
		if len(packs) == 0 {
			t.Fatal("no packs were written")
		}
		if !spare {
			for _, p := range packs {
				os.WriteFile(p, []byte(packMagic+"nonsense"), 0o600)
			}
		}
		os.WriteFile(files[1], stale, 0o600) // replaced by an old copy
		os.Remove(files[2])                  // deleted
		b, _ := os.ReadFile(files[3])
		b[2000] ^= 1
		os.WriteFile(files[3], b, 0o600) // damaged
		b4, _ := os.ReadFile(files[4])
		os.WriteFile(files[5], b4, 0o600) // swapped for another day
		v = reopen(t, v, dir, pass)
		got := map[string]string{}
		for _, p := range v.Problems() {
			got[p.Date] = p.Kind
		}
		want := map[string]string{"2026-05-01": "rollback", "2026-05-02": "missing", "2026-05-03": "damaged", "2026-05-05": "damaged"}
		for d := range want {
			if spare {
				want[d] = "repaired"
			}
			if got[d] != want[d] {
				t.Errorf("spare %t, %s: got %q, want %q", spare, d, got[d], want[d])
			}
		}
		if len(got) != len(want) {
			t.Errorf("unexpected problems: %v", got)
		}
		if spare { // everything is back, and stays back
			v = reopen(t, v, dir, pass)
			if len(v.Problems()) != 0 || text(t, v, "2026-05-01") != "day 1, edited" || text(t, v, "2026-05-02") != "day 2" || text(t, v, "2026-05-05") != "day 5" {
				t.Errorf("not repaired: %+v", v.Problems())
			}
		}
	}
}

// A deleted day must not live on in the spare copies.
func TestDeleteClearsSpareCopy(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-05-01", "to be deleted")
	name := filepath.Base(v.name("2026-05-01"))
	v = reopen(t, v, dir, pass)
	if err := v.Delete("2026-05-01"); err != nil {
		t.Fatal(err)
	}
	check := func() {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, _ error) error {
			if b, _ := os.ReadFile(p); strings.Contains(p, name) || bytes.Contains(b, []byte(name)) {
				t.Errorf("%s still has the deleted day", p)
			}
			return nil
		})
	}
	check()
	v = reopen(t, v, dir, pass)
	check()
	if len(v.List()) != 0 || len(v.Problems()) != 0 {
		t.Fatal(v.List(), v.Problems())
	}
}

func TestSearch(t *testing.T) {
	t.Parallel()
	v, _, _ := create(t)
	put(t, v, "2025-07-01", "Swimming in Crete. The sea was warm.")
	put(t, v, "2026-07-01", "Swimming again, but the SEA was cold.")
	put(t, v, "2026-08-15", "Καλημέρα! Ο Γιώργος ήρθε στο café.")
	put(t, v, "2026-08-16", "Nothing special.")
	q := func(words, dates string) string {
		from, to, err := ParseDates(dates, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		hits, err := v.Search(words, from, to)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, h := range hits {
			out = append(out, h.Date)
		}
		return strings.Join(out, " ")
	}
	for _, c := range [][3]string{
		{"sea", "", "2026-07-01 2025-07-01"},
		{"swimming sea", "2026", "2026-07-01"},
		{`"sea was warm"`, "", "2025-07-01"},
		{"sea -cold", "", "2025-07-01"},
		{"", "2026-08", "2026-08-16 2026-08-15"},
		{"", "15/8/2026", "2026-08-15"},
		{"καλημερα", "", "2026-08-15"},
		{"ΓΙΩΡΓΟΣ", "aug 2026", "2026-08-15"},
		{"cafe", "2026-08-01..", "2026-08-15"},
		{"sea", "2026-08", ""},
		{"absent", "", ""},
	} {
		if got := q(c[0], c[1]); got != c[2] {
			t.Errorf("search %q in %q: got %q, want %q", c[0], c[1], got, c[2])
		}
	}
	hits, _ := v.Search("καλημερα", "", "")
	if p := hits[0].Snips[0]; !slices.Contains(p, Part{"Καλημέρα", true}) {
		t.Errorf("highlight is off: %+v", p)
	}
}

func TestParseDates(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"2026": "2026-01-01 2026-12-31", "2026-02": "2026-02-01 2026-02-28", "2024-2": "2024-02-01 2024-02-29",
		"24/12/2025": "2025-12-24 2025-12-24", "2025.1.5": "2025-01-05 2025-01-05", "12/2025": "2025-12-01 2025-12-31",
		"today": "2026-01-15 2026-01-15", "yesterday": "2026-01-14 2026-01-14", "last month": "2025-12-01 2025-12-31",
		"last year": "2025-01-01 2025-12-31", "5 dec 2025": "2025-12-05 2025-12-05", "March": "2026-03-01 2026-03-31",
		"2025-11..2026-01": "2025-11-01 2026-01-31", "2025 to 2026": "2025-01-01 2026-12-31", "..2025": " 2025-12-31",
	} {
		a, b, err := ParseDates(in, now)
		if err != nil || a+" "+b != want {
			t.Errorf("%q: %q %q %v", in, a, b, err)
		}
	}
	for _, bad := range []string{"2026-13", "2026-02-30", "soon", "2026-05..2026-01", "99999"} {
		if a, b, err := ParseDates(bad, now); err == nil {
			t.Errorf("%q accepted as %s %s", bad, a, b)
		}
	}
}

func TestBackupRestoreMerge(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-01-01", "shared")
	put(t, v, "2026-01-02", "will grow here")
	put(t, v, "2026-01-03", "will grow there")
	put(t, v, "2026-01-04", "will conflict")
	put(t, v, "2026-01-05", "will be deleted here")
	out := t.TempDir()
	if _, err := v.Backup(dir); err == nil {
		t.Fatal("backup into the data folder accepted")
	}
	zipped, err := v.Backup(out)
	if err != nil {
		t.Fatal(err)
	}
	// Put the backup on "the other computer".
	dir2 := filepath.Join(t.TempDir(), "diary")
	if err := Restore(zipped, dir2); err != nil {
		t.Fatal(err)
	}
	if err := Restore(zipped, dir2); err == nil {
		t.Fatal("restore over an existing diary accepted")
	}
	w, err := Unlock(dir2, cred(pass))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	time.Sleep(1100 * time.Millisecond) // time stamps have a resolution of 1 s
	put(t, w, "2026-01-03", "grown there")
	put(t, w, "2026-01-04", "their version")
	put(t, w, "2026-01-06", "new there")
	put(t, v, "2026-01-02", "grown here")
	put(t, v, "2026-01-04", "my version")
	v.Delete("2026-01-05")
	w.Close()

	r, err := v.Merge(dir2, cred(pass))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Added, []string{"2026-01-06"}) || !slices.Equal(r.Updated, []string{"2026-01-03"}) || !slices.Equal(r.Combined, []string{"2026-01-04"}) || r.Same != 3 {
		t.Fatalf("%+v", r)
	}
	if text(t, v, "2026-01-02") != "grown here" || text(t, v, "2026-01-03") != "grown there" || text(t, v, "2026-01-05") != "" {
		t.Fatal("wrong side won")
	}
	if c := text(t, v, "2026-01-04"); !strings.Contains(c, "my version") || !strings.Contains(c, "their version") {
		t.Fatalf("conflict lost text: %q", c)
	}
	// Merging again must change nothing.
	if r, err = v.Merge(dir2, cred(pass)); err != nil || len(r.Added)+len(r.Updated)+len(r.Combined) != 0 {
		t.Fatalf("second merge: %+v %v", r, err)
	}
	if _, err := v.Merge(dir, cred(pass)); err == nil {
		t.Fatal("merged with itself")
	}
	if r, err = v.Merge(zipped, cred(pass)); err != nil || len(r.Added)+len(r.Updated)+len(r.Combined) != 0 {
		t.Fatalf("merge from the archive: %+v %v", r, err)
	}
}

func TestRestoreIgnoresForeignPaths(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	evil := filepath.Join(base, "evil.zip")
	f, _ := os.Create(evil)
	z := zip.NewWriter(f)
	for _, n := range []string{"diary/../../pwned", "/abs", "diary/vault.json", "diary/run.exe", `diary\..\x`} {
		w, _ := z.Create(n)
		w.Write([]byte("{}"))
	}
	z.Close()
	f.Close()
	dir := filepath.Join(base, "a", "diary")
	if err := Restore(evil, dir); err != nil {
		t.Fatal(err)
	}
	var got []string
	filepath.WalkDir(base, func(p string, d fs.DirEntry, _ error) error {
		if !d.IsDir() {
			got = append(got, filepath.Base(p))
		}
		return nil
	})
	if !slices.Equal(got, []string{"vault.json", "evil.zip"}) {
		t.Fatalf("unexpected files: %v", got)
	}
}

func TestChangePassphrase(t *testing.T) {
	t.Parallel()
	v, dir, oldCode := create(t)
	put(t, v, "2026-01-01", "one")
	v = reopen(t, v, dir, pass)
	put(t, v, "2026-01-01", "one more")
	put(t, v, "2026-01-02", "two")
	oldGen := v.head.Gen
	oldBackup, err := v.Backup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const pass2 = "a completely new passphrase"
	code, err := v.ChangePassphrase(cred(pass2), Standard, true)
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, oldGen)) {
		t.Fatal("the old generation is still there")
	}
	put(t, v, "2026-01-03", "three")
	v.Close()
	for _, c := range []Credential{cred(pass), {Kind: KindRecovery, Secret: []byte(oldCode)}} {
		if _, err := Unlock(dir, c); err == nil {
			t.Fatal("an old credential still works")
		}
	}
	r, err := Unlock(dir, Credential{Kind: KindRecovery, Secret: []byte(code)})
	if err != nil {
		t.Fatal(err)
	}
	v = reopen(t, r, dir, pass2)
	if len(v.List()) != 3 || text(t, v, "2026-01-01") != "one more" || len(v.Problems()) != 0 {
		t.Fatalf("%+v %+v", v.List(), v.Problems())
	}
	if e, err := v.Previous("2026-01-01"); err != nil || e.Text != "one" {
		t.Fatal("previous version lost")
	}
	v.Close()

	// The trap: an old backup is unpacked over the newer diary.
	z, _ := zip.OpenReader(oldBackup)
	defer z.Close()
	if err := os.CopyFS(filepath.Join(filepath.Dir(dir), "x"), z); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(filepath.Dir(dir), "x", "diary")
	filepath.WalkDir(src, func(p string, d fs.DirEntry, _ error) error {
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dir, rel), 0o700)
		}
		b, _ := os.ReadFile(p)
		return os.WriteFile(filepath.Join(dir, rel), b, 0o600)
	})
	v = reopen(t, v, dir, pass) // the old passphrase shows the old state ...
	if len(v.List()) != 2 || len(v.Problems()) != 1 || v.Problems()[0].Kind != "other" {
		t.Fatalf("%+v %+v", v.List(), v.Problems())
	}
	v = reopen(t, v, dir, pass2) // ... and the new one still has everything
	if len(v.List()) != 3 || text(t, v, "2026-01-03") != "three" {
		t.Fatalf("newer days were lost: %+v", v.List())
	}
}

func TestInterruptedPassphraseChange(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-01-01", "one")
	v.Close()
	half := filepath.Join(dir, "e-aaaaaaaaaa", "a")
	os.MkdirAll(half, 0o700)
	os.WriteFile(filepath.Join(half, strings.Repeat("a", 32)+".pde"), []byte("x"), 0o600)
	v = reopen(t, v, dir, pass)
	if exists(filepath.Dir(half)) || text(t, v, "2026-01-01") != "one" || len(v.Problems()) != 0 {
		t.Fatal("leftovers of an interrupted change were not cleaned up")
	}
}

func TestNewRecoveryCode(t *testing.T) {
	t.Parallel()
	v, dir, old := create(t)
	code, err := v.NewRecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	v.Close()
	if _, err := Unlock(dir, Credential{Kind: KindRecovery, Secret: []byte(old)}); err == nil {
		t.Fatal("the old code still works")
	}
	w, err := Unlock(dir, Credential{Kind: KindRecovery, Secret: []byte(code)})
	if err != nil {
		t.Fatal(err)
	}
	reopen(t, w, dir, pass)
}

func TestExport(t *testing.T) {
	t.Parallel()
	v, _, _ := create(t)
	put(t, v, "2026-12-24", "readable")
	root, n, err := v.Export(t.TempDir())
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	b, err := os.ReadFile(filepath.Join(root, "2026", "12-December", "2026-12-24.txt"))
	if err != nil || string(b) != "readable" {
		t.Fatal(string(b), err)
	}
}

func TestDriveDisappears(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-01-01", "one")
	if v.lock != nil {
		v.lock.Close() // Windows would refuse the rename below otherwise
	}
	if err := os.Rename(dir, dir+"-unplugged"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Put("2026-01-01", "one two"); err == nil {
		t.Fatal("saving to a missing drive reported success")
	}
	v.Close()
	if v.master.Bytes() != nil {
		t.Fatal("the keys survived")
	}
}

func TestValidation(t *testing.T) {
	t.Parallel()
	v, _, _ := create(t)
	for _, d := range []string{"", "2026-02-30", "../../etc", "1500-01-01", "2026-1-1"} {
		if _, err := v.Put(d, "x"); err == nil {
			t.Errorf("date %q accepted", d)
		}
	}
	if _, err := v.Put("2026-01-01", strings.Repeat("x", maxText+1)); err == nil {
		t.Error("oversized text accepted")
	}
	if _, _, err := Create(t.TempDir(), cred("short"), Standard, false); err == nil {
		t.Error("weak passphrase accepted")
	}
}

func TestTenYears(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip()
	}
	v, dir, _ := create(t)
	day := time.Date(2016, 1, 1, 0, 0, 0, 0, time.UTC)
	body := strings.Repeat("Woke up, had coffee, went for a walk. ", 40)
	const days = 3650
	var mu sync.Mutex
	parallel(days, func(i int) {
		d := day.AddDate(0, 0, i).Format(iso)
		e := &Entry{Date: d, Rev: 1, Text: body + d}
		if i == 1234 {
			e.Text += " needle"
		}
		raw, _ := v.sealEntry(e)
		os.WriteFile(file(v, d, ".pde"), raw, 0o600)
		mu.Lock()
		v.ix.Days[d], v.cache[d] = e.sealedDay(raw), raw
		mu.Unlock()
	})
	v.dirty = true
	v.Close()
	t0 := time.Now()
	w, err := Unlock(dir, cred(pass))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	t1 := time.Now()
	hits, _ := w.Search("needle", "", "") // at once, without waiting for the check
	t2 := time.Now()
	w.Search("needle", "", "")
	t3 := time.Now()
	if t2.Sub(t1) > 3*time.Second {
		t.Errorf("the first search took %v", t2.Sub(t1))
	}
	if len(hits) != 1 || len(w.List()) != days {
		t.Fatal(len(hits), len(w.List()))
	}
	t.Logf("%d days: open %v, first search %v, next search %v", days, t1.Sub(t0), t2.Sub(t1), t3.Sub(t2))
}

func TestOwnDictionary(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	for _, w := range []string{"Zorbas", "Chania", "Chania", " Xanthippos "} {
		if err := v.Learn(w, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, w := range []string{"", "two words", "a\x00b", strings.Repeat("x", 300)} {
		if v.Learn(w, true) == nil {
			t.Errorf("accepted %q", w)
		}
	}
	if err := v.Learn("Zorbas", false); err != nil {
		t.Fatal(err)
	}
	want := []string{"Chania", "Xanthippos"}
	v = reopen(t, v, dir, pass)
	if got := v.Words(); !slices.Equal(got, want) {
		t.Fatalf("after reopening: %q", got)
	}
	if _, err := v.ChangePassphrase(cred("another long passphrase"), Standard, false); err != nil {
		t.Fatal(err)
	}
	v = reopen(t, v, dir, "another long passphrase")
	if got := v.Words(); !slices.Equal(got, want) {
		t.Fatalf("after a new passphrase: %q", got)
	}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if b, err := os.ReadFile(p); err == nil && bytes.Contains(b, []byte("Xanthippos")) {
			t.Errorf("%s holds a word of the dictionary in the clear", p)
		}
		return nil
	})
	v.Close()
	o, _, _ := create(t)
	o.Learn("Aristos", true)
	if _, err := o.Merge(dir, cred("another long passphrase")); err != nil {
		t.Fatal(err)
	}
	if got := o.Words(); !slices.Equal(got, []string{"Aristos", "Chania", "Xanthippos"}) {
		t.Fatalf("after merging: %q", got)
	}
}

// A diary from before there was a spell checker has it switched on.
func TestSettingsFromOlderVersions(t *testing.T) {
	var s Settings
	json.Unmarshal([]byte(`{"theme":"amber","autolock":2,"live":true,"size":18}`), &s)
	if s = s.clean(); s.Spell != "en" || s.Theme != "amber" || !s.Live {
		t.Fatalf("%+v", s)
	}
	if s.Spell = "off"; s.clean().Spell != "off" {
		t.Fatal("it cannot be switched off")
	}
}
