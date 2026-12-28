package mobile

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMemoryBudget(t *testing.T) {
	cases := []struct {
		name      string
		goos      string
		cfg       config
		wantLimit int64
		wantGC    int
	}{
		{
			name:      "ios extension defaults",
			goos:      "ios",
			cfg:       config{ExtensionOnly: true},
			wantLimit: iosExtensionMemoryLimitMiB << 20,
			wantGC:    iosExtensionGCPercent,
		},
		{
			name:      "ios extension explicit limit",
			goos:      "ios",
			cfg:       config{ExtensionOnly: true, MemoryLimitMiB: 24},
			wantLimit: 24 << 20,
			wantGC:    iosExtensionGCPercent,
		},
		{
			name:      "ios main app untouched by default",
			goos:      "ios",
			cfg:       config{},
			wantLimit: 0,
			wantGC:    0,
		},
		{
			name:      "android untouched by default",
			goos:      "android",
			cfg:       config{ExtensionOnly: true},
			wantLimit: 0,
			wantGC:    0,
		},
		{
			name:      "explicit limit on any platform",
			goos:      "android",
			cfg:       config{MemoryLimitMiB: 64},
			wantLimit: 64 << 20,
			wantGC:    0,
		},
		{
			name:      "negative limit ignored",
			goos:      "darwin",
			cfg:       config{MemoryLimitMiB: -10},
			wantLimit: 0,
			wantGC:    0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotLimit, gotGC := memoryBudget(tc.goos, tc.cfg)
			if gotLimit != tc.wantLimit || gotGC != tc.wantGC {
				t.Fatalf("memoryBudget(%q, %+v) = (%d, %d), want (%d, %d)",
					tc.goos, tc.cfg, gotLimit, gotGC, tc.wantLimit, tc.wantGC)
			}
		})
	}
}

func TestExtensionOnlySkipsCatalogAndShrinksLogRing(t *testing.T) {
	bff := &fakeBFF{}
	catalogHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/clients/register" {
			catalogHits++
			_, _ = w.Write([]byte(`{"device_id":42}`))
			return
		}
		bff.ServeHTTP(w, r)
	}))
	defer srv.Close()

	appCore := newTestCoreAt(t, srv.URL, &fakePlatform{})
	signIn(t, appCore)
	if catalogHits != 1 {
		t.Fatalf("main app sign-in catalog hits = %d, want 1", catalogHits)
	}
	if len(appCore.logs.lines) != defaultLogRingSize {
		t.Fatalf("main app log ring size = %d, want %d", len(appCore.logs.lines), defaultLogRingSize)
	}

	extCfg := appCore.cfg
	extCfg.ExtensionOnly = true
	raw, err := json.Marshal(extCfg)
	if err != nil {
		t.Fatal(err)
	}
	extCore, err := New(string(raw), &fakePlatform{})
	if err != nil {
		t.Fatal(err)
	}
	if catalogHits != 1 {
		t.Fatalf("extension startup unexpectedly reported catalog (hits = %d)", catalogHits)
	}
	if len(extCore.logs.lines) != extensionLogRingSize {
		t.Fatalf("extension log ring size = %d, want %d", len(extCore.logs.lines), extensionLogRingSize)
	}
}
