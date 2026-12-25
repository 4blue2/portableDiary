package crypt

import (
	"bytes"
	"crypto/rand"
	"strings"
	"testing"
	"time"
)

func fastKDF() KDF {
	k := NewKDF(Standard)
	k.ArgonTime, k.ArgonMemKiB, k.ScryptLogN = 1, 8<<10, 12
	return k
}

func TestSealRoundTrip(t *testing.T) {
	t.Parallel()
	m := Random(MasterSize)
	for _, n := range []int{0, 1, 15, 16, 17, 4095, 4096, 4097, 100_000} {
		p := Random(n)
		for _, bucket := range []int{0, 1, 32, 4096} {
			c, err := Seal(m, "day", p, bucket)
			if err != nil {
				t.Fatal(err)
			}
			if bucket > 1 && len(c)%bucket != 0 {
				t.Fatalf("size %d is not a multiple of %d", len(c), bucket)
			}
			got, err := Open(m, "day", c)
			if err != nil || !bytes.Equal(got, p) {
				t.Fatalf("n=%d bucket=%d: %v", n, bucket, err)
			}
		}
	}
}

func TestEveryBitIsAuthenticated(t *testing.T) {
	t.Parallel()
	m := Random(MasterSize)
	c, _ := Seal(m, "day", []byte("dear diary"), 32)
	for i := range c {
		for bit := 0; bit < 8; bit++ {
			bad := bytes.Clone(c)
			bad[i] ^= 1 << bit
			if _, err := Open(m, "day", bad); err == nil {
				t.Fatalf("flip of byte %d bit %d went unnoticed", i, bit)
			}
		}
	}
	for n := 0; n < len(c); n++ {
		if _, err := Open(m, "day", c[:n]); err == nil {
			t.Fatalf("truncation to %d went unnoticed", n)
		}
	}
	if _, err := Open(m, "day", append(bytes.Clone(c), 0)); err == nil {
		t.Fatal("extension went unnoticed")
	}
}

func TestWrongKeyOrLabel(t *testing.T) {
	t.Parallel()
	m := Random(MasterSize)
	c, _ := Seal(m, "2026-12-24", []byte("x"), 1)
	if _, err := Open(m, "2026-12-25", c); err == nil {
		t.Fatal("a record opened under another day's label")
	}
	for _, i := range []int{0, 63, 64, 127} { // both KDF halves must matter
		bad := bytes.Clone(m)
		bad[i] ^= 1
		if _, err := Open(bad, "2026-12-24", c); err == nil {
			t.Fatalf("opened with master byte %d changed", i)
		}
	}
}

func TestSealIsRandomised(t *testing.T) {
	t.Parallel()
	m := Random(MasterSize)
	a, _ := Seal(m, "l", []byte("same"), 32)
	b, _ := Seal(m, "l", []byte("same"), 32)
	if bytes.Equal(a[4:36], b[4:36]) || bytes.Equal(a[36:], b[36:]) {
		t.Fatal("two seals of the same text look alike")
	}
}

// Each layer must be keyed independently and actually applied.
func TestLayersAreIndependent(t *testing.T) {
	t.Parallel()
	k := deriveKeys(Random(MasterSize), Random(32))
	parts := [][]byte{k.aesKey, k.chachaKey, k.twofishKey, k.macKey[:32], k.macKey[32:]}
	for i := range parts {
		for j := i + 1; j < len(parts); j++ {
			if bytes.Equal(parts[i], parts[j]) {
				t.Fatal("two layers share a key")
			}
		}
	}
	if len(k.gcmNonce) != 12 || len(k.xNonce) != 24 || len(k.ctrIV) != 16 {
		t.Fatal("nonce sizes")
	}
}

func TestKDF(t *testing.T) {
	t.Parallel()
	k := fastKDF()
	base, err := k.Derive([]byte("correct horse"), nil)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := k.Derive([]byte("correct horse"), nil)
	if !bytes.Equal(base, again) {
		t.Fatal("not deterministic")
	}
	differ := map[string][]byte{}
	differ["pass"], _ = k.Derive([]byte("correct horsf"), nil)
	differ["keyfile"], _ = k.Derive([]byte("correct horse"), bytes.Repeat([]byte{1}, 64))
	k2 := k
	k2.ScryptSalt = Random(32)
	differ["scrypt salt"], _ = k2.Derive([]byte("correct horse"), nil)
	k3 := k
	k3.ArgonSalt = Random(32)
	differ["argon salt"], _ = k3.Derive([]byte("correct horse"), nil)
	for what, v := range differ {
		if bytes.Equal(v, base) {
			t.Fatalf("%s does not affect the key", what)
		}
	}
	// "é" typed on macOS (decomposed) and on Windows (composed) must match.
	x, _ := k.Derive([]byte("cafe\u0301"), nil)
	y, _ := k.Derive([]byte("caf\u00e9"), nil)
	if !bytes.Equal(x, y) {
		t.Fatal("passphrase is not normalised")
	}
}

func TestKDFBounds(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]func(*KDF){
		"weak argon":  func(k *KDF) { k.ArgonMemKiB = 64 },
		"huge argon":  func(k *KDF) { k.ArgonMemKiB = 1 << 31 },
		"zero time":   func(k *KDF) { k.ArgonTime = 0 },
		"weak scrypt": func(k *KDF) { k.ScryptLogN = 1 },
		"huge scrypt": func(k *KDF) { k.ScryptLogN = 40 },
		"short salt":  func(k *KDF) { k.ArgonSalt = nil },
	} {
		k := fastKDF()
		f(&k)
		if _, err := k.Derive([]byte("x"), nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestRecoveryCode(t *testing.T) {
	t.Parallel()
	c := NewRecoveryCode()
	if len(c) != 44 {
		t.Fatalf("unexpected shape %q", c)
	}
	a, err := ParseRecoveryCode(c)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseRecoveryCode(" " + strings.ToLower(strings.ReplaceAll(c, "-", " ")))
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("a sloppily typed code should work")
	}
	flip := []byte(c)
	if flip[0] == 'A' {
		flip[0] = 'B'
	} else {
		flip[0] = 'A'
	}
	if _, err := ParseRecoveryCode(string(flip)); err == nil {
		t.Fatal("checksum missed a typo")
	}
}

func TestSecret(t *testing.T) {
	t.Parallel()
	src := []byte("0123456789")
	s := NewSecret(src)
	if string(s.Bytes()) != "0123456789" || src[0] != 0 {
		t.Fatal("secret not moved")
	}
	s.Destroy()
	s.Destroy()
	if s.Bytes() != nil {
		t.Fatal("secret still there")
	}
}

// Destroying a key gives its memory back, and reading it then ends the program.
func TestAKeyInUseStaysUntilItIsReturned(t *testing.T) {
	s, destroyed := NewSecret([]byte("0123456789")), make(chan struct{})
	ran := s.Use(func(key []byte) {
		go func() { s.Destroy(); close(destroyed) }()
		select {
		case <-destroyed:
			t.Error("destroyed while in use")
		case <-time.After(100 * time.Millisecond):
			if string(key) != "0123456789" {
				t.Errorf("the key is %q", key)
			}
		}
	})
	<-destroyed
	if !ran || s.Use(func([]byte) {}) || (*Secret)(nil).Use(func([]byte) {}) {
		t.Error("only a key that is there can be used")
	}
}

func TestNameIsOpaqueAndStable(t *testing.T) {
	t.Parallel()
	m := Random(MasterSize)
	a, b := Name(m, "2026-12-24"), Name(m, "2026-12-25")
	if a == b || len(a) != 32 || a != Name(m, "2026-12-24") || a == Name(Random(MasterSize), "2026-12-24") {
		t.Fatal(a, b)
	}
}

func FuzzOpen(f *testing.F) {
	m := bytes.Repeat([]byte{7}, MasterSize)
	c, _ := Seal(m, "l", []byte("seed"), 32)
	f.Add(c)
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = Open(m, "l", b) })
}

func BenchmarkSeal4K(b *testing.B) {
	m, p := Random(MasterSize), make([]byte, 3900)
	rand.Read(p)
	b.SetBytes(4096)
	for b.Loop() {
		Seal(m, "l", p, 4096)
	}
}

func BenchmarkOpen4K(b *testing.B) {
	m := Random(MasterSize)
	c, _ := Seal(m, "l", make([]byte, 3900), 4096)
	b.SetBytes(4096)
	for b.Loop() {
		Open(m, "l", c)
	}
}

func BenchmarkKDFStandard(b *testing.B) {
	k := NewKDF(Standard)
	for b.Loop() {
		k.Derive([]byte("x"), nil)
	}
}
