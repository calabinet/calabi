package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/calabinet/calabi/apps/calabi-manager/internal/auth"
)

func TestPasswordCLIInitAndReset(t *testing.T) {
	dir := t.TempDir()
	var errOut bytes.Buffer

	code := runPasswordCommand(false, []string{"--data-dir", dir, "--password-stdin"}, strings.NewReader("first-secret-password\n"), &errOut)
	if code != 0 {
		t.Fatalf("init-admin exit = %d, stderr = %s", code, errOut.String())
	}

	// Duplicate init-admin fails cleanly.
	errOut.Reset()
	code = runPasswordCommand(false, []string{"--data-dir", dir, "--password-stdin"}, strings.NewReader("another-secret-password\n"), &errOut)
	if code == 0 {
		t.Fatalf("duplicate init-admin should fail")
	}

	st, err := auth.Open(dir, auth.DefaultSessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := st.Authenticate("127.0.0.1", "admin", "first-secret-password")
	if err != nil {
		t.Fatalf("Authenticate after init-admin: %v", err)
	}

	// reset-password updates password and invalidates existing sessions.
	errOut.Reset()
	code = runPasswordCommand(true, []string{"--data-dir", dir, "--password-stdin"}, strings.NewReader("second-secret-password\n"), &errOut)
	if code != 0 {
		t.Fatalf("reset-password exit = %d, stderr = %s", code, errOut.String())
	}
	if _, err := st.LookupSession(token); err == nil {
		t.Fatalf("old session should be invalidated after reset-password")
	}
	if _, _, err := st.Authenticate("127.0.0.1", "admin", "second-secret-password"); err != nil {
		t.Fatalf("Authenticate with reset password: %v", err)
	}

	// UTF-8 BOM from Windows PowerShell stdin pipes is stripped cleanly.
	dirBOM := t.TempDir()
	errOut.Reset()
	code = runPasswordCommand(false, []string{"--data-dir", dirBOM, "--password-stdin"}, strings.NewReader("\ufeffbom-secret-password\r\n"), &errOut)
	if code != 0 {
		t.Fatalf("init-admin with BOM exit = %d, stderr = %s", code, errOut.String())
	}
	stBOM, err := auth.Open(dirBOM, auth.DefaultSessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := stBOM.Authenticate("127.0.0.1", "admin", "bom-secret-password"); err != nil {
		t.Fatalf("Authenticate after BOM stdin init: %v", err)
	}
}

func TestLoadServerConfigDefaultsAndValidation(t *testing.T) {
	t.Setenv("CALABI_MANAGER_ADDR", "")
	t.Setenv("CALABI_MANAGER_COORD_ADDR", "")
	t.Setenv("CALABI_COORD_MESH_ADMIN_ADDR", "")
	t.Setenv("CALABI_MANAGER_COORD_TOKEN", "")
	t.Setenv("CALABI_COORD_MESH_ADMIN_TOKEN", "")
	t.Setenv("CALABI_MANAGER_MESHNET_ID", "")
	t.Setenv("CALABI_MANAGER_DATA_DIR", "")
	t.Setenv("CALABI_MANAGER_SESSION_TTL", "")

	if _, err := loadServerConfig(); err == nil {
		t.Fatalf("expected error when coordinator admin token is missing")
	}

	t.Setenv("CALABI_COORD_MESH_ADMIN_TOKEN", "shared-token")
	cfg, err := loadServerConfig()
	if err != nil {
		t.Fatalf("loadServerConfig: %v", err)
	}
	if cfg.ListenAddr != defaultListenAddr {
		t.Fatalf("ListenAddr = %q, want %q", cfg.ListenAddr, defaultListenAddr)
	}
	if cfg.MeshnetID != 1 {
		t.Fatalf("MeshnetID = %d, want 1", cfg.MeshnetID)
	}

	t.Setenv("CALABI_MANAGER_MESHNET_ID", "0")
	if _, err := loadServerConfig(); err == nil {
		t.Fatalf("expected error for non-positive meshnet id")
	}
}
