package config

import (
	"strings"
	"testing"
)

// A self-hosted edge without a domain must start: the mesh and TCP/UDP endpoints
// need none. It used to exit over the HTTPS port it has no certificate for.
func TestStandaloneWithoutDomainTurnsHTTPSOff(t *testing.T) {
	const key = "coord_pubkey: \"xMqLvONWcTdghKQ4cwvVQ81FuXDj/0npFphl4BujbdA=\"\npublic: {host: server.example.com}\n"
	cases := []struct {
		name, body string
		wantPort   int
		wantWarn   bool
	}{
		{"no domain", "mode: standalone\nrole: both\n" + key + "tunnel: {base_domain: \"\", https_port: 443}\nmesh: {label: a}\n", 0, true},
		{"domain", "mode: standalone\nrole: both\n" + key + "tunnel: {base_domain: ep.example.com, https_port: 443}\nmesh: {label: a}\n", 443, false},
		{"already off", "mode: standalone\nrole: both\n" + key + "tunnel: {base_domain: \"\", https_port: 0}\nmesh: {label: a}\n", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, notes, err := LoadEffective(writeTemp(t, tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Tunnel.HTTPSPort != tc.wantPort {
				t.Errorf("https_port = %d, want %d", cfg.Tunnel.HTTPSPort, tc.wantPort)
			}
			if got := strings.Contains(strings.Join(notes.Warnings, "\n"), "no tunnel.base_domain"); got != tc.wantWarn {
				t.Errorf("warned = %v, want %v: %q", got, tc.wantWarn, notes.Warnings)
			}
		})
	}

	// A platform edge in the same state is misconfigured; it keeps its port and
	// main refuses to start it.
	platform := Config{Tunnel: TunnelService{HTTPSPort: 443}}
	if w := platform.dropHTTPSWithoutDomain(); w != "" || platform.Tunnel.HTTPSPort != 443 {
		t.Errorf("platform edge: port %d, warning %q", platform.Tunnel.HTTPSPort, w)
	}
}
