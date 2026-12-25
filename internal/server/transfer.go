package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"portablediary/internal/vault"
)

type importing struct {
	credential
	Path string `json:"path"`
}

func (s *Server) importIn(p json.RawMessage) (in importing, from vault.Source, err error) {
	if in, err = decode[importing](p); err != nil {
		return
	}
	path, err := cleanPath(in.Path)
	if err == nil {
		from, err = vault.Locate(path, s.Dir)
	}
	if err != nil {
		in.wipe()
	}
	return in, from, err
}

// needsKey tells the window to ask for the passphrase of the other diary.
func needsKey(err error) error {
	var n vault.NeedsKey
	if !errors.As(err, &n) {
		return err
	}
	code := "key"
	if n.KeyFile {
		code += " file"
	}
	if n.Recovery {
		code += " recovery"
	}
	return codedError{code, err}
}

// cleanPath makes sense of a location the way people paste it: in quotes, as a
// file address, or with ~ for the home folder.
func cleanPath(p string) (string, error) {
	p = strings.TrimSpace(strings.Trim(strings.TrimSpace(p), `"'`))
	if u, err := url.Parse(p); err == nil && strings.EqualFold(u.Scheme, "file") {
		p = u.Path
		if runtime.GOOS == "windows" {
			p = strings.TrimPrefix(p, "/")
			if u.Host != "" {
				p = "//" + u.Host + "/" + p
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && (p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)) {
		p = filepath.Join(home, p[1:])
	}
	if runtime.GOOS == "windows" && len(p) == 2 && p[1] == ':' {
		p += `\` // the drive, and not the folder that is current there
	}
	switch {
	case p == "":
		return "", errors.New("enter a location")
	case filepath.IsAbs(p):
		return filepath.Clean(p), nil
	case runtime.GOOS == "windows":
		return "", errors.New(`enter the whole path, such as E:\portableDiary`)
	}
	return "", errors.New("enter the whole path, starting with /")
}

type place struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// places lists the locations people keep things in, with all connected drives.
func places(dataDir string) []place {
	out := []place{{"This program", filepath.Dir(dataDir)}}
	home, _ := os.UserHomeDir()
	for _, n := range []string{"", "Desktop", "Documents", "Downloads"} {
		if d := filepath.Join(home, n); home != "" && isDir(d) {
			out = append(out, place{cmp.Or(n, "Home"), d})
		}
	}
	switch runtime.GOOS {
	case "windows":
		for c := 'A'; c <= 'Z'; c++ {
			if d := string(c) + `:\`; isDir(d) {
				out = append(out, place{string(c) + ":", d})
			}
		}
	case "darwin":
		out = append(out, under("/Volumes")...)
	default:
		u := os.Getenv("USER")
		out = slices.Concat(out, under("/media/"+u), under("/run/media/"+u), under("/mnt"))
	}
	return out
}

// sources looks for other diaries and exported files in all those places. A
// drive that does not answer, such as one in the network, is not waited for.
func sources(dataDir string) []vault.Source {
	all := places(dataDir)
	found := make(chan []vault.Source, len(all))
	for _, p := range all {
		go func() { found <- vault.Look(p.Path, dataDir) }()
	}
	out, late := []vault.Source{}, time.After(3*time.Second)
wait:
	for range all {
		select {
		case list := <-found:
			for _, f := range list {
				if !slices.ContainsFunc(out, func(o vault.Source) bool { return o.Path == f.Path }) {
					out = append(out, f)
				}
			}
		case <-late:
			break wait
		}
	}
	slices.SortFunc(out, func(a, b vault.Source) int {
		return cmp.Or(cmp.Compare(b.Changed, a.Changed), strings.Compare(a.Path, b.Path))
	})
	return out[:min(len(out), 20)]
}

// exportTo suggests a folder: the last one, or else one in the home folder.
func exportTo(last string, all []place) string {
	if last != "" && isDir(last) {
		return last
	}
	for _, name := range []string{"Documents", "Home"} {
		if i := slices.IndexFunc(all, func(p place) bool { return p.Name == name }); i >= 0 {
			return all[i].Path
		}
	}
	return ""
}

// browse lists folders and the files that can be chosen, for the location picker.
func browse(p, dataDir string) (any, error) {
	if p == "" {
		if p, _ = os.UserHomeDir(); p == "" {
			p = filepath.Dir(dataDir)
		}
	}
	p, err := cleanPath(p)
	if err != nil {
		return nil, err
	}
	list, err := os.ReadDir(p)
	if err != nil {
		return nil, errors.New("that folder cannot be opened")
	}
	dirs, files := []string{}, []string{}
	for _, d := range list {
		n := d.Name()
		if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "$") {
			continue
		}
		switch ext := strings.ToLower(filepath.Ext(n)); {
		case d.IsDir(), d.Type()&os.ModeSymlink != 0 && isDir(filepath.Join(p, n)):
			dirs = append(dirs, n)
		case ext == ".zip", ext == ".diary":
			files = append(files, n)
		}
	}
	fold := func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) }
	slices.SortFunc(dirs, fold)
	slices.SortFunc(files, fold)
	parent := filepath.Dir(p)
	if parent == p {
		parent = ""
	}
	return map[string]any{"path": p, "parent": parent, "dirs": dirs, "files": files, "places": places(dataDir), "sep": string(filepath.Separator)}, nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func under(root string) (out []place) {
	list, _ := os.ReadDir(root)
	for _, d := range list {
		if p := filepath.Join(root, d.Name()); isDir(p) {
			out = append(out, place{d.Name(), p})
		}
	}
	return out
}
