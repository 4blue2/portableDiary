package main

import (
	"os"
	"os/exec"

	"golang.org/x/sys/windows"
)

// attachConsole makes output visible when started from a terminal. As a window
// program we do not get a console by ourselves.
func attachConsole() {
	if len(os.Args) < 2 {
		return
	}
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		return // redirected to a file or pipe
	}
	attach := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	if ok, _, _ := attach.Call(^uintptr(0)); ok == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = f, f
	}
}

// restart runs the new version. This process ends right after.
func restart(program string) error {
	os.Setenv(updated, "1")
	return exec.Command(program, os.Args[1:]...).Start()
}

func alert(msg string) {
	t, _ := windows.UTF16PtrFromString(msg)
	c, _ := windows.UTF16PtrFromString("portableDiary")
	windows.MessageBox(0, t, c, windows.MB_OK|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
}
