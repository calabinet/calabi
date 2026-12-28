package status

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
)

// metricsToken is the read-only credential for /metrics (see consoleGuard).
type metricsToken struct {
	digest [32]byte // SHA-256 of the token: what is compared, in constant time
}

// SetMetricsToken lets a request from another machine read /metrics when it
// carries "Authorization: Bearer <token>". It opens no other path and starts no
// console session. Call before Run(). Empty turns it off.
func (s *Server) SetMetricsToken(token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		s.metricsToken = nil
		return
	}
	s.metricsToken = &metricsToken{digest: sha256.Sum256([]byte(token))}
}

// allows reports whether r may be served on the strength of the token alone.
// False on nil.
func (t *metricsToken) allows(r *http.Request) bool {
	if t == nil || r.URL.Path != "/metrics" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return false
	}
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	got := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return subtle.ConstantTimeCompare(got[:], t.digest[:]) == 1
}
