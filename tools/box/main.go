// Command box tests this working copy in a Podman container of its own, so that
// several people or agents can work at the same time:
//
//	go run ./tools/box                 everything
//	go run ./tools/box code            formatting, vet, Go and editor tests
//	go run ./tools/box e2e             the browser tests; ONLY=spelling for one of them
//	go run ./tools/box go test ./...   any other command
//
// The box gets a copy of the files that git knows or would add, and nothing else:
// no folder of this computer, no network. So the diary, dist and the signing key
// cannot get in, and what a command changes is gone when it ends.
package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	memory  = "3g"
	seconds = "1800" // a box that was forgotten ends by itself
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("box: ")
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		log.Fatal("start this inside the project")
	}
	check(os.Chdir(strings.TrimSpace(string(top))))
	if err := exec.Command("podman", "info").Run(); err != nil {
		log.Fatal("Podman does not answer. If it is installed, try: podman machine start")
	}

	cmd := os.Args[1:]
	if len(cmd) == 0 {
		cmd = []string{"all"}
	}
	if len(cmd) == 1 && (cmd[0] == "all" || cmd[0] == "code" || cmd[0] == "e2e") {
		cmd = []string{"sh", "tools/box/check.sh", cmd[0]}
	}

	files, err := source()
	check(err)
	dir, _ := os.Getwd()
	name := fmt.Sprintf("portablediary-%s-%d", regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(filepath.Base(dir), "-"), os.Getpid())
	args := []string{"run", "--rm", "-i", "--init", "--name", name, "--timeout", seconds,
		"--network", "none", "--cap-drop", "all", "--security-opt", "no-new-privileges",
		"--memory", memory, "--shm-size", "1g", "--pids-limit", "4096",
		"--volume", "portablediary-cache:/cache"} // compiled packages only
	for _, v := range []string{"ONLY", "SOAK"} {
		if os.Getenv(v) != "" {
			args = append(args, "--env", v+"="+os.Getenv(v))
		}
	}
	args = append(args, image(), "sh", "-c", `tar -xf - && exec "$@" </dev/null`, "box")
	run := exec.Command("podman", append(args, cmd...)...)
	run.Stdin, run.Stdout, run.Stderr = files, os.Stdout, os.Stderr
	err = run.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.ExitCode())
	}
	check(err)
}

// source packs the working copy, with changes that are not committed.
func source() (io.Reader, error) {
	list, err := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, name := range strings.Split(strings.TrimRight(string(list), "\x00"), "\x00") {
		if st, err := os.Lstat(name); err != nil || !st.Mode().IsRegular() {
			continue // deleted, but not in git yet
		}
		b, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b))}); err != nil {
			return nil, err
		}
		if _, err := w.Write(b); err != nil {
			return nil, err
		}
	}
	return &buf, w.Close()
}

// image makes the image if this recipe has none yet. Its tag is a hash of what
// goes in, so branches with different recipes do not replace each other's.
func image() string {
	dir, err := os.MkdirTemp("", "portablediary-box-")
	check(err)
	defer os.RemoveAll(dir)
	sum := sha256.New()
	for _, f := range []string{"tools/box/Containerfile", "go.mod", "go.sum"} {
		b, err := os.ReadFile(f)
		check(err)
		fmt.Fprintf(sum, "%s %d\n%s", f, len(b), b)
		check(os.WriteFile(filepath.Join(dir, filepath.Base(f)), b, 0o644))
	}
	tag := fmt.Sprintf("localhost/portablediary-box:%x", sum.Sum(nil)[:6])
	if exec.Command("podman", "image", "exists", tag).Run() == nil {
		return tag
	}
	log.Print("making the image, which happens once and takes a few minutes")
	build := exec.Command("podman", "build", "--tag", tag, dir)
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	check(build.Run())
	return tag
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
