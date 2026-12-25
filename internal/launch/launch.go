// Package launch finds a browser on the host computer and opens the diary in a
// window of its own, isolated from the owner's normal browser.
package launch

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const tempPrefix = "portableDiary-"

// nowhere is a proxy that does not exist. Every browser contacts its maker by
// itself when it starts, whatever the other settings say. With this, it reaches
// nothing but this computer, to which browsers always connect without a proxy.
const nowhere, nowherePort = "127.0.0.1", "9"

type kind int

const (
	chromium kind = iota
	firefox
	fallback // whatever the system opens links with; cannot be isolated
)

// Browser is a program that can show the diary.
type Browser struct {
	Path string
	kind kind
}

// Isolated reports whether the window runs in a private, throwaway profile.
func (b Browser) Isolated() bool { return b.kind != fallback }

func classify(path string) Browser {
	n := strings.ToLower(filepath.Base(path))
	if strings.Contains(n, "firefox") || strings.Contains(n, "librewolf") {
		return Browser{path, firefox}
	}
	return Browser{path, chromium}
}

// Find lists usable browsers, best first. prefer may name one explicitly.
func Find(prefer string) []Browser {
	var paths []string
	add := func(p string) {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			paths = append(paths, p)
		}
	}
	switch runtime.GOOS {
	case "windows":
		roots := []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramW6432"), os.Getenv("LocalAppData")}
		for _, rel := range []string{`Google\Chrome\Application\chrome.exe`, `Microsoft\Edge\Application\msedge.exe`,
			`BraveSoftware\Brave-Browser\Application\brave.exe`, `Chromium\Application\chrome.exe`, `Vivaldi\Application\vivaldi.exe`, `Mozilla Firefox\firefox.exe`} {
			for _, r := range roots {
				if r != "" {
					add(filepath.Join(r, rel))
				}
			}
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		for _, app := range []string{"Google Chrome", "Microsoft Edge", "Brave Browser", "Chromium", "Vivaldi", "Firefox"} {
			bin := app
			if app == "Firefox" {
				bin = "firefox"
			}
			for _, root := range []string{"/Applications", filepath.Join(home, "Applications")} {
				add(filepath.Join(root, app+".app", "Contents", "MacOS", bin))
			}
		}
	default:
		for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable", "brave-browser", "brave", "brave-origin", "vivaldi", "firefox", "firefox-esr", "librewolf"} {
			if p, err := exec.LookPath(n); err == nil {
				paths = append(paths, p)
			}
		}
	}
	var out []Browser
	if prefer != "" {
		out = append(out, classify(prefer))
	}
	seen := map[string]bool{prefer: true}
	for _, p := range paths {
		if !seen[p] {
			seen[p] = true
			out = append(out, classify(p))
		}
	}
	return append(out, Browser{kind: fallback})
}

// args builds the command line. The profile is empty and temporary, extensions
// are off, and private mode keeps the browser from writing pages to disk.
func (b Browser) args(url, profile string) (string, []string) {
	switch b.kind {
	case chromium:
		private := "--incognito"
		if strings.Contains(strings.ToLower(filepath.Base(b.Path)), "edge") {
			private = "--inprivate"
		}
		a := []string{"--app=" + url, "--user-data-dir=" + profile, private, "--window-size=1080,860",
			"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-sync",
			"--disable-background-networking", "--disable-component-update", "--disable-breakpad",
			"--disable-domain-reliability", "--disable-client-side-phishing-detection", "--no-pings", "--proxy-server=" + nowhere + ":" + nowherePort,
			"--disable-features=Translate,MediaRouter,AutofillServerCommunication,OptimizationHints,HighEfficiencyModeAvailable"}
		if runtime.GOOS == "linux" {
			a = append(a, "--password-store=basic")
		}
		return b.Path, a
	case firefox:
		return b.Path, []string{"--no-remote", "--profile", profile, "--private-window", url}
	}
	switch runtime.GOOS {
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		return "open", []string{url}
	}
	return "xdg-open", []string{url}
}

// chromiumState is the setting "secure DNS: off". Where the computer uses a well
// known name service, such as 1.1.1.1, Chromium otherwise looks for an encrypted
// one of the same provider, and does not send that through the proxy.
const chromiumState = `{"dns_over_https":{"mode":"off"}}`

const firefoxPrefs = `user_pref("browser.aboutwelcome.enabled", false);
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("browser.startup.homepage_override.mstone", "ignore");
user_pref("datareporting.healthreport.uploadEnabled", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("toolkit.telemetry.reportingpolicy.firstRun", false);
user_pref("termsofuse.bypassNotification", true);
user_pref("browser.sessionstore.resume_from_crash", false);
user_pref("layout.spellcheckDefault", 0);
user_pref("network.proxy.type", 1);
user_pref("network.proxy.http", "` + nowhere + `");
user_pref("network.proxy.http_port", ` + nowherePort + `);
user_pref("network.proxy.ssl", "` + nowhere + `");
user_pref("network.proxy.ssl_port", ` + nowherePort + `);
user_pref("network.proxy.failover_direct", false);
user_pref("network.proxy.allow_bypass", false);
user_pref("network.connectivity-service.enabled", false);
user_pref("network.captive-portal-service.enabled", false);
user_pref("network.trr.mode", 5);
`

var snapCall = regexp.MustCompile(`/snap/bin/([a-z0-9-]+)`)

// snapFolder returns where a browser installed as a snap can keep a profile, or
// "" for any other browser. Ubuntu's Firefox and Chromium are snaps, and those
// cannot see the system's temporary folder.
func snapFolder(browser string) string {
	home, err := os.UserHomeDir()
	if err != nil || runtime.GOOS != "linux" {
		return ""
	}
	name := ""
	if real, err := filepath.EvalSymlinks(browser); err == nil && filepath.Base(real) == "snap" {
		name = filepath.Base(browser) // /snap/bin/firefox links to /usr/bin/snap
	} else if f, err := os.Open(browser); err == nil { // /usr/bin/firefox is a script that calls it
		b := make([]byte, 4096)
		n, _ := io.ReadFull(f, b)
		f.Close()
		if m := snapCall.FindSubmatch(b[:n]); m != nil && b[0] == '#' {
			name = string(m[1])
		}
	}
	if name == "" {
		return ""
	}
	return filepath.Join(home, "snap", name, "common")
}

// Window is a running browser window.
type Window struct {
	cmd     *exec.Cmd
	profile string
	Exited  chan struct{}
}

// Start opens url.
func (b Browser) Start(url string) (*Window, error) {
	w := &Window{Exited: make(chan struct{})}
	if b.Isolated() {
		root := snapFolder(b.Path)
		if root != "" {
			_ = os.MkdirAll(root, 0o700)
		}
		dir, err := os.MkdirTemp(root, tempPrefix)
		if err != nil {
			return nil, err
		}
		w.profile = dir
		name, text := "Local State", chromiumState
		if b.kind == firefox {
			name, text = "user.js", firefoxPrefs
		}
		_ = os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600)
	}
	name, args := b.args(url, w.profile)
	w.cmd = exec.Command(name, args...)
	if err := w.cmd.Start(); err != nil {
		os.RemoveAll(w.profile)
		return nil, err
	}
	go func() { _ = w.cmd.Wait(); close(w.Exited) }()
	return w, nil
}

// Close ends the browser started for this window, if it is an isolated one,
// and removes its temporary profile from the host computer.
func (w *Window) Close() {
	if w == nil || w.profile == "" {
		return
	}
	select {
	case <-w.Exited:
	case <-time.After(1500 * time.Millisecond):
		_ = w.cmd.Process.Kill()
		<-w.Exited
	}
	for range 25 { // child processes need a moment to let go of their files
		if os.RemoveAll(w.profile) == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Sweep removes profiles left behind if an earlier run was cut off.
func Sweep() {
	list, _ := filepath.Glob(filepath.Join(os.TempDir(), tempPrefix+"*"))
	if home, err := os.UserHomeDir(); err == nil && runtime.GOOS == "linux" {
		snaps, _ := filepath.Glob(filepath.Join(home, "snap", "*", "common", tempPrefix+"*"))
		list = append(list, snaps...)
	}
	for _, d := range list {
		if st, err := os.Stat(d); err == nil && st.IsDir() && time.Since(st.ModTime()) > 7*24*time.Hour {
			os.RemoveAll(d)
		}
	}
}
