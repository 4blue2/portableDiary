package vault

import (
	"archive/zip"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func locate(t *testing.T, p, own string) Source {
	t.Helper()
	s, err := Locate(p, own)
	if err != nil {
		t.Fatal(p, err)
	}
	return s
}

func export(t *testing.T, v *Vault, to string) string {
	t.Helper()
	f, lost, err := v.Export(to)
	if err != nil || lost != 0 {
		t.Fatal(lost, err)
	}
	return f
}

func (r *Imported) counts() [5]int {
	return [5]int{len(r.Added), len(r.Updated), len(r.Combined), r.Same, r.Unreadable}
}

// tree lists the files of a folder, with their contents.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != "lock" {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			out[filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	return out
}

// The way it is meant to be used: a stick and a laptop, in both directions.
func TestStickAndLaptop(t *testing.T) {
	t.Parallel()
	drive := t.TempDir()
	stick, laptop := filepath.Join(drive, "portableDiary", "diary"), filepath.Join(t.TempDir(), "home", "portableDiary", "diary")
	v, code, err := Create(stick, cred(pass), Standard, true)
	if err != nil {
		t.Fatal(err)
	}
	put(t, v, "2026-01-01", "shared")
	put(t, v, "2026-01-02", "will grow on the stick")
	put(t, v, "2026-01-03", "will grow on the laptop")
	put(t, v, "2026-01-04", "will change on both")
	put(t, v, "2026-01-05", "will be deleted on the stick")
	set := v.Settings()
	set.Theme, set.Updates, set.Exports = "amber", `E:\`, `E:\`
	if err := errors.Join(v.SetSettings(set), v.Learn("Zorbas", true)); err != nil {
		t.Fatal(err)
	}
	v = reopen(t, v, stick, pass)
	put(t, v, "2026-01-01", "shared, second version")
	v.Close()
	before := tree(t, stick)

	// Only the drive is given. First without the passphrase, and with a wrong one.
	from := locate(t, drive, laptop)
	if from.Path != stick || from.File || from.Changed == 0 {
		t.Fatal(from)
	}
	var need NeedsKey
	if _, _, err := ImportNew(laptop, from, Credential{}); !errors.As(err, &need) || need.KeyFile || !need.Recovery {
		t.Fatal(err)
	}
	if _, _, err := ImportNew(laptop, from, cred("not the passphrase")); !errors.Is(err, ErrWrongKey) {
		t.Fatal(err)
	}
	if exists(laptop) || Inspect(laptop).Exists {
		t.Fatal("a refused import left something behind")
	}
	w, r, err := ImportNew(laptop, from, cred(pass))
	if err != nil || r.counts() != [5]int{5} {
		t.Fatal(r, err)
	}
	if s := w.Settings(); s.Theme != "amber" || s.Updates != "" || s.Exports != "" || !slices.Equal(w.Words(), []string{"Zorbas"}) || len(w.Problems()) != 0 {
		t.Fatal(s, w.Words(), w.Problems())
	}
	if p, err := w.Previous("2026-01-01"); err != nil || p.Text != "shared" || text(t, w, "2026-01-01") != "shared, second version" {
		t.Fatal("the previous version did not come along", err)
	}
	if _, _, err := ImportNew(laptop, from, cred(pass)); err == nil {
		t.Fatal("imported over a diary")
	}
	w = reopen(t, w, laptop, pass)
	w.Close()
	if x := unlockWith(t, laptop, Credential{Kind: KindRecovery, Secret: []byte(code)}); len(x.List()) != 5 {
		t.Fatal("the recovery code does not open the copy")
	} else {
		x.Close()
	}
	if after := tree(t, stick); len(after) != len(before) {
		t.Fatal("the import changed the stick")
	} else {
		for n, b := range before {
			if after[n] != b {
				t.Fatal("the import changed", n)
			}
		}
	}

	// Write on both sides, and bring them together without any passphrase.
	time.Sleep(1100 * time.Millisecond) // time stamps have a resolution of 1 s
	v, w = unlock(t, stick, pass), unlock(t, laptop, pass)
	put(t, w, "2026-01-03", "grown on the laptop")
	put(t, w, "2026-01-04", "laptop version")
	put(t, w, "2026-01-06", "new on the laptop")
	put(t, v, "2026-01-02", "grown on the stick")
	put(t, v, "2026-01-04", "stick version")
	v.Delete("2026-01-05")
	if r, err = v.Import(locate(t, laptop, stick), Credential{}); err != nil || r.counts() != [5]int{1, 1, 1, 3} {
		t.Fatal(r, err)
	}
	if text(t, v, "2026-01-02") != "grown on the stick" || text(t, v, "2026-01-03") != "grown on the laptop" || text(t, v, "2026-01-05") != "" {
		t.Fatal("the wrong side won")
	}
	if c := text(t, v, "2026-01-04"); !strings.Contains(c, "stick version") || !strings.Contains(c, "laptop version") {
		t.Fatal("lost text:", c)
	}
	if r, err = w.Import(locate(t, drive, laptop), Credential{}); err != nil || r.counts() != [5]int{0, 2, 0, 3} {
		t.Fatal(r, err)
	}
	for _, d := range []string{"2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04", "2026-01-06"} {
		if a, b := text(t, v, d), text(t, w, d); a != b || a == "" {
			t.Fatalf("%s: %q and %q", d, a, b)
		}
	}
	// Once more, in every way: nothing left to do.
	file := export(t, v, drive)
	for _, p := range []string{stick, filepath.Join(stick, headerFile), filepath.Join(stick, v.head.Gen), filepath.Dir(stick), file} {
		if r, err = w.Import(locate(t, p, laptop), Credential{}); err != nil || len(r.Added)+len(r.Updated)+len(r.Combined)+r.Unreadable != 0 {
			t.Fatal(p, r, err)
		}
	}
	if r, err = v.Import(locate(t, file, stick), Credential{}); err != nil || r.Same != 5 {
		t.Fatal(r, err)
	}
}

func unlockWith(t *testing.T, dir string, c Credential) *Vault {
	t.Helper()
	v, err := Unlock(dir, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	v.Wait()
	return v
}

func TestExportedFile(t *testing.T) {
	t.Parallel()
	v, dir, code := create(t)
	put(t, v, "2026-01-01", "secret words")
	put(t, v, "2026-01-02", "more of them")
	out := t.TempDir()
	if _, _, err := v.Export(dir); err == nil {
		t.Fatal("exported into the diary itself")
	}
	if _, _, err := v.Export(filepath.Join(out, "nowhere")); err == nil {
		t.Fatal("exported to a folder that does not exist")
	}
	named := filepath.Join(out, "My days.DIARY")
	if f := export(t, v, named); f != named {
		t.Fatal(f)
	}
	if _, _, err := v.Export(named); err == nil {
		t.Fatal("wrote over an exported file")
	}
	// What a stick that was pulled out during an export leaves must not matter.
	auto := export(t, v, out)
	if filepath.Ext(auto) != exportExt || len(tree(t, out)) != 2 {
		t.Fatal(tree(t, out))
	}
	b, _ := os.ReadFile(auto)
	for _, s := range []string{"secret", "words", "more of", "2026-01", pass, code} {
		if bytes.Contains(b, []byte(s)) {
			t.Fatalf("%q can be read in the file", s)
		}
	}

	there := filepath.Join(t.TempDir(), "diary")
	w, r, err := ImportNew(there, locate(t, auto, there), cred(pass))
	if err != nil || r.counts() != [5]int{2} || text(t, w, "2026-01-01") != "secret words" {
		t.Fatal(r, err)
	}
	w = reopen(t, w, there, pass)
	w.Close()

	// Without the passphrase, the recovery code opens it, and nothing else does.
	o, _, wrong := create(t)
	coded := filepath.Join(t.TempDir(), "diary")
	recovery := func(s string) Credential { return Credential{Kind: KindRecovery, Secret: []byte(s)} }
	for _, c := range []Credential{cred("not the passphrase"), recovery(wrong), cred(code)} {
		if _, _, err := ImportNew(coded, locate(t, auto, coded), c); !errors.Is(err, ErrWrongKey) {
			t.Fatal(err)
		}
	}
	if exists(coded) {
		t.Fatal("a refused import left something behind")
	}
	w, r, err = ImportNew(coded, locate(t, auto, coded), recovery(code))
	if err != nil || r.counts() != [5]int{2} || text(t, w, "2026-01-01") != "secret words" {
		t.Fatal(r, err)
	}
	w.Close()

	// A diary with another passphrase asks for it, and ours stays.
	put(t, o, "2026-01-02", "mine")
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	o = unlock(t, o.dir, pass)
	if _, err := o.Import(locate(t, auto, o.dir), Credential{}); !errors.As(err, new(NeedsKey)) {
		t.Fatal(err)
	}
	if r, err := o.Import(locate(t, auto, o.dir), cred(pass)); err != nil || r.counts() != [5]int{1, 0, 1} {
		t.Fatal(r, err)
	}

	// Files that are something else, or not complete.
	bad := func(name string, b []byte, want string) {
		t.Helper()
		p := filepath.Join(out, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Locate(p, dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	pack := func(names ...string) []byte {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for _, n := range names {
			f, _ := z.Create(n)
			f.Write([]byte("{}"))
		}
		z.Close()
		return b.Bytes()
	}
	bad("cut.diary", b[:len(b)/2], "not complete")
	bad("empty.diary", nil, "not a diary")
	bad("photo.diary", []byte("\xff\xd8\xff"), "not a diary")
	bad("holiday.zip", pack("a.jpg", "b.jpg"), "no diary in that file")
	bad("portableDiary-1.4.0.zip", pack("portableDiary/bin/VERSION.sig", "portableDiary/bin/VERSION.txt"), "use Update")
	bad("broken.diary", pack("diary/vault.json"), "cannot be opened")
	for _, p := range []string{filepath.Join(out, "missing"), t.TempDir(), dir} {
		if _, err := Locate(p, dir); err == nil {
			t.Fatal("found a diary in", p)
		}
	}
	// None of them gets in the way of the good ones, and neither does the program.
	for _, n := range []string{"portableDiary", "diary"} {
		os.WriteFile(filepath.Join(out, n), []byte("ELF"), 0o700)
	}
	list := Look(out, dir)
	if len(list) != 2 || !list[0].File {
		t.Fatal(list)
	}
	if s := locate(t, out, dir); !s.File {
		t.Fatal(s)
	}
}

// Diaries and backups of every version that was released can be imported.
func TestImportFromEarlierVersions(t *testing.T) {
	t.Parallel()
	list, _ := os.ReadDir("testdata")
	for _, f := range list {
		t.Run(f.Name(), func(t *testing.T) {
			t.Parallel()
			drive, dir := t.TempDir(), filepath.Join(t.TempDir(), "diary")
			paste(t, filepath.Join("testdata", f.Name()), filepath.Join(drive, "portableDiary", "diary"))
			v, r, err := ImportNew(dir, locate(t, drive, dir), cred(oldPass))
			if err != nil || len(r.Added) < 2 || r.Unreadable != 0 {
				t.Fatal(r, err)
			}
			n := len(r.Added)
			v = reopen(t, v, dir, oldPass)
			if len(v.List()) != n || len(v.Problems()) != 0 {
				t.Fatal(v.Problems())
			}
			// Backups used to be called .zip.
			old := filepath.Join(t.TempDir(), "portableDiary-backup-2026-12-24-101010.zip")
			if err := os.Rename(export(t, v, filepath.Dir(old)), old); err != nil {
				t.Fatal(err)
			}
			o, _, _ := create(t)
			if r, err = o.Import(locate(t, filepath.Dir(old), o.dir), cred(oldPass)); err != nil || len(r.Added) != n || r.Unreadable != 0 {
				t.Fatal(r, err)
			}
		})
	}
}

func TestImportFromLaterVersion(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-01-01", "from the future")
	out := t.TempDir()
	file := export(t, v, out)
	v.Close()
	// The key files say format 2.
	for _, p := range []string{filepath.Join(dir, headerFile), filepath.Join(dir, v.head.Gen, headerCopy)} {
		b, _ := os.ReadFile(p)
		b = bytes.Replace(b, []byte(`"version": 1`), []byte(`"version": 2`), 1)
		os.WriteFile(p, b, 0o600)
	}
	if _, err := Locate(dir, file); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Fatal(err)
	}
}

// failing is a drive on which some files cannot be read, or that disappears.
type failing struct {
	fs.FS
	bad func(string) bool
}

func (f failing) Open(n string) (fs.File, error) {
	if f.bad(n) {
		return nil, &fs.PathError{Op: "read", Path: n, Err: errors.New("bad sector")}
	}
	return f.FS.Open(n)
}

func TestDamagedDaysDoNotStopATransfer(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	var day [4]string // each in a shard of its own, so that they do not share spare copies
	shard := map[string]bool{}
	for n, d := 0, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC); n < len(day); d = d.AddDate(0, 0, 1) {
		if s := filepath.Dir(v.name(d.Format(iso))); !shard[s] {
			shard[s], day[n] = true, d.Format(iso)
			n++
		}
	}
	put(t, v, day[0], "fine")
	put(t, v, day[1], "has a spare copy")
	put(t, v, day[2], "an earlier version")
	v = reopen(t, v, dir, pass)
	put(t, v, day[2], "an earlier version, and more")
	put(t, v, day[3], "will be gone")
	v.Close()
	s, err := openStore(os.DirFS(dir), cred(pass))
	if err != nil {
		t.Fatal(err)
	}
	file := func(d string) string { return filepath.Join(dir, filepath.FromSlash(s.name(d))) + ".pde" }
	noPack := func(d string) {
		packs, _ := filepath.Glob(filepath.Join(filepath.Dir(file(d)), packName+"*"))
		for _, p := range packs {
			os.Remove(p)
		}
	}
	for _, d := range []string{day[1], day[2], day[3]} {
		b, _ := os.ReadFile(file(d))
		b[len(b)/2] ^= 1
		os.WriteFile(file(d), b, 0o600)
	}
	noPack(day[2])
	noPack(day[3])

	o, _, _ := create(t)
	r, err := o.Import(locate(t, dir, o.dir), cred(pass))
	if err != nil || r.counts() != [5]int{3, 0, 0, 0, 2} {
		t.Fatal(r, err)
	}
	if text(t, o, day[1]) != "has a spare copy" || text(t, o, day[2]) != "an earlier version" {
		t.Fatal("not everything that could be read was imported")
	}
	there := filepath.Join(t.TempDir(), "diary")
	w, r, err := ImportNew(there, locate(t, dir, there), cred(pass))
	if err != nil || r.Unreadable != 2 {
		t.Fatal(r, err)
	}
	if text(t, w, day[0]) != "fine" || text(t, w, day[1]) != "has a spare copy" || text(t, w, day[2]) != "an earlier version" {
		t.Fatal("not everything that could be read was imported")
	}
	w.Close()

	// A file that cannot be read at all is left out of an export, and counted.
	bad := s.name(day[0])
	x := unlock(t, there, pass)
	x.fsys = failing{x.fsys, func(n string) bool { return n == bad+".pde" }}
	f, lost, err := x.Export(t.TempDir())
	if err != nil || lost != 1 {
		t.Fatal(lost, err)
	}
	if _, err := Locate(f, there); err != nil {
		t.Fatal(err)
	}
	// But if the drive is gone, there is no file.
	x.fsys = failing{x.fsys, func(string) bool { return true }}
	out := t.TempDir()
	if _, _, err := x.Export(out); err == nil || len(tree(t, out)) != 0 {
		t.Fatal(err, tree(t, out))
	}
}

func TestStickPulledOutDuringImport(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	for _, d := range []string{"2026-01-01", "2026-01-02", "2026-01-03"} {
		put(t, v, d, "text of "+d)
	}
	v.Close()
	other, err := openStore(os.DirFS(dir), cred(pass))
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	other.fsys = failing{other.fsys, func(n string) bool {
		if strings.HasSuffix(n, indexName) {
			reads++ // the first thing that is copied, and then the stick is gone
		}
		return reads > 0
	}}
	work := t.TempDir()
	if err := other.copyTo(work); err == nil {
		t.Fatal("half a diary was accepted")
	}

	// What a crash in the middle leaves does not count as a diary, does not
	// stop the next attempt, and goes away.
	there := filepath.Join(t.TempDir(), "diary")
	left := filepath.Join(there, importing+"123", v.head.Gen)
	os.MkdirAll(left, 0o700)
	os.WriteFile(filepath.Join(left, headerCopy), []byte("{}"), 0o600)
	if Inspect(there).Exists {
		t.Fatal("an unfinished import counts as a diary")
	}
	w, r, err := ImportNew(there, locate(t, dir, there), cred(pass))
	if err != nil || len(r.Added) != 3 {
		t.Fatal(r, err)
	}
	w.Close()
	if list, _ := filepath.Glob(filepath.Join(there, ".import*")); len(list) != 0 {
		t.Fatal(list)
	}
}

func TestImportOfADiaryInUse(t *testing.T) {
	t.Parallel()
	v, dir, _ := create(t)
	put(t, v, "2026-01-01", "saved a moment ago") // the index does not know it yet
	there := filepath.Join(t.TempDir(), "diary")
	w, r, err := ImportNew(there, locate(t, dir, there), cred(pass))
	if err != nil || len(r.Added) != 1 || text(t, w, "2026-01-01") != "saved a moment ago" {
		t.Fatal(r, err)
	}
	w.Close()
	if _, err := v.Import(Source{Path: dir}, Credential{}); err == nil {
		t.Fatal("imported itself")
	}
}

func TestImportWritesOnlyDiaryFiles(t *testing.T) {
	t.Parallel()
	v, _, _ := create(t)
	put(t, v, "2026-01-01", "text")
	good := export(t, v, t.TempDir())
	base := t.TempDir()
	evil := filepath.Join(base, "evil.diary")
	z, _ := zip.OpenReader(good)
	defer z.Close()
	f, _ := os.Create(evil)
	out := zip.NewWriter(f)
	for _, e := range z.File {
		if err := out.Copy(e); err != nil {
			t.Fatal(err)
		}
	}
	shard := "diary/" + v.head.Gen + "/a/"
	for _, n := range []string{"diary/../../pwned", "/abs", "diary/run.exe", `diary\..\x`, shard + "run.exe", shard + "../../../../pwned", shard + strings.Repeat("a", 28) + ":exe.pde"} {
		w, _ := out.Create(n)
		w.Write([]byte("{}"))
	}
	out.Close()
	f.Close()
	dir := filepath.Join(base, "a", "diary")
	w, r, err := ImportNew(dir, locate(t, evil, dir), cred(pass))
	if err != nil || len(r.Added) != 1 {
		t.Fatal(r, err)
	}
	w.Close()
	for n := range tree(t, base) {
		if s := strings.TrimPrefix(n, "a/diary/"); n != "evil.diary" && !fileRe.MatchString(s) && !packRe.MatchString(filepath.Base(s)) {
			t.Fatal("unexpected file", n)
		}
	}
}
