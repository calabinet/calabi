package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// Settings are the owner's choices for this Mac. The zero value is "off".
type Settings struct {
	Enabled   bool  `json:"enabled"`
	EnabledAt int64 `json:"enabled_at,omitempty"`
	// EnabledUID is the user who was at the console and confirmed. Remote control only runs while
	// that user is at the console: another account in front must never be covered or captured.
	// Zero (older files) means unknown, which is treated as "turn it on again".
	EnabledUID int `json:"enabled_uid,omitempty"`
	// LoginWindow switches on the login window option (remote login while nobody is logged in).
	// It is enabled by default whenever remote control is on unless LoginWindowDisabled is set.
	LoginWindow         bool `json:"login_window,omitempty"`
	LoginWindowDisabled bool `json:"login_window_disabled,omitempty"`
}

// Store keeps Settings in one small file. A missing, unreadable or corrupt file means off,
// so a broken file can never turn remote control on.
type Store struct {
	Path string
	mu   sync.Mutex
}

// Load returns the saved settings, or the off state.
func (s *Store) Load() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.Path)
	if err != nil {
		return Settings{}
	}
	var v Settings
	if json.Unmarshal(b, &v) != nil {
		return Settings{}
	}
	return v
}

// Save writes the settings atomically with owner-only permissions.
func (s *Store) Save(v Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Path == "" {
		return errors.New("no settings path")
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}
