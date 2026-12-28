package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Settings holds persisted Windows unattended remote-control preferences.
type Settings struct {
	Enabled bool `json:"enabled"`
}

// Store atomically persists Settings to a JSON file on disk.
type Store struct {
	Path string
	mu   sync.Mutex
}

// Load returns the stored settings, or zero Settings if the file does not exist or is invalid.
func (s *Store) Load() Settings {
	if s == nil || s.Path == "" {
		return Settings{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		return Settings{}
	}
	var out Settings
	if json.Unmarshal(raw, &out) != nil {
		return Settings{}
	}
	return out
}

// Save writes Settings atomically via temp file + rename.
func (s *Store) Save(st Settings) error {
	if s == nil || s.Path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}

// DiscoverAgentExe locates calabi-win-remote-host.exe via CALABI_WIN_REMOTE_HOST_EXE or
// alongside the running calabi.exe executable.
func DiscoverAgentExe() string {
	if env := os.Getenv("CALABI_WIN_REMOTE_HOST_EXE"); env != "" {
		if st, err := os.Stat(env); err == nil && !st.IsDir() {
			return env
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	candidate := filepath.Join(filepath.Dir(exe), "calabi-win-remote-host.exe")
	if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
		return candidate
	}
	return ""
}
