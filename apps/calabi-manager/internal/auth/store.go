package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	DefaultUsername   = "admin"
	MinPasswordLength = 10
	DefaultSessionTTL = 24 * time.Hour

	argonTime    = 3
	argonMemory  = 64 * 1024 // 64 MiB
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16

	maxFailedLogins = 10
	failedWindow    = 10 * time.Minute
)

var (
	ErrNotInitialized     = errors.New("admin credentials not initialized")
	ErrAlreadyInitialized = errors.New("admin credentials already initialized; use reset-password to change")
	ErrInvalidUsername    = errors.New("username must be 1-64 ASCII letters, digits, '.', '_' or '-'")
	ErrPasswordTooShort   = fmt.Errorf("password must be at least %d characters", MinPasswordLength)
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrRateLimited        = errors.New("too many failed login attempts; try again later")
	ErrSessionNotFound    = errors.New("session not found or expired")
)

type adminRecord struct {
	Username           string    `json:"username"`
	PasswordHash       string    `json:"password_hash"`
	PasswordGeneration int64     `json:"password_generation"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// Session represents an authenticated browser session.
type Session struct {
	TokenHash          string    `json:"token_hash"`
	CSRFToken          string    `json:"csrf_token"`
	Username           string    `json:"username"`
	PasswordGeneration int64     `json:"password_generation"`
	CreatedAt          time.Time `json:"created_at"`
	ExpiresAt          time.Time `json:"expires_at"`
}

type sessionFile struct {
	Sessions []Session `json:"sessions"`
}

// Store persists the single server admin credential hash and active sessions
// in a data directory (e.g., a mounted persistent volume).
type Store struct {
	dir        string
	sessionTTL time.Duration
	now        func() time.Time

	mu       sync.Mutex
	failures map[string][]time.Time
}

// Open creates a Store backed by dir (created with 0700 if missing).
func Open(dir string, sessionTTL time.Duration) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("data directory is required")
	}
	if sessionTTL <= 0 {
		sessionTTL = DefaultSessionTTL
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	return &Store{
		dir:        dir,
		sessionTTL: sessionTTL,
		now:        time.Now,
		failures:   map[string][]time.Time{},
	}, nil
}

func (s *Store) adminPath() string    { return filepath.Join(s.dir, "admin.json") }
func (s *Store) sessionsPath() string { return filepath.Join(s.dir, "sessions.json") }

// Initialized reports whether an admin credential has been created.
func (s *Store) Initialized() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok, err := s.readAdminLocked()
	return ok, err
}

// InitAdmin creates the initial admin account. Fails with ErrAlreadyInitialized
// if admin credentials already exist.
func (s *Store) InitAdmin(username, password string) error {
	user, err := normalizeUsername(username)
	if err != nil {
		return err
	}
	if err := validatePassword(password); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok, err := s.readAdminLocked(); err != nil {
		return err
	} else if ok {
		return ErrAlreadyInitialized
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	rec := adminRecord{
		Username:           user,
		PasswordHash:       hash,
		PasswordGeneration: 1,
		UpdatedAt:          s.now().UTC(),
	}
	if err := writeJSONAtomic(s.adminPath(), rec); err != nil {
		return err
	}
	return writeJSONAtomic(s.sessionsPath(), sessionFile{})
}

// ResetPassword rotates the admin password (and optionally updates the username
// if non-empty), incrementing PasswordGeneration so every existing session is
// immediately invalidated.
func (s *Store) ResetPassword(username, password string) error {
	if err := validatePassword(password); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok, err := s.readAdminLocked()
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotInitialized
	}
	if strings.TrimSpace(username) != "" {
		user, err := normalizeUsername(username)
		if err != nil {
			return err
		}
		rec.Username = user
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	rec.PasswordHash = hash
	rec.PasswordGeneration++
	rec.UpdatedAt = s.now().UTC()
	if err := writeJSONAtomic(s.adminPath(), rec); err != nil {
		return err
	}
	// Clear all active sessions on password reset.
	return writeJSONAtomic(s.sessionsPath(), sessionFile{})
}

// ChangePassword verifies currentPassword, rotates to newPassword, bumps
// PasswordGeneration (invalidating all prior sessions), and mints one fresh
// session for the calling admin browser.
func (s *Store) ChangePassword(currentPassword, newPassword string) (string, Session, error) {
	if err := validatePassword(newPassword); err != nil {
		return "", Session{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok, err := s.readAdminLocked()
	if err != nil {
		return "", Session{}, err
	}
	if !ok {
		return "", Session{}, ErrNotInitialized
	}
	if !verifyPassword(currentPassword, rec.PasswordHash) {
		return "", Session{}, ErrInvalidCredentials
	}
	hash, err := hashPassword(newPassword)
	if err != nil {
		return "", Session{}, err
	}
	now := s.now().UTC()
	rec.PasswordHash = hash
	rec.PasswordGeneration++
	rec.UpdatedAt = now
	if err := writeJSONAtomic(s.adminPath(), rec); err != nil {
		return "", Session{}, err
	}

	rawToken, err := randomToken(32)
	if err != nil {
		return "", Session{}, err
	}
	csrfToken, err := randomToken(32)
	if err != nil {
		return "", Session{}, err
	}
	sess := Session{
		TokenHash:          hashToken(rawToken),
		CSRFToken:          csrfToken,
		Username:           rec.Username,
		PasswordGeneration: rec.PasswordGeneration,
		CreatedAt:          now,
		ExpiresAt:          now.Add(s.sessionTTL),
	}
	if err := writeJSONAtomic(s.sessionsPath(), sessionFile{Sessions: []Session{sess}}); err != nil {
		return "", Session{}, err
	}
	return rawToken, sess, nil
}

// ActiveSessionCount returns the number of unexpired sessions for the current
// password generation.
func (s *Store) ActiveSessionCount() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok, err := s.readAdminLocked()
	if err != nil || !ok {
		return 0, err
	}
	list, err := s.readSessionsLocked()
	if err != nil {
		return 0, err
	}
	return len(pruneSessions(list, rec.PasswordGeneration, s.now().UTC())), nil
}

// RevokeOtherSessions drops every persisted session except keepRawToken and
// returns how many other sessions were revoked.
func (s *Store) RevokeOtherSessions(keepRawToken string) (int, error) {
	keepHash := hashToken(strings.TrimSpace(keepRawToken))

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok, err := s.readAdminLocked()
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, ErrNotInitialized
	}
	list, err := s.readSessionsLocked()
	if err != nil {
		return 0, err
	}
	valid := pruneSessions(list, rec.PasswordGeneration, s.now().UTC())
	kept := make([]Session, 0, 1)
	revoked := 0
	for _, sess := range valid {
		if subtle.ConstantTimeCompare([]byte(sess.TokenHash), []byte(keepHash)) == 1 {
			kept = append(kept, sess)
		} else {
			revoked++
		}
	}
	if err := writeJSONAtomic(s.sessionsPath(), sessionFile{Sessions: kept}); err != nil {
		return 0, err
	}
	return revoked, nil
}

// Authenticate verifies username + password and creates a new persisted session.
// Returns the opaque session token (for the HttpOnly cookie) and Session metadata.
func (s *Store) Authenticate(clientKey, username, password string) (string, Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	if s.isRateLimitedLocked(clientKey, now) {
		return "", Session{}, ErrRateLimited
	}

	rec, ok, err := s.readAdminLocked()
	if err != nil {
		return "", Session{}, err
	}
	if !ok {
		return "", Session{}, ErrNotInitialized
	}

	user := strings.ToLower(strings.TrimSpace(username))
	userMatch := subtle.ConstantTimeCompare([]byte(user), []byte(rec.Username)) == 1
	passMatch := verifyPassword(password, rec.PasswordHash)
	if !userMatch || !passMatch {
		s.recordFailureLocked(clientKey, now)
		return "", Session{}, ErrInvalidCredentials
	}
	delete(s.failures, clientKey)

	rawToken, err := randomToken(32)
	if err != nil {
		return "", Session{}, err
	}
	csrfToken, err := randomToken(32)
	if err != nil {
		return "", Session{}, err
	}
	sess := Session{
		TokenHash:          hashToken(rawToken),
		CSRFToken:          csrfToken,
		Username:           rec.Username,
		PasswordGeneration: rec.PasswordGeneration,
		CreatedAt:          now,
		ExpiresAt:          now.Add(s.sessionTTL),
	}

	list, err := s.readSessionsLocked()
	if err != nil {
		return "", Session{}, err
	}
	kept := pruneSessions(list, rec.PasswordGeneration, now)
	kept = append(kept, sess)
	if err := writeJSONAtomic(s.sessionsPath(), sessionFile{Sessions: kept}); err != nil {
		return "", Session{}, err
	}
	return rawToken, sess, nil
}

// LookupSession validates an opaque cookie token against persisted sessions and
// current admin password generation.
func (s *Store) LookupSession(rawToken string) (Session, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return Session{}, ErrSessionNotFound
	}
	wantHash := hashToken(rawToken)

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok, err := s.readAdminLocked()
	if err != nil {
		return Session{}, err
	}
	if !ok {
		return Session{}, ErrSessionNotFound
	}
	list, err := s.readSessionsLocked()
	if err != nil {
		return Session{}, err
	}
	now := s.now().UTC()
	for _, sess := range list {
		if subtle.ConstantTimeCompare([]byte(sess.TokenHash), []byte(wantHash)) != 1 {
			continue
		}
		if sess.PasswordGeneration != rec.PasswordGeneration || !now.Before(sess.ExpiresAt) {
			return Session{}, ErrSessionNotFound
		}
		return sess, nil
	}
	return Session{}, ErrSessionNotFound
}

// RevokeSession deletes the session matching rawToken (idempotent).
func (s *Store) RevokeSession(rawToken string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil
	}
	wantHash := hashToken(rawToken)

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok, err := s.readAdminLocked()
	if err != nil {
		return err
	}
	var gen int64
	if ok {
		gen = rec.PasswordGeneration
	}
	list, err := s.readSessionsLocked()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	kept := make([]Session, 0, len(list))
	for _, sess := range list {
		if subtle.ConstantTimeCompare([]byte(sess.TokenHash), []byte(wantHash)) == 1 {
			continue
		}
		if gen != 0 && sess.PasswordGeneration != gen {
			continue
		}
		if !now.Before(sess.ExpiresAt) {
			continue
		}
		kept = append(kept, sess)
	}
	return writeJSONAtomic(s.sessionsPath(), sessionFile{Sessions: kept})
}

func (s *Store) isRateLimitedLocked(key string, now time.Time) bool {
	if key == "" {
		return false
	}
	cutoff := now.Add(-failedWindow)
	var active []time.Time
	for _, ts := range s.failures[key] {
		if ts.After(cutoff) {
			active = append(active, ts)
		}
	}
	if len(active) == 0 {
		delete(s.failures, key)
		return false
	}
	s.failures[key] = active
	return len(active) >= maxFailedLogins
}

func (s *Store) recordFailureLocked(key string, now time.Time) {
	if key == "" {
		return
	}
	s.failures[key] = append(s.failures[key], now)
}

func (s *Store) readAdminLocked() (adminRecord, bool, error) {
	raw, err := os.ReadFile(s.adminPath())
	if errors.Is(err, os.ErrNotExist) {
		return adminRecord{}, false, nil
	}
	if err != nil {
		return adminRecord{}, false, fmt.Errorf("read admin credentials: %w", err)
	}
	var rec adminRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return adminRecord{}, false, fmt.Errorf("parse admin credentials: %w", err)
	}
	if rec.Username == "" || rec.PasswordHash == "" {
		return adminRecord{}, false, errors.New("corrupt admin credentials file")
	}
	return rec, true, nil
}

func (s *Store) readSessionsLocked() ([]Session, error) {
	raw, err := os.ReadFile(s.sessionsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read sessions: %w", err)
	}
	var sf sessionFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		return nil, fmt.Errorf("parse sessions: %w", err)
	}
	return sf.Sessions, nil
}

func pruneSessions(list []Session, gen int64, now time.Time) []Session {
	kept := make([]Session, 0, len(list))
	for _, sess := range list {
		if sess.PasswordGeneration == gen && now.Before(sess.ExpiresAt) {
			kept = append(kept, sess)
		}
	}
	return kept
}

func normalizeUsername(raw string) (string, error) {
	u := strings.ToLower(strings.TrimSpace(raw))
	if u == "" {
		u = DefaultUsername
	}
	if len(u) > 64 {
		return "", ErrInvalidUsername
	}
	for i := 0; i < len(u); i++ {
		c := u[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return "", ErrInvalidUsername
		}
	}
	return u, nil
}

func validatePassword(password string) error {
	if len([]rune(password)) < MinPasswordLength {
		return ErrPasswordTooShort
	}
	return nil
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

func verifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var memory uint32
	var iterations uint32
	var threads uint8
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return false
		}
		n, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil {
			return false
		}
		switch pair[0] {
		case "m":
			memory = uint32(n)
		case "t":
			iterations = uint32(n)
		case "p":
			threads = uint8(n)
		}
	}
	if memory == 0 || iterations == 0 || threads == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
