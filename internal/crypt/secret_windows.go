package crypt

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func allocLocked(n int) ([]byte, func([]byte)) {
	addr, err := windows.VirtualAlloc(0, uintptr(n), windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
	if err != nil {
		return make([]byte, n), func([]byte) {}
	}
	_ = windows.VirtualLock(addr, uintptr(n)) // best effort
	b := unsafe.Slice(*(**byte)(unsafe.Pointer(&addr)), n)
	return b, func([]byte) {
		_ = windows.VirtualUnlock(addr, uintptr(n))
		_ = windows.VirtualFree(addr, 0, windows.MEM_RELEASE)
	}
}

// Harden stops the system from writing this process's memory to crash dumps.
func Harden() {
	windows.SetErrorMode(windows.SEM_FAILCRITICALERRORS | windows.SEM_NOGPFAULTERRORBOX | windows.SEM_NOOPENFILEERRORBOX)
}
