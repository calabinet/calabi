package policy

import "testing"

// A login that is asked for and cannot be performed is not "no login": the
// listeners refuse visitors on LoginUnavailable, and HasOAuth is false there.
func TestLoginUnavailable(t *testing.T) {
	const good = `"provider":"github","client_id":"id","client_secret":"s"`
	for name, tc := range map[string]struct {
		cfg         string
		unavailable bool
		required    bool
	}{
		"nothing configured":     {`{"security":{}}`, false, false},
		"empty oauth block":      {`{"security":{"oauth":{}}}`, false, false},
		"provider switched off":  {`{"security":{"oauth":{"provider":"","client_id":"id"}}}`, false, false},
		"only a rate limit":      {`{"security":{"rate_limit":{"per_minute":60}}}`, false, false},
		"working login":          {`{"security":{"oauth":{` + good + `}}}`, false, true},
		"basic auth":             {`{"security":{"basic_auth":{"users":[{"user":"a","hash":"h"}]}}}`, false, true},
		"unknown provider":       {`{"security":{"oauth":{"provider":"nope","client_id":"id","client_secret":"s"}}}`, true, true},
		"no secret":              {`{"security":{"oauth":{"provider":"github","client_id":"id"}}}`, true, true},
		"no client id":           {`{"security":{"oauth":{"provider":"github","client_secret":"s"}}}`, true, true},
		"org login, no secret":   {refCfg, true, true},
		"org login, nothing set": {`{"security":{"oauth":{"from_policy":"gone"}}}`, true, true},
		"wrong type in oauth":    {`{"security":{"oauth":{"provider":7}}}`, true, true},
		"wrong type elsewhere":   {`{"security":{"rate_limit":{"per_minute":"60"},"oauth":{` + good + `}}}`, true, true},
		"wrong type, no oauth":   {`{"security":{"rate_limit":{"per_minute":"60"}}}`, false, false},
	} {
		p, err := Parse(tc.cfg)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if p.LoginUnavailable() != tc.unavailable || p.RequiresVisitorAuth() != tc.required {
			t.Errorf("%s: unavailable=%v required=%v, want %v %v", name,
				p.LoginUnavailable(), p.RequiresVisitorAuth(), tc.unavailable, tc.required)
		}
		if tc.unavailable && p.HasOAuth() {
			t.Errorf("%s: HasOAuth is true for a login that cannot be performed", name)
		}
	}
	if !Unavailable().LoginUnavailable() {
		t.Error("Unavailable() does not refuse visitors")
	}
	p, _ := Parse(refCfg)
	if err := p.ResolveOAuthSecret("s"); err != nil || p.LoginUnavailable() || !p.HasOAuth() {
		t.Errorf("a resolved org login is still unavailable (err %v)", err)
	}
}
