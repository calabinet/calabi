package oauth

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type fakeProvider bool

func (verified fakeProvider) RoundTrip(r *http.Request) (*http.Response, error) {
	body := "{\"access_token\":\"fake\"}"
	if r.Method == "GET" {
		body = fmt.Sprintf("{\"email\":\"a@example.org\",\"email_verified\":%t}", verified)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestProviderCallbackRequiresVerifiedIdentity(t *testing.T) {
	saved := sharedClient
	defer func() { sharedClient = saved }()
	c, _ := New("google", "id", "test", nil, []string{"example.org"})
	now := time.Now()
	for _, verified := range []bool{false, true} {
		sharedClient = &http.Client{Transport: fakeProvider(verified)}
		for _, tls := range []bool{false, true} {
			var out bytes.Buffer
			state := c.forHost("app.test").issueState("/dashboard", now)
			c.Handle(&out, RequestInfo{Host: "app.test", HTTPS: tls, Path: CallbackPath + "?code=test&state=" + state}, now)
			_, cookie, ok := strings.Cut(out.String(), "Set-Cookie: ")
			if ok != verified {
				t.Fatal("wrong verification outcome", verified)
			}
			if ok {
				cookie, _, _ = strings.Cut(cookie, ";")
				if c.Handle(io.Discard, RequestInfo{Host: "app.test", HTTPS: tls, Path: "/dashboard", Cookie: cookie}, now) != Allow {
					t.Fatal("verified identity denied")
				}
			}
		}
	}
}
