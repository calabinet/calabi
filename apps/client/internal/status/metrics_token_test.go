package status

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testMetricsToken = "metrics-token-for-tests-only"

func withBearer(h http.Handler, method, path, authorization string, change func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr, r.Host = otherPeer, consoleHost
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	if change != nil {
		change(r)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, r)
	return rr
}

// The token reads /metrics from another machine — with or without an unlock
// secret configured — and nothing else answers to it.
func TestMetricsTokenReadsMetricsOnly(t *testing.T) {
	for _, secret := range []string{testSecret, ""} {
		h, s, reached := guardUnderTest(t, secret)
		s.SetMetricsToken(testMetricsToken)
		bearer := "Bearer " + testMetricsToken

		for _, method := range []string{"GET", "HEAD"} {
			*reached = false
			if rr := withBearer(h, method, "/metrics", bearer, nil); rr.Code != http.StatusOK || !*reached {
				t.Fatalf("%s /metrics with the token = %d", method, rr.Code)
			} else if len(rr.Result().Cookies()) != 0 {
				t.Fatal("reading metrics started a console session")
			}
		}
		*reached = false
		for _, path := range []string{
			"/logs", "/logs/stream", "/tunnels", "/v1/local-token", "/v1/config/export", "/v1/tunnels",
			"/metrics/", "/metrics/../logs", "//metrics", "/logs?x=/metrics",
		} {
			for _, method := range []string{"GET", "POST", "DELETE"} {
				if withBearer(h, method, path, bearer, nil); *reached {
					t.Fatalf("the metrics token opened %s %s", method, path)
				}
			}
		}
		if withBearer(h, "POST", "/metrics", bearer, nil); *reached {
			t.Fatal("the metrics token allows more than reading")
		}
		// It is not the unlock secret either.
		if rr := unlock(h, otherPeer, consoleHost, testMetricsToken); rr.Code == http.StatusOK {
			t.Fatal("the metrics token unlocked the console")
		}
	}
}

func TestMetricsTokenRefusals(t *testing.T) {
	h, s, reached := guardUnderTest(t, testSecret)
	// Not configured: nothing passes, an empty bearer included.
	for _, a := range []string{"", "Bearer ", "Bearer " + testMetricsToken} {
		if rr := withBearer(h, "GET", "/metrics", a, nil); rr.Code != http.StatusUnauthorized || *reached {
			t.Fatalf("no token configured, Authorization %q = %d", a, rr.Code)
		}
	}
	s.SetMetricsToken(testMetricsToken)
	for _, a := range []string{"", "Bearer", "Bearer ", "Bearer wrong", testMetricsToken, "Basic " + testMetricsToken,
		"Bearer " + testMetricsToken + "x", "Bearer " + testSecret} {
		if rr := withBearer(h, "GET", "/metrics", a, nil); rr.Code != http.StatusUnauthorized || *reached {
			t.Fatalf("Authorization %q = %d, want 401", a, rr.Code)
		}
	}
	// In the address it would end up in access logs.
	if withBearer(h, "GET", "/metrics?token="+testMetricsToken, "", nil); *reached {
		t.Fatal("the token was accepted from the query string")
	}
	// Another site's page is refused before the token is looked at.
	rr := withBearer(h, "GET", "/metrics", "Bearer "+testMetricsToken, func(r *http.Request) {
		r.Header.Set("Origin", "https://evil.example")
	})
	if rr.Code != http.StatusForbidden || *reached {
		t.Fatalf("cross-site request = %d, want 403", rr.Code)
	}
}

// A scraper with a stale token retries for ever. That must not use up the
// guesses of the people unlocking the console, who may share its address.
func TestWrongMetricsTokenDoesNotThrottleUnlock(t *testing.T) {
	h, s, _ := guardUnderTest(t, testSecret)
	s.SetMetricsToken(testMetricsToken)
	for range 2 * unlockGlobalFails {
		withBearer(h, "GET", "/metrics", "Bearer stale", nil)
	}
	if rr := unlock(h, otherPeer, consoleHost, testSecret); rr.Code != http.StatusOK {
		t.Fatalf("unlock after failed scrapes = %d, want 200", rr.Code)
	}
}

// Through the server as it runs, in both browser postures: a scrape from a name
// that is not local gets real metrics.
func TestMetricsTokenThroughTheServer(t *testing.T) {
	for _, browser := range []bool{false, true} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		s := NewServer(slog.New(slog.NewTextHandler(io.Discard, nil)), New("test", ""), addr)
		s.SetConsoleSecret(testSecret)
		s.SetMetricsToken(testMetricsToken)
		if browser {
			s.AllowBrowser()
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = s.Run(ctx) }()
		var url string
		select {
		case url = <-s.Ready():
		case <-time.After(5 * time.Second):
			t.Fatal("the server never came up")
		}
		for auth, want := range map[string]int{"": 401, "Bearer " + testMetricsToken: 200} {
			req, _ := http.NewRequest("GET", url+"/metrics", nil)
			req.Host = consoleHost // what makes the visitor remote, even from here
			req.Header.Set("User-Agent", "Prometheus/2.0")
			req.Header.Set("Authorization", auth)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != want || (want == 200) != strings.Contains(string(body), "calabi_client_build_info") {
				t.Errorf("browser=%v auth=%q: %d %.80q, want %d", browser, auth, resp.StatusCode, body, want)
			}
		}
		cancel()
		<-done
	}
}
