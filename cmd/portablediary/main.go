// portableDiary is an encrypted diary that runs from a USB stick.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"portablediary/internal/crypt"
	"portablediary/internal/launch"
	"portablediary/internal/server"
	"portablediary/internal/update"
	"portablediary/web"
)

var version = "dev"

func main() {
	attachConsole()
	data := flag.String("data", "", "folder that holds the diary (default: \"diary\" next to the program)")
	browser := flag.String("browser", "", "path of the browser to use")
	noBrowser := flag.Bool("no-browser", false, "do not open a window, print the one-time address instead")
	port := flag.String("port", "0", "local port to use (default: any free one)")
	keep := flag.Bool("keep", false, "keep running after the window is closed")
	home := flag.String("home", "", "folder that holds the program (set by start-linux.sh, which runs a copy)")
	show := flag.Bool("version", false, "print the version")
	flag.Parse()
	if *show {
		fmt.Println("portableDiary", version)
		return
	}
	srv, err := run(*data, *home, *browser, *port, *noBrowser, *keep)
	if err == nil && srv.Updated() {
		err = restart(filepath.Join(srv.Home, filepath.FromSlash(update.Main())))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "portableDiary:", err)
		alert(err.Error())
		os.Exit(1)
	}
}

// updated tells the new version that it has just replaced an older one.
const updated = "PORTABLEDIARY_UPDATED"

func run(data, home, browser, port string, noBrowser, keep bool) (*server.Server, error) {
	exe, err := launch.Executable()
	if err != nil {
		return nil, err
	}
	if data == "" {
		user, _ := os.UserHomeDir()
		if data, err = launch.DataDir(exe, user); err != nil {
			return nil, err
		}
	}
	if data, err = filepath.Abs(data); err != nil {
		return nil, err
	}
	if home == "" {
		home = launch.Home(exe)
	}
	crypt.Harden()
	srv, err := server.New(data, version, port, web.Files)
	if err != nil {
		return nil, fmt.Errorf("cannot open a local connection: %w", err)
	}
	srv.Keep = keep
	srv.Installed = launch.Installed(exe)
	// Only a complete program can be updated, not one that was built by hand.
	if st, err := os.Stat(filepath.Join(home, filepath.FromSlash(update.Main()))); err == nil && st.Mode().IsRegular() && update.Main() != "" {
		srv.Home = home
		go update.Sweep(home)
	}
	srv.Fresh = os.Getenv(updated) != ""
	os.Unsetenv(updated)
	return srv, serve(srv, browser, noBrowser)
}

func serve(srv *server.Server, browser string, noBrowser bool) error {
	go srv.Serve()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	if !signal.Ignored(syscall.SIGHUP) { // as it is under nohup
		signal.Notify(sig, syscall.SIGHUP) // the terminal it was started from is closed
	}
	go func() { <-sig; srv.Quit() }()

	if noBrowser {
		fmt.Println(srv.URL())
		<-srv.Done()
		return nil
	}
	launch.Sweep()
	url := srv.URL()
	var windows []*launch.Window
	defer func() {
		for _, w := range windows {
			w.Close()
		}
	}()
	for _, b := range launch.Find(browser) {
		w, err := b.Start(url)
		if err != nil {
			continue
		}
		windows = append(windows, w)
		exited := w.Exited
		if !b.Isolated() {
			exited = nil // the opener exits at once, which says nothing
		}
		select {
		case <-srv.Connected():
			<-srv.Done()
			return nil
		case <-srv.Done():
			return nil
		case <-exited:
		case <-time.After(30 * time.Second):
		}
	}
	srv.Quit()
	return fmt.Errorf("no browser could be opened on this computer. Install any browser, or start with --no-browser and open the printed address yourself")
}
