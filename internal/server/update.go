package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"portablediary/internal/update"
	"portablediary/internal/vault"
)

// newer looks for a later version of the program in the places where one is
// likely to be: where the last one came from, next to the program, and in the
// downloads. It never goes online.
func (s *Server) newer(last string) *update.Package {
	if s.Home == "" {
		return nil
	}
	places := []string{last, s.Home, filepath.Dir(s.Home)}
	if home, err := os.UserHomeDir(); err == nil {
		places = append(places, filepath.Join(home, "Downloads"))
	}
	var best *update.Package
	for _, d := range places {
		if d == "" {
			continue
		}
		p, err := update.Open(d)
		if err != nil {
			continue
		}
		if at := s.Version; best == nil && update.Newer(p.Version, at) || best != nil && update.Newer(p.Version, best.Version) {
			best.Close()
			best = p
		} else {
			p.Close()
		}
	}
	return best
}

// update installs a new version. The diary is locked first, so the program that
// starts next finds it closed and complete.
func (s *Server) update(v *vault.Vault, from string) (any, error) {
	if s.Home == "" {
		return nil, errors.New("this copy of the program cannot update itself")
	}
	if v.ReadOnly() {
		return nil, vault.ErrReadOnly
	}
	p, err := update.Open(from)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	switch {
	case p.Version == s.Version:
		return nil, fmt.Errorf("that is version %s, which you already have", p.Version)
	case !update.Newer(p.Version, s.Version):
		return nil, fmt.Errorf("that is version %s, which is older than yours (%s)", p.Version, s.Version)
	}
	if err := p.Install(s.Home); err != nil {
		return nil, err
	}
	set := v.Settings()
	set.Updates = filepath.Dir(p.Path) // the next version will probably be there, too
	_ = v.SetSettings(set)
	s.mu.Lock()
	s.updated = true
	s.mu.Unlock()
	s.lock("quit")
	time.AfterFunc(700*time.Millisecond, s.Quit)
	return map[string]string{"version": p.Version}, nil
}
