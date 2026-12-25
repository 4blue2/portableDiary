package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sync"
)

// channel encrypts everything between the window and this program, so that the
// passphrase and the texts never cross even the local network stack in the
// clear, and no other program on the computer can talk to the diary.
//
// The window proves that it knows the one-time secret it was started with.
// Keys come from a fresh P-256 key exchange mixed with that secret.
type channel struct {
	in, out, events cipher.AEAD
	resume          []byte // lets the same window reconnect once after a reload

	mu     sync.Mutex
	newest uint64
	seen   map[uint64]bool
	evtN   uint64
}

const window = 1024 // how far requests may overtake each other

var errChannel = errors.New("bad message")

func proof(secret []byte, side string, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(side))
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// accept answers a window's hello. It returns our public key and proof.
func accept(secret, theirPub, theirProof []byte) (*channel, []byte, []byte, error) {
	if !hmac.Equal(theirProof, proof(secret, "window", theirPub)) {
		return nil, nil, nil, errChannel
	}
	peer, err := ecdh.P256().NewPublicKey(theirPub)
	if err != nil {
		return nil, nil, nil, errChannel
	}
	own, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	shared, err := own.ECDH(peer)
	if err != nil {
		return nil, nil, nil, errChannel
	}
	pub := own.PublicKey().Bytes()
	salt := sha256.Sum256(append(append([]byte{}, theirPub...), pub...))
	k, err := hkdf.Key(sha256.New, append(shared, secret...), salt[:], "portableDiary/channel", 128)
	if err != nil {
		return nil, nil, nil, err
	}
	aead := func(key []byte) cipher.AEAD {
		b, err := aes.NewCipher(key)
		if err != nil {
			panic(err)
		}
		g, err := cipher.NewGCM(b)
		if err != nil {
			panic(err)
		}
		return g
	}
	c := &channel{in: aead(k[:32]), out: aead(k[32:64]), events: aead(k[64:96]), resume: k[96:], seen: map[uint64]bool{}}
	return c, pub, proof(secret, "core", theirPub, pub), nil
}

func nonce(n uint64) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint64(b[4:], n)
	return b
}

// open decrypts a request: an 8-byte counter, then the ciphertext. Each counter
// is accepted once, so recorded requests cannot be replayed.
func (c *channel) open(path string, msg []byte) (uint64, []byte, error) {
	if len(msg) < 8 {
		return 0, nil, errChannel
	}
	n := binary.BigEndian.Uint64(msg)
	plain, err := c.in.Open(nil, nonce(n), msg[8:], []byte(path))
	if err != nil {
		return 0, nil, errChannel
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if n+window <= c.newest || c.seen[n] {
		return 0, nil, errChannel
	}
	c.seen[n] = true
	if n > c.newest {
		c.newest = n
		if len(c.seen) > 2*window {
			for k := range c.seen {
				if k+window <= n {
					delete(c.seen, k)
				}
			}
		}
	}
	return n, plain, nil
}

func (c *channel) reply(n uint64, plain []byte) []byte {
	return c.out.Seal(nil, nonce(n), plain, nil)
}

// event encrypts a message to the window. Its counter is in front, because the
// window may have missed the one before.
func (c *channel) event(plain []byte) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evtN++
	return c.events.Seal(binary.BigEndian.AppendUint64(nil, c.evtN), nonce(c.evtN), plain, nil)
}
