//go:build unix

package crypt

import "golang.org/x/sys/unix"

func allocLocked(n int) ([]byte, func([]byte)) {
	b, err := unix.Mmap(-1, 0, n, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
	if err != nil {
		return make([]byte, n), func([]byte) {}
	}
	_ = unix.Mlock(b) // best effort
	noDump(b)
	return b, func(b []byte) {
		_ = unix.Munlock(b)
		_ = unix.Munmap(b)
	}
}

// Harden stops the system from writing this process's memory to core dumps.
func Harden() {
	_ = unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{})
	noTrace()
}
