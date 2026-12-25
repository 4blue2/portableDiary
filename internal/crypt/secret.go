package crypt

import "sync"

// Secret keeps a key outside the Go heap in memory that is locked, so the
// operating system does not write it to the swap file, and wiped when done.
type Secret struct {
	mu   sync.RWMutex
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

// Bytes returns the live key. It is nil once destroyed. The caller must make sure
// that nobody destroys the key while it is in use: its memory is given back to the
// system, and touching it then ends the program. Otherwise, call Use.
func (s *Secret) Bytes() []byte {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.b
}

// Use runs f with the key, which stays in place until f returns, even if it is
// destroyed meanwhile. It reports false, without running f, if the key is gone.
func (s *Secret) Use(f func(key []byte)) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.b == nil {
		return false
	}
	f(s.b)
	return true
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
