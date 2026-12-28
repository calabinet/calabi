package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/creds"
	"github.com/calabinet/calabi/apps/client/internal/status"
)

func isolateConsoleSecret(t *testing.T) {
	t.Helper()
	creds.SetDataDir(t.TempDir())
	t.Cleanup(func() { creds.SetDataDir("") })
}

// An operator's own choice wins over anything generated.
func TestConsoleSecret_EnvWins(t *testing.T) {
	isolateConsoleSecret(t)
	t.Setenv("CALABI_STATUS_SECRET", "  chosen-by-the-operator \n")
	secret, source, _, err := resolveConsoleSecret()
	if err != nil {
		t.Fatal(err)
	}
	if secret != "chosen-by-the-operator" || source != "env" {
		t.Fatalf("got (%q, %q), want the trimmed env value", secret, source)
	}
}

// With nothing chosen, one secret is generated, saved, and then kept — a secret
// that rolled on every restart would lock out whoever just read it from the file.
func TestConsoleSecret_GeneratedOnceThenKept(t *testing.T) {
	isolateConsoleSecret(t)
	t.Setenv("CALABI_STATUS_SECRET", "")

	first, source, path, err := resolveConsoleSecret()
	if err != nil {
		t.Fatal(err)
	}
	if source != "generated" {
		t.Fatalf("first run source = %q, want generated", source)
	}
	if !regexp.MustCompile(`^v2-[a-z2-7]{6}(-[a-z2-7]{6}){3}$`).MatchString(first) {
		t.Fatalf("generated secret %q is not four groups of six base32 characters", first)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(b)) != first {
		t.Fatalf("saved file = %q (%v), want the secret", b, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Fatalf("secret file mode = %v, want 0600", fi.Mode().Perm())
		}
	}

	again, source, path2, err := resolveConsoleSecret()
	if err != nil {
		t.Fatal(err)
	}
	if again != first || source != "file" || path2 != path {
		t.Fatalf("second run = (%q, %q), want the same secret read back from %s", again, source, path)
	}
}

func TestConsoleSecretNeverLogged(t *testing.T) {
	isolateConsoleSecret(t)
	for _, env := range []string{"", "", "operator-secret-for-test"} {
		t.Setenv("CALABI_STATUS_SECRET", env)
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		configureConsoleUnlock(logger, &status.Server{}, "0.0.0.0:7400")
		secret, _, _, err := resolveConsoleSecret()
		if err != nil || secret == "" || strings.Contains(logs.String(), secret) {
			t.Fatal("unsafe console logging", err)
		}
	}
}

func TestConsoleLegacyFileRotatedOnce(t *testing.T) {
	isolateConsoleSecret(t)
	t.Setenv("CALABI_STATUS_SECRET", "")
	_, _, path, err := resolveConsoleSecret()
	if err != nil {
		t.Fatal(err)
	}
	const old = "abcdef-abcdef-abcdef-abcdef"
	if err = os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CALABI_STATUS_SECRET", "operator-choice")
	if v, src, _, err := resolveConsoleSecret(); err != nil || src != "env" || v != "operator-choice" {
		t.Fatal("operator override")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != old {
		t.Fatal("file changed under operator override")
	}
	t.Setenv("CALABI_STATUS_SECRET", "")
	v, src, _, err := resolveConsoleSecret()
	if err != nil || src != "generated" || v == old || !currentConsoleSecret.MatchString(v) {
		t.Fatal("legacy rotation failed")
	}
	if next, src, _, err := resolveConsoleSecret(); err != nil || src != "file" || v != next {
		t.Fatal("new secret was not retained")
	}
}

// CALABI_METRICS_TOKEN reaches the server only when it is safe to use, and is
// never logged either way.
func TestMetricsTokenFromEnvironment(t *testing.T) {
	isolateConsoleSecret(t)
	const unlockSecret = "operator-secret-for-test"
	t.Setenv("CALABI_STATUS_SECRET", unlockSecret)
	for name, tc := range map[string]struct {
		token string
		works bool
		log   string
	}{
		"unset":                  {"", false, ""},
		"good":                   {"a-long-enough-metrics-token", true, "can be read from other machines"},
		"too short":              {"short-token", false, "too short"},
		"same as unlock secret":  {unlockSecret, false, "must differ from the unlock secret"},
		"surrounding whitespace": {" a-long-enough-metrics-token\n", true, "can be read from other machines"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CALABI_METRICS_TOKEN", tc.token)
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			srv := status.NewServer(logger, status.New("test", ""), "127.0.0.1:0")
			configureConsoleUnlock(logger, srv, "0.0.0.0:7400")
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); _ = srv.Run(ctx) }()
			defer func() { cancel(); <-done }()

			req, _ := http.NewRequest("GET", <-srv.Ready()+"/metrics", nil)
			req.Host = "192.0.2.1:7400"
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(tc.token))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if got := resp.StatusCode == http.StatusOK; got != tc.works {
				t.Fatalf("scrape = %d, want allowed=%v", resp.StatusCode, tc.works)
			}
			cancel()
			<-done // the logger's buffer is ours again
			if !strings.Contains(logs.String(), tc.log) {
				t.Fatalf("log does not say %q:\n%s", tc.log, &logs)
			}
			if tok := strings.TrimSpace(tc.token); tok != "" && strings.Contains(logs.String(), tok) {
				t.Fatal("the metrics token was logged")
			}
		})
	}
}
