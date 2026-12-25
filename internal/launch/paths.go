package launch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"portablediary/internal/vault"
)

// ErrTranslocated means macOS runs a quarantined app from a random read-only
// place, so it cannot see the folder it came from.
var ErrTranslocated = errors.New("macOS is isolating this app, so it cannot find your diary. Open Terminal, type \"xattr -dr com.apple.quarantine \" with a space at the end, drag the portableDiary folder into the window, press Enter, and start the app again")

// Home is the folder that holds the program: the one that moves between a stick
// and a computer. The program itself may be deeper inside.
func Home(exe string) string {
	base := filepath.Dir(exe)
	if s := filepath.ToSlash(base); strings.HasSuffix(s, ".app/Contents/MacOS") {
		return filepath.Dir(filepath.Dir(filepath.Dir(base)))
	} else if filepath.Base(base) == "bin" {
		return filepath.Dir(base)
	}
	return base
}

// Installed reports whether the program lies among others in a folder such as
// /usr/bin, where a package puts it. The portable folder also has a "bin", but
// the programs in there are called portableDiary-linux-….
func Installed(exe string) bool {
	return filepath.Base(filepath.Dir(exe)) == "bin" && !strings.HasPrefix(filepath.Base(exe), "portableDiary-")
}

// DataDir decides where the diary lives: next to the program, so that the whole
// folder can move between a USB stick and any computer. If the program was
// installed, or sits in a place that cannot be written to, it uses the home
// folder. A diary that is already next to the program always comes first.
func DataDir(exe, home string) (string, error) {
	if strings.Contains(filepath.ToSlash(exe), "/AppTranslocation/") {
		return "", ErrTranslocated
	}
	base := Home(exe)
	dir := filepath.Join(base, "diary")
	if vault.Inspect(dir).Exists || home == "" || !Installed(exe) && vault.Writable(base) {
		return dir, nil
	}
	return filepath.Join(home, "portableDiary", "diary"), nil
}

// Executable returns the program's real location.
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return exe, nil
}
