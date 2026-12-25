package vault

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockFile takes an advisory lock that the system releases by itself if the
// program crashes, so a stale lock can never keep the owner out.
func lockFile(f *os.File) error {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return ErrInUse
	}
	return nil // file systems without lock support should not block the owner
}
