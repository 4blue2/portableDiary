package crypt

import "golang.org/x/sys/unix"

func noDump(b []byte) { _ = unix.Madvise(b, unix.MADV_DONTDUMP) }

// noTrace also keeps other programs of the same user from attaching to us and
// reading the keys.
func noTrace() { _ = unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) }
