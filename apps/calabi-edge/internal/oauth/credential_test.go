package oauth

import (
	"testing"
	"time"
)

func TestCredentialIsolation(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct{ emails, domains []string }{{}, {[]string{"a@example.org"}, nil}, {nil, []string{"example.org"}}, {[]string{"a@example.org"}, []string{"example.org"}}} {
		cfg, _ := New("google", "id", "secret", tc.emails, tc.domains)
		c := cfg.forHost("one.test")
		session := c.issueSessionCookie("a@example.org", now)
		state := c.issueState("/dashboard", now)
		header := func(value string) string { return cookieName + "=" + value }
		if !c.validSession(header(session), now) || c.validSession(header(state), now) || cfg.forHost("two.test").validSession(header(session), now) {
			t.Fatal("session isolation")
		}
		if _, ok := c.verifyState(session, now); ok {
			t.Fatal("session accepted for callback")
		}
		if _, ok := cfg.forHost("two.test").verifyState(state, now); ok {
			t.Fatal("foreign callback")
		}
		if c.emailAllowed("invalid") || c.validSession(header(signToken(c.cookieKey, "a@example.org|4102444800")), now) {
			t.Fatal("invalid identity or untyped token")
		}
	}
}
