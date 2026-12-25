//go:build unix

package main

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"

	"portablediary/internal/launch"
)

func attachConsole() {}

// tryAgain is the exit code that tells start-linux.sh to start over.
const tryAgain = 75

// restart runs the new version in place of this one.
func restart(program string) error {
	os.Setenv(updated, "1")
	if exe, err := launch.Executable(); err == nil && exe != program {
		os.Exit(tryAgain) // this is the copy that start-linux.sh made
	}
	return syscall.Exec(program, append([]string{program}, os.Args[1:]...), os.Environ())
}

func alert(msg string) {
	if runtime.GOOS == "darwin" {
		// Passed as an argument, so the message is never run as a script.
		_ = exec.Command("osascript", "-e", "on run a", "-e", "display alert \"portableDiary\" message (item 1 of a)", "-e", "end run", msg).Run()
		return
	}
	for _, c := range [][]string{{"zenity", "--warning", "--no-markup", "--title=portableDiary", "--text=" + msg}, {"kdialog", "--title", "portableDiary", "--sorry", msg}, {"xmessage", msg}} {
		if exec.Command(c[0], c[1:]...).Run() == nil {
			return
		}
	}
}
