//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The test program is portableDiary itself when this is set.
const asProgram = "PORTABLEDIARY_TEST_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(asProgram) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// startWithoutWindow starts the program with a browser that never shows anything,
// and returns it with its temporary folder once that holds a browser profile.
func startWithoutWindow(t *testing.T, before ...string) (*exec.Cmd, func() []string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, temp := t.TempDir(), t.TempDir()
	browser := filepath.Join(dir, "browser")
	if err := os.WriteFile(browser, []byte("#!/bin/sh\nexec sleep 20\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := append(before, exe, "--data", filepath.Join(dir, "diary"), "--browser", browser)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), asProgram+"=1", "TMPDIR="+temp)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	profiles := func() []string { l, _ := filepath.Glob(filepath.Join(temp, "portableDiary-*")); return l }
	for range 100 {
		if len(profiles()) > 0 {
			time.Sleep(200 * time.Millisecond)
			return cmd, profiles
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the browser was not started")
	return nil, nil
}

func ends(cmd *exec.Cmd, within time.Duration) (error, bool) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err, true
	case <-time.After(within):
		return nil, false
	}
}

func TestClosingTheTerminalLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	cmd, profiles := startWithoutWindow(t)
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if err, ended := ends(cmd, 15*time.Second); !ended || err != nil {
		t.Errorf("it did not end properly: ended %v, %v", ended, err)
	}
	if l := profiles(); len(l) > 0 {
		t.Errorf("left behind: %q", l)
	}
}

func TestNohupKeepsItRunning(t *testing.T) {
	t.Parallel()
	nohup, err := exec.LookPath("nohup")
	if err != nil {
		t.Skip(err)
	}
	cmd, _ := startWithoutWindow(t, nohup)
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if err, ended := ends(cmd, 2*time.Second); ended {
		t.Errorf("it ended with the terminal: %v", err)
	}
}
