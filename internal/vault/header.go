package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"

	"portablediary/internal/crypt"
)

const (
	headerFile = "vault.json"
	headerCopy = "key.json" // inside each generation, which makes it self-contained
	formatName = "portableDiary"
	version    = 1

	// KindPass and KindRecovery are the two ways to open a diary.
	KindPass     = "passphrase"
	KindRecovery = "recovery"
)

var (
	ErrWrongKey  = errors.New("that does not open this diary")
	ErrNoVault   = errors.New("there is no diary here yet")
	ErrInUse     = errors.New("this diary is already open in another window")
	ErrReadOnly  = errors.New("the drive is write-protected, so nothing can be saved")
	ErrNewFormat = errors.New("this diary was made by a newer version of portableDiary. Update the program first")
)

// header is the only unencrypted file. It holds what is needed to turn a
// passphrase into the master key, and nothing about the content.
type header struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	ID      []byte `json:"id"`
	Gen     string `json:"generation"`
	Slots   []slot `json:"slots"`
}

// slot is one copy of the master key, wrapped under one credential.
type slot struct {
	Kind    string    `json:"kind"`
	KeyFile bool      `json:"needs_key_file"`
	KDF     crypt.KDF `json:"kdf"`
	Wrapped []byte    `json:"wrapped_key"`
}

// Credential is what the user provides to open the diary.
type Credential struct {
	Kind    string
	Secret  []byte // passphrase, or a recovery code as typed
	KeyFile []byte // SHA-512 digest of the key file, or empty
}

func (c Credential) material() ([]byte, error) {
	if c.Kind == KindRecovery {
		return crypt.ParseRecoveryCode(string(c.Secret))
	}
	return bytes.Clone(c.Secret), nil
}

func (h *header) label(s *slot) string {
	return fmt.Sprintf("slot|%x|%s|%s|%t|%s", h.ID, h.Gen, s.Kind, s.KeyFile, s.KDF.Label())
}

func (h *header) wrap(c Credential, strength string, master []byte) error {
	secret, err := c.material()
	if err != nil {
		return err
	}
	defer crypt.Wipe(secret)
	s := slot{Kind: c.Kind, KeyFile: len(c.KeyFile) > 0, KDF: crypt.NewKDF(strength)}
	if testKDF != nil {
		testKDF(&s.KDF)
	}
	kek, err := s.KDF.Derive(secret, c.KeyFile)
	if err != nil {
		return err
	}
	defer crypt.Wipe(kek)
	if s.Wrapped, err = crypt.Seal(kek, h.label(&s), master, 1); err != nil {
		return err
	}
	h.drop(c.Kind)
	h.Slots = append(h.Slots, s)
	return nil
}

// testKDF lets the tests use cheap settings.
var testKDF func(*crypt.KDF)

func (h *header) unwrap(c Credential) ([]byte, error) {
	secret, err := c.material()
	if err != nil {
		return nil, err
	}
	defer crypt.Wipe(secret)
	s := h.slot(c.Kind)
	if s == nil {
		return nil, fmt.Errorf("this diary has no %s", c.Kind)
	}
	kek, err := s.KDF.Derive(secret, c.KeyFile)
	if err != nil {
		return nil, err
	}
	defer crypt.Wipe(kek)
	master, err := crypt.Open(kek, h.label(s), s.Wrapped)
	if err != nil || len(master) != crypt.MasterSize {
		return nil, ErrWrongKey
	}
	return master, nil
}

func (h *header) slot(kind string) *slot {
	for i := range h.Slots {
		if h.Slots[i].Kind == kind {
			return &h.Slots[i]
		}
	}
	return nil
}

func (h *header) drop(kind string) {
	var keep []slot
	for _, s := range h.Slots {
		if s.Kind != kind {
			keep = append(keep, s)
		}
	}
	h.Slots = keep
}

var genRe = regexp.MustCompile(`^e-[a-z2-7]{10}$`)

func readHeader(fsys fs.FS, name string) (*header, error) {
	b, err := readCapped(fsys, name)
	if err != nil {
		return nil, err
	}
	var h header
	if err := json.Unmarshal(b, &h); err != nil || h.Format != formatName {
		return nil, errors.New(name + " is damaged")
	}
	if h.Version > version {
		return nil, ErrNewFormat
	}
	if len(h.ID) != 16 || !genRe.MatchString(h.Gen) || len(h.Slots) == 0 {
		return nil, errors.New(name + " is damaged")
	}
	return &h, nil
}

// readHeaders returns every distinct readable key file, the main one first.
// Usually there is one. There can be more after an interrupted passphrase
// change, or if an old backup was unpacked over a newer diary.
func readHeaders(fsys fs.FS) ([]*header, error) {
	list, err := fs.ReadDir(fsys, ".")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	gens := map[string]bool{}
	for _, d := range list {
		if d.IsDir() && genRe.MatchString(d.Name()) {
			gens[d.Name()] = true
		}
	}
	var out []*header
	var firstErr error
	add := func(name, gen string) {
		h, err := readHeader(fsys, name)
		switch {
		case err != nil:
			if firstErr == nil && !errors.Is(err, fs.ErrNotExist) {
				firstErr = err
			}
			return
		case gen != "" && h.Gen != gen:
			return
		case !gens[h.Gen]:
			firstErr = errors.New("the key file is there, but the entries that belong to it are missing")
			return
		}
		for _, o := range out {
			if sameHeader(o, h) {
				return
			}
		}
		out = append(out, h)
	}
	add(headerFile, "")
	for _, d := range list {
		if gens[d.Name()] {
			add(path.Join(d.Name(), headerCopy), d.Name())
		}
	}
	switch {
	case len(out) > 0:
		return out, nil
	case errors.Is(firstErr, ErrNewFormat):
		return nil, firstErr
	case firstErr == nil && len(gens) == 0:
		return nil, ErrNoVault
	case firstErr == nil:
		firstErr = errors.New("the key files are missing")
	}
	return nil, fmt.Errorf("this diary cannot be opened: %w. Restore vault.json from a backup", firstErr)
}

func sameHeader(a, b *header) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// writeHeader stores both copies, one after the other, so there is always at
// least one intact copy on the drive. Writing the first one is the moment a new
// generation takes over; until then it has no key file and counts as unfinished.
func writeHeader(dir string, h *header) error {
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, headerFile), b); err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, h.Gen, headerCopy), b)
}
