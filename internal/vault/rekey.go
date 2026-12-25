package vault

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"portablediary/internal/crypt"
)

// CheckCredential tells whether c opens this diary.
func (v *Vault) CheckCredential(c Credential) error {
	v.mu.RLock()
	h := v.head
	v.mu.RUnlock()
	m, err := h.unwrap(c)
	crypt.Wipe(m)
	return err
}

// ChangePassphrase replaces the passphrase and re-encrypts everything under a
// new master key. Someone who knows the old passphrase and has an old copy of
// the key file therefore cannot read anything written from now on.
//
// The new generation is built next to the old one and becomes active in a
// single step, when the key file is replaced. An interruption at any point
// leaves a working diary.
func (v *Vault) ChangePassphrase(c Credential, strength string, recovery bool) (string, error) {
	if err := CheckPassphrase(c.Secret); err != nil {
		return "", err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return "", errClosed
	}
	if v.readOnly {
		return "", ErrReadOnly
	}
	master := crypt.Random(crypt.MasterSize)
	defer crypt.Wipe(master)
	h := &header{Format: formatName, Version: version, ID: v.head.ID, Gen: newGen()}
	c.Kind = KindPass
	code, err := h.fill(c, strength, recovery, master)
	if err != nil {
		return "", err
	}
	next := store{fsys: v.fsys, head: h, master: crypt.NewSecret(append([]byte(nil), master...))}
	newDir, oldDir := filepath.Join(v.dir, h.Gen), filepath.Join(v.dir, v.head.Gen)
	undo := func(err error) (string, error) {
		next.master.Destroy()
		os.RemoveAll(newDir)
		return "", err
	}
	if err := next.makeDirs(v.dir); err != nil {
		return undo(friendly(err))
	}
	dates := v.datesLocked()
	cache := make(map[string][]byte, len(dates))
	days := make(map[string]*Day, len(dates))
	var mu sync.Mutex
	var failed atomic.Pointer[error]
	parallel(len(dates), func(i int) {
		if failed.Load() != nil {
			return
		}
		fail := func(err error) { failed.CompareAndSwap(nil, &err) }
		d := dates[i]
		e, _, _, err := v.getLocked(d)
		if err != nil || e == nil {
			fail(fmt.Errorf("the entry for %s cannot be read. Restore or delete that day first, then try again", d))
			return
		}
		raw, err := next.sealEntry(e)
		if err != nil {
			fail(err)
			return
		}
		to := filepath.Join(v.dir, filepath.FromSlash(next.name(d)))
		if err := writeSynced(to+".pde", raw); err != nil {
			fail(friendly(err))
			return
		}
		mu.Lock()
		cache[d], days[d] = raw, e.sealedDay(raw)
		mu.Unlock()
		if old, _, err := v.entry(v.name(d), ".old"); err == nil {
			if raw, err := next.sealEntry(old); err == nil {
				if err := writeSynced(to+".old", raw); err != nil {
					fail(friendly(err))
				}
			}
		}
	})
	if err := failed.Load(); err != nil {
		return undo(*err)
	}
	ix := *v.ix
	ix.Days, ix.Packs = days, map[string]string{}
	ix.Replaced = append(slices.Clone(v.ix.Replaced), v.head.Gen)
	if err := next.writeIndex(v.dir, &ix); err != nil {
		return undo(friendly(err))
	}
	if err := writeHeader(v.dir, h); err != nil {
		// The main copy may or may not have been replaced. Put the old one back.
		if back := writeHeader(v.dir, v.head); back != nil {
			next.master.Destroy()
			return "", fmt.Errorf("the change was interrupted; lock the diary and open it again: %w", err)
		}
		return undo(friendly(err))
	}
	v.master.Destroy()
	v.store, v.cache, v.ix, v.dirty = next, cache, &ix, false
	v.known, v.packed, v.stray, v.keepPacks = map[string]string{}, map[byte]int{}, map[byte]bool{}, false
	os.RemoveAll(oldDir)
	return code, nil
}

// NewRecoveryCode replaces the recovery code. The old one stops working.
func (v *Vault) NewRecoveryCode() (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return "", errClosed
	}
	if v.readOnly {
		return "", ErrReadOnly
	}
	h := *v.head
	h.Slots = append([]slot(nil), v.head.Slots...)
	code := crypt.NewRecoveryCode()
	if err := h.wrap(Credential{Kind: KindRecovery, Secret: []byte(code)}, crypt.Standard, v.master.Bytes()); err != nil {
		return "", err
	}
	if err := writeHeader(v.dir, &h); err != nil {
		return "", friendly(err)
	}
	v.head = &h
	return code, nil
}
