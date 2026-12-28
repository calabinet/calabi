package meshproto

import (
	"crypto/ed25519"
	"testing"
	"time"
)

// Whether domain ownership is enforced is signed into a publishing grant, and
// changes nothing else about it. A relay grant has no such thing.
func TestPublishGrantDomainsRequired(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, required := range []bool{false, true} {
		in := RelayGrant{Node: NodeKey{1}, Meshnet: 7, Scope: RelayScopeSelfHosted, Expiry: now.Add(time.Minute), DomainsRequired: required}
		blob, err := SignPublishGrant(priv, in)
		if err != nil {
			t.Fatal(err)
		}
		g, err := VerifyPublishGrant(pub, blob, now)
		if err != nil || g.DomainsRequired != required || g.Scope != RelayScopeSelfHosted || g.Node != in.Node || g.Meshnet != 7 {
			t.Fatalf("required=%v: %+v, %v", required, g, err)
		}
		if _, err := VerifyRelayGrant(pub, blob, now); err == nil {
			t.Fatal("a relay took a publishing grant")
		}
		blob[7+KeyLen+8] ^= publishDomainsRequired
		if _, err := VerifyPublishGrant(pub, blob, now); err == nil {
			t.Fatal("the flag can be changed without the key")
		}
		relay, err := SignRelayGrant(priv, in)
		if err != nil {
			t.Fatal(err)
		}
		if g, err := VerifyRelayGrant(pub, relay, now); err != nil || g.DomainsRequired {
			t.Fatalf("relay grant: %+v, %v", g, err)
		}
	}
}
