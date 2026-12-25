package crypt

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/scrypt"
	"golang.org/x/text/unicode/norm"
)

var base32Lower = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// KDF holds the cost settings that turn a passphrase into a key. Two unrelated
// memory-hard functions run in sequence, so a shortcut against one of them does
// not make guessing cheap.
type KDF struct {
	ArgonTime   uint32 `json:"argon2id_time"`
	ArgonMemKiB uint32 `json:"argon2id_memory_kib"`
	ArgonLanes  uint8  `json:"argon2id_lanes"`
	ScryptLogN  uint8  `json:"scrypt_log_n"`
	ScryptR     uint8  `json:"scrypt_r"`
	ScryptP     uint8  `json:"scrypt_p"`
	ArgonSalt   []byte `json:"argon2id_salt"`
	ScryptSalt  []byte `json:"scrypt_salt"`
}

// Strength presets.
const (
	Standard = "standard"
	Paranoid = "paranoid"
)

// NewKDF returns fresh settings with random salts.
func NewKDF(strength string) KDF {
	k := KDF{ArgonTime: 4, ArgonMemKiB: 256 << 10, ArgonLanes: 4, ScryptLogN: 17, ScryptR: 8, ScryptP: 1}
	if strength == Paranoid {
		k.ArgonTime, k.ArgonMemKiB, k.ScryptLogN = 6, 1<<20, 19
	}
	k.ArgonSalt, k.ScryptSalt = Random(32), Random(32)
	return k
}

// Validate rejects settings that are dangerously weak (a tampered header
// trying to downgrade us) or absurdly large (one trying to exhaust memory).
func (k KDF) Validate() error {
	switch {
	case k.ArgonTime < 1 || k.ArgonTime > 64,
		k.ArgonMemKiB < 8<<10 || k.ArgonMemKiB > 4<<20,
		k.ArgonLanes < 1 || k.ArgonLanes > 16,
		k.ScryptLogN < 12 || k.ScryptLogN > 21,
		k.ScryptR != 8, k.ScryptP < 1 || k.ScryptP > 4,
		len(k.ArgonSalt) != 32, len(k.ScryptSalt) != 32:
		return errors.New("the vault header has invalid key settings")
	}
	return nil
}

// Label is a canonical description of the settings. It is authenticated
// together with the wrapped key, so the settings cannot be altered unnoticed.
func (k KDF) Label() string {
	return fmt.Sprintf("argon2id(t=%d,m=%d,p=%d,s=%x)+scrypt(n=%d,r=%d,p=%d,s=%x)",
		k.ArgonTime, k.ArgonMemKiB, k.ArgonLanes, k.ArgonSalt, k.ScryptLogN, k.ScryptR, k.ScryptP, k.ScryptSalt)
}

// Derive computes the key-encryption key from a passphrase and an optional key
// file digest. This is slow on purpose.
func (k KDF) Derive(pass, keyfile []byte) ([]byte, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	// The same passphrase can arrive in different Unicode forms depending on
	// the operating system's keyboard, so normalise it first.
	p := norm.NFKC.Bytes(pass)
	secret := make([]byte, 0, 8+len(p)+len(keyfile)+64)
	secret = binary.BigEndian.AppendUint64(secret, uint64(len(p)))
	secret = append(secret, p...)
	secret = append(secret, keyfile...)
	defer Wipe(secret[:cap(secret)])

	a := argon2.IDKey(secret, k.ArgonSalt, k.ArgonTime, k.ArgonMemKiB, k.ArgonLanes, 64)
	both := append(append(make([]byte, 0, 64+len(secret)), a...), secret...)
	s, err := scrypt.Key(both, k.ScryptSalt, 1<<k.ScryptLogN, int(k.ScryptR), int(k.ScryptP), 64)
	Wipe(both)
	if err != nil {
		return nil, err
	}
	ikm := append(append(make([]byte, 0, 128), a...), s...)
	out := dual(ikm, ikm, nil, "portableDiary/v1/kek", MasterSize)
	Wipe(a)
	Wipe(s)
	Wipe(ikm)
	debug.FreeOSMemory() // hand the KDF's scratch memory straight back
	return out, nil
}

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var codeEnc = base32.NewEncoding(crockford).WithPadding(base32.NoPadding)

// NewRecoveryCode returns a printable 160-bit random code with a checksum, as
// nine groups of four characters.
func NewRecoveryCode() string {
	raw := Random(20)
	s := codeEnc.EncodeToString(raw) + codeCheck(raw)
	var groups []string
	for i := 0; i < len(s); i += 4 {
		groups = append(groups, s[i:i+4])
	}
	return strings.Join(groups, "-")
}

func codeCheck(raw []byte) string {
	h := sha256.Sum256(append([]byte("portableDiary/recovery"), raw...))
	return codeEnc.EncodeToString(h[:5])[:4]
}

// ParseRecoveryCode accepts a hand-typed code: any case, any separators, and
// the usual look-alikes. The checksum catches typing mistakes straight away.
func ParseRecoveryCode(in string) ([]byte, error) {
	in = strings.ToUpper(in)
	in = strings.NewReplacer("O", "0", "I", "1", "L", "1", "U", "V").Replace(in)
	clean := strings.Map(func(r rune) rune {
		if strings.ContainsRune(crockford, r) {
			return r
		}
		return -1
	}, in)
	if len(clean) != 36 {
		return nil, fmt.Errorf("a recovery code has 36 characters, this one has %d", len(clean))
	}
	raw, err := codeEnc.DecodeString(clean[:32])
	if err != nil || codeCheck(raw) != clean[32:] {
		return nil, errors.New("this recovery code has a typing mistake in it")
	}
	return raw, nil
}
