package vault

import (
	"bytes"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"portablediary/internal/crypt"
)

// Each shard folder has a "pack": one file with a second copy of the shard's
// encrypted days. Reading thousands of small files is slow on USB sticks and
// where a virus scanner looks at each one; reading 32 packs is not. So search
// works from the packs, while the files are checked in the background.
//
// The files remain the diary. A pack is only trusted for a day if it holds
// exactly the version the index knows, and then it can repair a damaged file.
//
// Every pack has a name of its own, which the index records. So if somebody
// copies an older diary over this one, which replaces the days and the index,
// the newer packs survive next to them, and rescue puts the newer days back.
const (
	packName  = "pack" // the whole name until version 1.1, now with a suffix
	packMagic = "PDP1"
)

var (
	packRe    = regexp.MustCompile(`^pack(-[a-z2-7]{8})?$`)
	oldPackRe = regexp.MustCompile(`^pack(-[a-z2-7]{8})?(\.tmp)?$`)
)

func newPackName() string {
	return packName + "-" + strings.ToLower(base32.StdEncoding.EncodeToString(crypt.Random(5)))
}

// packFiles lists the packs in a shard folder. Normally there is one.
func (v *Vault) packFiles(c string) []string {
	var out []string
	list, _ := fs.ReadDir(v.fsys, path.Join(v.head.Gen, c))
	for _, f := range list {
		if packRe.MatchString(f.Name()) {
			out = append(out, f.Name())
		}
	}
	return out
}

// sum identifies one version of a sealed day: the end of its authentication tag.
func sum(raw []byte) string {
	return base64.RawStdEncoding.EncodeToString(raw[max(0, len(raw)-9):])
}

func (e *Entry) sealedDay(raw []byte) *Day {
	d := e.day()
	d.Sum = sum(raw)
	return d
}

func unpack(b []byte) map[string][]byte {
	out := map[string][]byte{}
	b, ok := bytes.CutPrefix(b, []byte(packMagic))
	for ok && len(b) >= 36 {
		name, n := string(b[:32]), int(binary.BigEndian.Uint32(b[32:]))
		if b = b[36:]; n > len(b) {
			break
		}
		out[name] = b[:n:n]
		b = b[n:]
	}
	return out
}

// loadPacks fills the cache with every day whose spare copy is current.
func (v *Vault) loadPacks() {
	parallel(len(shards), func(i int) {
		c := shards[i : i+1]
		v.mu.RLock()
		name := v.ix.Packs[c]
		v.mu.RUnlock()
		if !packRe.MatchString(name) {
			return
		}
		b, err := fs.ReadFile(v.fsys, path.Join(v.head.Gen, c, name))
		if err != nil {
			return
		}
		days := unpack(b)
		n := len(days)
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.closed {
			return
		}
		if v.trustLocked(days); len(days) == 0 {
			v.packed[c[0]] = n
		}
	})
}

// trustLocked moves the days that are exactly what the index knows from a pack
// to the cache.
func (v *Vault) trustLocked(days map[string][]byte) {
	for date, d := range v.ix.Days {
		n := path.Base(v.nameOf(date))
		if raw := days[n]; raw != nil && sum(raw) == d.Sum {
			if v.cache[date] == nil {
				v.cache[date] = raw
			}
			delete(days, n)
		}
	}
}

// rescueLocked looks into packs that the index does not know. They may be left
// over from an interrupted run or an earlier version of the program, and then
// they hold nothing new. But if the diary was overwritten with an older copy of
// itself, they hold the text that is now missing, and it is put back.
func (v *Vault) rescueLocked() {
	type spare struct {
		e   *Entry
		raw []byte
	}
	var found []spare
	for i := range shards {
		c := shards[i : i+1]
		for _, name := range v.packFiles(c) {
			if name == v.ix.Packs[c] {
				continue
			}
			v.stray[c[0]] = true
			b, err := fs.ReadFile(v.fsys, path.Join(v.head.Gen, c, name))
			if err != nil {
				continue
			}
			days := unpack(b)
			v.trustLocked(days)
			for n, raw := range days {
				plain, err := crypt.Open(v.master.Bytes(), entryLabel(n), raw)
				if err != nil {
					continue // torn, or not ours
				}
				if e, err := decodeEntry(plain); err == nil {
					found = append(found, spare{e, raw})
				}
			}
		}
	}
	// Newest first: it knows its predecessors, so those are not written.
	slices.SortFunc(found, func(a, b spare) int { return int(b.e.Updated - a.e.Updated) })
	var back []string
	for _, s := range found {
		date := s.e.Date
		how, text := v.weighLocked(s.e)
		if how == same {
			continue
		}
		var err error
		if !v.readOnly {
			err = v.takeLocked(s.e, text)
		} else if how != combined { // show it, although it cannot be saved
			v.ix.Days[date], v.cache[date] = s.e.sealedDay(s.raw), s.raw
		}
		if err != nil {
			v.keepPacks = true
			v.problems = append(v.problems, Problem{Date: date, Kind: "rollback", Text: "This day was replaced by an older copy. The newer text is safe in the spare copies, but could not be put back: " + err.Error() + ". Make room on the drive, then lock and unlock the diary."})
		} else if !slices.Contains(back, date) {
			back = append(back, date)
		}
	}
	if len(back) == 0 {
		return
	}
	slices.Sort(back)
	list := strings.Join(back[:min(len(back), 5)], ", ")
	if more := len(back) - 5; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	v.problems = append(v.problems, Problem{Kind: "rescued", Text: "An older copy of this diary had been put over it. Newer text was found in the spare copies and put back, so nothing you wrote is lost. Days: " + list + "."})
}

// nameOf is name with a memory, since hashing thousands of dates adds up.
func (v *Vault) nameOf(date string) string {
	v.knownMu.Lock()
	defer v.knownMu.Unlock()
	n, ok := v.known[date]
	if !ok {
		n = v.name(date)
		v.known[date] = n
	}
	return n
}

// packJob is one pack to write. It contains nothing but ciphertext, so it can
// be written after the keys are gone.
type packJob struct {
	dir  string
	name string // empty if the shard has no days left
	data []byte
}

// packsLocked prepares the packs that are out of date, and enters their names
// in the index.
func (v *Vault) packsLocked() []packJob {
	if v.keepPacks {
		return nil
	}
	dates := map[byte][]string{}
	for _, d := range v.datesLocked() {
		c := path.Base(v.nameOf(d))[0]
		dates[c] = append(dates[c], d)
	}
	var out []packJob
	for i := range shards {
		c, list := shards[i], dates[shards[i]]
		n, ok := v.packed[c]
		if !v.stray[c] && (len(list) == 0 || ok && n == len(list)) {
			continue
		}
		if slices.ContainsFunc(list, func(d string) bool { return v.cache[d] == nil }) {
			continue
		}
		job := packJob{dir: filepath.Join(v.dir, v.head.Gen, string(c))}
		delete(v.ix.Packs, string(c))
		if len(list) > 0 {
			job.name, job.data = newPackName(), []byte(packMagic)
			for _, d := range list {
				job.data = append(job.data, path.Base(v.nameOf(d))...)
				job.data = binary.BigEndian.AppendUint32(job.data, uint32(len(v.cache[d])))
				job.data = append(job.data, v.cache[d]...)
			}
			v.ix.Packs[string(c)] = job.name
		}
		v.dirty = true
		out = append(out, job)
	}
	return out
}

func writePacks(jobs []packJob) {
	var stop atomic.Bool
	parallel(len(jobs), func(i int) {
		if stop.Load() {
			return
		}
		j := jobs[i]
		// Not flushed to the device: a torn pack is noticed and ignored.
		if to := filepath.Join(j.dir, j.name); j.name != "" && (os.WriteFile(to+".tmp", j.data, 0o600) != nil || rename(to+".tmp", to) != nil) {
			os.Remove(to + ".tmp")
			stop.Store(true) // the drive is full or gone
			return
		}
		list, _ := os.ReadDir(j.dir)
		for _, f := range list {
			if f.Name() != j.name && oldPackRe.MatchString(f.Name()) {
				os.Remove(filepath.Join(j.dir, f.Name()))
			}
		}
	})
}

// dropPack removes the spare copies next to a day that is being deleted.
func (v *Vault) dropPack(date string) error {
	c := path.Base(v.nameOf(date))[0]
	for _, name := range v.packFiles(string(c)) {
		if err := shred(filepath.Join(v.dir, v.head.Gen, string(c), name)); err != nil {
			return err
		}
	}
	delete(v.packed, c)
	delete(v.stray, c)
	delete(v.ix.Packs, string(c))
	return nil
}

// repairLocked rewrites the file of a day from its spare copy.
func (v *Vault) repairLocked(date string) bool {
	raw, n := v.cache[date], v.nameOf(date)
	if raw == nil || v.readOnly {
		return false
	}
	plain, err := crypt.Open(v.master.Bytes(), entryLabel(n), raw)
	if err != nil {
		return false
	}
	crypt.Wipe(plain)
	return writeFile(filepath.Join(v.dir, filepath.FromSlash(n))+".pde", raw) == nil
}
