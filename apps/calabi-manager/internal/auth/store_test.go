package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	st, err := Open(dir, 2*time.Hour)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	st.now = func() time.Time { return now }

	ok, err := st.Initialized()
	if err != nil || ok {
		t.Fatalf("Initialized before init = (%v, %v), want (false, nil)", ok, err)
	}
	if _, _, err := st.Authenticate("127.0.0.1", "admin", "secret-pass-123"); !errors.Is(err, ErrNotInitialized) {
		t.Fatalf("Authenticate before init err = %v, want ErrNotInitialized", err)
	}
	if err := st.InitAdmin("admin", "short"); !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("short password err = %v, want ErrPasswordTooShort", err)
	}

	const pass1 = "correct-horse-battery-staple"
	if err := st.InitAdmin("Admin", pass1); err != nil {
		t.Fatalf("InitAdmin: %v", err)
	}
	if err := st.InitAdmin("admin", pass1); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("second InitAdmin err = %v, want ErrAlreadyInitialized", err)
	}

	// Password plaintext must not appear on disk.
	rawAdmin, err := os.ReadFile(filepath.Join(dir, "admin.json"))
	if err != nil {
		t.Fatalf("read admin.json: %v", err)
	}
	if strings.Contains(string(rawAdmin), pass1) {
		t.Fatalf("admin.json leaked plaintext password")
	}

	// Authenticate succeeds and persists session token only as hash.
	token, sess, err := st.Authenticate("127.0.0.1", "admin", pass1)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if sess.Username != "admin" || sess.CSRFToken == "" {
		t.Fatalf("unexpected session: %+v", sess)
	}
	rawSessions, err := os.ReadFile(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatalf("read sessions.json: %v", err)
	}
	if strings.Contains(string(rawSessions), token) {
		t.Fatalf("sessions.json leaked plaintext session token")
	}

	// Reopening the store (simulating Manager restart) preserves the session.
	st2, err := Open(dir, 2*time.Hour)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	st2.now = func() time.Time { return now.Add(30 * time.Minute) }
	got, err := st2.LookupSession(token)
	if err != nil || got.CSRFToken != sess.CSRFToken {
		t.Fatalf("LookupSession after restart = (%+v, %v)", got, err)
	}

	// Expiry invalidates the session.
	st2.now = func() time.Time { return now.Add(3 * time.Hour) }
	if _, err := st2.LookupSession(token); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expired LookupSession err = %v, want ErrSessionNotFound", err)
	}

	// Resetting password invalidates active sessions immediately.
	st2.now = func() time.Time { return now.Add(10 * time.Minute) }
	token2, _, err := st2.Authenticate("127.0.0.1", "admin", pass1)
	if err != nil {
		t.Fatalf("Authenticate 2: %v", err)
	}
	const pass2 = "new-rotated-password-999"
	if err := st2.ResetPassword("", pass2); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if _, err := st2.LookupSession(token2); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("session survived password reset: %v", err)
	}
	if _, _, err := st2.Authenticate("127.0.0.1", "admin", pass1); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password still accepted: %v", err)
	}
	token3, _, err := st2.Authenticate("127.0.0.1", "admin", pass2)
	if err != nil {
		t.Fatalf("Authenticate with new password: %v", err)
	}
	if err := st2.RevokeSession(token3); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}
	if _, err := st2.LookupSession(token3); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("revoked session still valid: %v", err)
	}
}

func TestStoreLoginRateLimit(t *testing.T) {
	st, err := Open(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.InitAdmin("admin", "valid-password-123"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxFailedLogins; i++ {
		if _, _, err := st.Authenticate("203.0.113.5", "admin", "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d err = %v, want ErrInvalidCredentials", i, err)
		}
	}
	if _, _, err := st.Authenticate("203.0.113.5", "admin", "valid-password-123"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited after %d failures, got %v", maxFailedLogins, err)
	}
}
