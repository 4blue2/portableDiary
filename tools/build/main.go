// Command build compiles portableDiary for every platform and assembles the
// folder that goes on the USB stick:
//
//	go run ./tools/build
package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"portablediary/internal/crypt"
	"portablediary/internal/spell"
	"portablediary/internal/update"
)

const latest = "1.3.0"

//go:embed assets
var assets embed.FS

// These only change for a try-out.
var (
	version = latest
	dist    = "dist"
)

type target struct{ goos, goarch, out string }

func main() {
	log.SetFlags(0)
	flag.StringVar(&version, "version", version, "version to build, for testing updates")
	flag.StringVar(&dist, "dist", dist, "folder to put it in")
	flag.Parse()
	key := signingKey()
	oldDiaries()
	// Everything is made on the side first, so a build that fails changes nothing.
	check(os.MkdirAll(dist, 0o755))
	failed, _ := filepath.Glob(filepath.Join(dist, ".new-*"))
	for _, d := range failed {
		os.RemoveAll(d)
	}
	work, err := os.MkdirTemp(dist, ".new-")
	check(err)
	defer os.RemoveAll(work)
	root := filepath.Join(work, "portableDiary")

	targets := []target{
		{"windows", "amd64", filepath.Join(root, "portableDiary.exe")},
		{"linux", "amd64", filepath.Join(root, "bin", "portableDiary-linux-x64")},
		{"linux", "arm64", filepath.Join(root, "bin", "portableDiary-linux-arm64")},
		{"darwin", "amd64", filepath.Join(work, "mac-x64")},
		{"darwin", "arm64", filepath.Join(work, "mac-arm64")},
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 2) // the compiler itself is already parallel
	for _, t := range targets {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			compile(t)
		})
	}
	wg.Wait()

	check(runFromSwap(targets[0].out))
	app := filepath.Join(root, "portableDiary.app", "Contents")
	check(universal(filepath.Join(app, "MacOS", "portableDiary"), targets[3].out, targets[4].out))
	write(filepath.Join(app, "Info.plist"), []byte(strings.ReplaceAll(plist, "VERSION", version)), 0o644)
	write(filepath.Join(app, "Resources", "icon.icns"), asset("icon.icns"), 0o644)
	write(filepath.Join(root, "start-linux.sh"), lf(asset("start-linux.sh")), 0o755)
	write(filepath.Join(root, "README.txt"), bytes.ReplaceAll(lf(asset("README.txt")), []byte("\n"), []byte("\r\n")), 0o644)
	font, err := os.ReadFile(filepath.Join("web", "fonts", "LICENSE.txt"))
	check(err)
	write(filepath.Join(root, "bin", "LICENSES.txt"), slices.Concat([]byte(licenses), font, []byte("\n\nEnglish word list of the spell checker\n\n"), []byte(spell.License)), 0o644)
	check(update.Sign(root, version, key))
	sums(work, root)
	pack(root)
	install(root, filepath.Join(dist, "portableDiary"))
}

// oldDiaries makes sure that this version opens the diaries of all versions
// before it, and leaves one of its own for the versions to come.
func oldDiaries() {
	args := []string{"test", "-count=1", "-run", "^TestDiariesOfEarlierVersions$", "./internal/vault"}
	own := "v" + latest
	if _, err := os.Stat(filepath.Join("internal", "vault", "testdata", own)); err != nil {
		os.Setenv("MAKE_DIARY", own)
	}
	if out, err := exec.Command("go", args...).CombinedOutput(); err != nil {
		log.Fatalf("Nothing was built, because this version cannot open the diaries of earlier ones:\n%s", out)
	}
	os.Unsetenv("MAKE_DIARY")
}

// signingKey reads the key that new versions are signed with. The program only
// installs versions signed with it, so the key must stay on this computer, and
// it must not get lost: without it, copies in use cannot be updated from their
// window any more, only by copying the files.
func signingKey() ed25519.PrivateKey {
	const secret, public = "tools/build/signing.key", "internal/update/public.key"
	b, err := os.ReadFile(secret)
	if os.IsNotExist(err) {
		if old, _ := os.ReadFile(public); len(bytes.TrimSpace(old)) > 0 {
			log.Fatalf("%s is missing. Restore it from a backup. To start over with a new key, empty %s first.", secret, public)
		}
		b = []byte(base64.StdEncoding.EncodeToString(crypt.Random(ed25519.SeedSize)) + "\n")
		check(os.WriteFile(secret, b, 0o600))
		err = nil
	}
	check(err)
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		log.Fatal(secret + " is damaged")
	}
	key := ed25519.NewKeyFromSeed(seed)
	pub := base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) + "\n"
	if old, _ := os.ReadFile(public); string(old) != pub {
		if len(bytes.TrimSpace(old)) > 0 {
			log.Fatalf("%s does not belong to %s", secret, public)
		}
		check(os.WriteFile(public, []byte(pub), 0o644))
	}
	return key
}

// install replaces the program in the finished folder. It never touches a diary
// that somebody keeps there. Files are moved out of the way, not deleted, since
// Windows allows only that while the program is running.
func install(from, to string) {
	check(os.MkdirAll(to, 0o755))
	leftovers, _ := filepath.Glob(filepath.Join(dist, ".old-*"))
	for _, d := range leftovers {
		os.RemoveAll(d)
	}
	old, err := os.MkdirTemp(dist, ".old-")
	check(err)
	list, err := os.ReadDir(from)
	check(err)
	for _, d := range list {
		if d.Name() == "diary" {
			log.Fatal("a build must not contain a diary")
		}
		if err := os.Rename(filepath.Join(to, d.Name()), filepath.Join(old, d.Name())); err != nil && !os.IsNotExist(err) {
			log.Fatal(err)
		}
		if err := os.Rename(filepath.Join(from, d.Name()), filepath.Join(to, d.Name())); err != nil {
			os.Rename(filepath.Join(old, d.Name()), filepath.Join(to, d.Name()))
			log.Fatal(err)
		}
	}
	if os.RemoveAll(old) != nil {
		fmt.Println("The diary is open right now. Close it and start it again to use the new version.")
	}
}

var zipRe = regexp.MustCompile(`^portableDiary-\d+\.\d+\.\d+\.zip$`)

// pack makes the file for updating other copies. Its folder has a name of its
// own, because macOS replaces a folder of the same name with all that is in it.
func pack(root string) {
	list, err := os.ReadDir(dist)
	check(err)
	for _, d := range list {
		if zipRe.MatchString(d.Name()) { // not a backup of a diary
			check(os.Remove(filepath.Join(dist, d.Name())))
		}
	}
	name := "portableDiary-" + version
	f, err := os.Create(filepath.Join(dist, name+".zip"))
	check(err)
	z := zip.NewWriter(f)
	check(filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		h := &zip.FileHeader{Name: name + "/" + filepath.ToSlash(rel), Method: zip.Deflate, Modified: time.Now()}
		h.SetMode(0o644)
		if s := filepath.Base(p); strings.HasPrefix(s, "portableDiary") || strings.HasSuffix(s, ".sh") { // like update.unpack
			h.SetMode(0o755)
		}
		w, err := z.CreateHeader(h)
		if err == nil {
			_, err = w.Write(b)
		}
		return err
	}))
	check(z.Close())
	check(f.Close())
}

func compile(t target) {
	flags := "-s -w -buildid= -X main.version=" + version
	if t.goos == "windows" {
		flags += " -H=windowsgui"
	}
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", flags, "-o", t.out, "./cmd/portablediary")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+t.goos, "GOARCH="+t.goarch)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		log.Fatalf("%s/%s: %v", t.goos, t.goarch, err)
	}
}

// runFromSwap sets two flags in the program header that tell Windows to load
// the program into memory completely when it starts from a removable or network
// drive. Without them it would crash when the stick is pulled out.
func runFromSwap(name string) error {
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	at := int(binary.LittleEndian.Uint32(b[0x3c:]))
	if string(b[at:at+4]) != "PE\x00\x00" {
		return fmt.Errorf("%s is not a Windows program", name)
	}
	const removable, network = 0x0400, 0x0800
	flags := b[at+4+18:]
	binary.LittleEndian.PutUint16(flags, binary.LittleEndian.Uint16(flags)|removable|network)
	return os.WriteFile(name, b, 0o755)
}

// universal joins the two macOS builds into one file that runs on both Intel
// and Apple processors.
func universal(out, amd64, arm64 string) error {
	const align = 14 // 2^14 bytes, the page size of Apple processors
	type arch struct{ cpu, sub, off, size, align uint32 }
	archs := []arch{{cpu: 0x01000007, sub: 3}, {cpu: 0x0100000c, sub: 0}}
	var body [][]byte
	next := uint32(1 << align)
	for i, name := range []string{amd64, arm64} {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		archs[i].off, archs[i].size, archs[i].align = next, uint32(len(b)), align
		next = (next + uint32(len(b)) + 1<<align - 1) &^ (1<<align - 1)
		body = append(body, b)
	}
	var f bytes.Buffer
	binary.Write(&f, binary.BigEndian, []uint32{0xcafebabe, uint32(len(archs))})
	binary.Write(&f, binary.BigEndian, archs)
	for i, b := range body {
		f.Write(make([]byte, int(archs[i].off)-f.Len()))
		f.Write(b)
	}
	write(out, f.Bytes(), 0o755)
	return nil
}

func sums(base, root string) {
	var lines []string
	check(filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(base, p)
		lines = append(lines, fmt.Sprintf("%x  %s\n", sha256.Sum256(b), filepath.ToSlash(rel)))
		fmt.Printf("%8.2f MB  %s\n", float64(len(b))/1e6, filepath.ToSlash(rel))
		return nil
	}))
	sort.Slice(lines, func(i, j int) bool { return lines[i][66:] < lines[j][66:] })
	write(filepath.Join(dist, "SHA256SUMS.txt"), []byte(strings.Join(lines, "")), 0o644)
}

func asset(name string) []byte {
	b, err := assets.ReadFile("assets/" + name)
	check(err)
	return b
}

func lf(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }

func write(name string, b []byte, mode os.FileMode) {
	check(os.MkdirAll(filepath.Dir(name), 0o755))
	check(os.WriteFile(name, b, mode))
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

const plist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key><string>portableDiary</string>
	<key>CFBundleExecutable</key><string>portableDiary</string>
	<key>CFBundleIdentifier</key><string>local.portablediary</string>
	<key>CFBundleIconFile</key><string>icon</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>VERSION</string>
	<key>CFBundleVersion</key><string>VERSION</string>
	<key>LSMinimumSystemVersion</key><string>12.0</string>
	<key>LSUIElement</key><true/>
</dict>
</plist>
`

const licenses = `portableDiary contains:

Go standard library, golang.org/x/crypto, golang.org/x/sys, golang.org/x/text
Copyright 2009 The Go Authors. All rights reserved.
Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:
   * Redistributions of source code must retain the above copyright notice,
     this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above copyright notice,
     this list of conditions and the following disclaimer in the documentation
     and/or other materials provided with the distribution.
   * Neither the name of Google LLC nor the names of its contributors may be
     used to endorse or promote products derived from this software without
     specific prior written permission.
THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS" AND
ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED
WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT OWNER OR CONTRIBUTORS BE LIABLE FOR
ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES
(INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES;
LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON
ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS
SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.

----------------------------------------------------------------------
Monaspace Argon font

`
