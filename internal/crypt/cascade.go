// Package crypt is the encryption core of portableDiary.
//
// Everything written to disk goes through Seal, a cascade of three unrelated
// ciphers under independent keys:
//
//	padded plaintext
//	  -> AES-256-GCM            (NIST standard, substitution-permutation network)
//	  -> XChaCha20-Poly1305     (add-rotate-xor stream cipher)
//	  -> Twofish-256-CTR        (Feistel network, AES finalist)
//	  -> HMAC-SHA-512           (encrypt-then-MAC over the whole record)
//
// All keys and nonces are derived per record from the vault master key and a
// fresh 256-bit random salt, so no key/nonce pair is ever used twice. The
// derivation itself XORs two unrelated KDFs (HKDF-SHA-512 and HKDF-SHA3-512),
// so it stays sound if either hash family is broken.
package crypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha3"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"hash"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/twofish"
)

const (
	// MasterSize is the size of a master key: two independent 512-bit halves,
	// one for each KDF family.
	MasterSize = 128

	magic    = "PDR1"
	saltSize = 32
	tagSize  = sha512.Size
	gcmTag   = 16
	polyTag  = 16
	lenSize  = 4

	// Overhead is the size of an empty, unpadded record.
	Overhead = len(magic) + saltSize + lenSize + gcmTag + polyTag + tagSize

	// MaxPlain bounds one record, so a hostile file cannot exhaust memory.
	MaxPlain = 64 << 20
)

// ErrOpen is returned for every authentication failure. It deliberately does
// not say which layer rejected the record.
var ErrOpen = errors.New("cannot decrypt: wrong key, or the data was damaged or tampered with")

type recordKeys struct {
	aesKey, chachaKey, twofishKey []byte
	gcmNonce, xNonce, ctrIV       []byte
	macKey                        []byte
	all                           []byte
}

// dual derives n bytes as HKDF-SHA-512(a) XOR HKDF-SHA3-512(b).
func dual(a, b, salt []byte, info string, n int) []byte {
	x, err := hkdf.Key(sha512.New, a, salt, info+"|sha2", n)
	if err != nil {
		panic(err) // only possible if n is out of range, which is a bug
	}
	y, err := hkdf.Key(func() hash.Hash { return sha3.New512() }, b, salt, info+"|sha3", n)
	if err != nil {
		panic(err)
	}
	subtle.XORBytes(x, x, y)
	Wipe(y)
	return x
}

func deriveKeys(master, salt []byte) recordKeys {
	k := dual(master[:MasterSize/2], master[MasterSize/2:], salt, "portableDiary/v1/record", 32+32+32+12+24+16+64)
	r := recordKeys{all: k}
	take := func(n int) []byte { p := k[:n:n]; k = k[n:]; return p }
	r.aesKey, r.chachaKey, r.twofishKey = take(32), take(32), take(32)
	r.gcmNonce, r.xNonce, r.ctrIV = take(12), take(24), take(16)
	r.macKey = take(64)
	return r
}

func layers(k recordKeys) (gcm, xc cipher.AEAD, ctr cipher.Stream) {
	ab, err := aes.NewCipher(k.aesKey)
	if err != nil {
		panic(err)
	}
	if gcm, err = cipher.NewGCM(ab); err != nil {
		panic(err)
	}
	if xc, err = chacha20poly1305.NewX(k.chachaKey); err != nil {
		panic(err)
	}
	tf, err := twofish.NewCipher(k.twofishKey)
	if err != nil {
		panic(err)
	}
	return gcm, xc, cipher.NewCTR(tf, k.ctrIV)
}

func mac(key []byte, label string, head, body []byte) []byte {
	h := hmac.New(sha512.New, key)
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(label)))
	h.Write(n[:])
	h.Write([]byte(label))
	h.Write(head)
	h.Write(body)
	return h.Sum(nil)
}

// Seal encrypts plain under master. The label says what the record is (for
// example which day it belongs to) and must match when opening, so records
// cannot be swapped for one another. The result is padded so its total size is
// a multiple of bucket bytes, which hides the exact length of the text.
func Seal(master []byte, label string, plain []byte, bucket int) ([]byte, error) {
	if len(master) != MasterSize {
		return nil, errors.New("crypt: bad master key size")
	}
	if len(plain) > MaxPlain {
		return nil, errors.New("this text is too large to store")
	}
	if bucket < 1 {
		bucket = 1
	}
	total := (Overhead + len(plain) + bucket - 1) / bucket * bucket
	out := make([]byte, total)
	copy(out, magic)
	head := out[:len(magic)+saltSize]
	if _, err := rand.Read(head[len(magic):]); err != nil {
		return nil, err
	}
	k := deriveKeys(master, head[len(magic):])
	defer Wipe(k.all)
	gcm, xc, ctr := layers(k)

	body := out[len(head) : total-tagSize]
	inner := body[: len(body)-gcmTag-polyTag : len(body)]
	binary.BigEndian.PutUint32(inner, uint32(len(plain)))
	copy(inner[lenSize:], plain)

	ad := []byte(label)
	step1 := gcm.Seal(inner[:0], k.gcmNonce, inner, ad)
	step2 := xc.Seal(step1[:0], k.xNonce, step1, ad)
	ctr.XORKeyStream(step2, step2)
	copy(out[total-tagSize:], mac(k.macKey, label, head, step2))
	return out, nil
}

// Open reverses Seal. The outer MAC is checked, in constant time, before any
// decryption happens; the two AEAD layers are then checked as well.
func Open(master []byte, label string, blob []byte) ([]byte, error) {
	if len(master) != MasterSize {
		return nil, errors.New("crypt: bad master key size")
	}
	if len(blob) < Overhead || string(blob[:len(magic)]) != magic {
		return nil, ErrOpen
	}
	head := blob[:len(magic)+saltSize]
	k := deriveKeys(master, head[len(magic):])
	defer Wipe(k.all)

	body := blob[len(head) : len(blob)-tagSize]
	if subtle.ConstantTimeCompare(blob[len(blob)-tagSize:], mac(k.macKey, label, head, body)) != 1 {
		return nil, ErrOpen
	}
	gcm, xc, ctr := layers(k)
	buf := make([]byte, len(body))
	ctr.XORKeyStream(buf, body)
	ad := []byte(label)
	step1, err := xc.Open(buf[:0], k.xNonce, buf, ad)
	if err != nil {
		Wipe(buf)
		return nil, ErrOpen
	}
	inner, err := gcm.Open(step1[:0], k.gcmNonce, step1, ad)
	if err != nil {
		Wipe(buf)
		return nil, ErrOpen
	}
	n := binary.BigEndian.Uint32(inner)
	if uint64(n) > uint64(len(inner)-lenSize) {
		Wipe(buf)
		return nil, ErrOpen
	}
	return inner[lenSize : lenSize+int(n)], nil
}

// Name turns a private identifier, such as a date, into an opaque and stable
// file name of 32 lowercase characters.
func Name(master []byte, id string) string {
	k := dual(master[:MasterSize/2], master[MasterSize/2:], nil, "portableDiary/v1/names", 64)
	defer Wipe(k)
	h := hmac.New(sha512.New, k)
	h.Write([]byte(id))
	return base32Lower.EncodeToString(h.Sum(nil)[:20])
}

// Wipe overwrites a buffer that held secret data.
func Wipe(b []byte) { clear(b) }

// Random returns n cryptographically random bytes.
func Random(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}
