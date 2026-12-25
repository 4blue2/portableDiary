package crypt

import "sync"

// Secret keeps a key outside the Go heap in memory that is locked, so the
// operating system does not write it to the swap file, and wiped when done.
type Secret struct {
	mu   sync.Mutex
	b    []byte
	free func([]byte)
}

// NewSecret moves src into protected memory and wipes src.
func NewSecret(src []byte) *Secret {
	b, free := allocLocked(len(src))
	copy(b, src)
	Wipe(src)
	return &Secret{b: b, free: free}
}

// Bytes returns the live key. It is nil once destroyed.
func (s *Secret) Bytes() []byte {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b
}

// Destroy wipes and releases the key. It is safe to call twice.
func (s *Secret) Destroy() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.b != nil {
		Wipe(s.b)
		s.free(s.b)
		s.b = nil
	}
}
