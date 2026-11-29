package mesh

import (
	"net/netip"
	"testing"

	"github.com/calabinet/calabi/pkg/mesh-proto/stun"
)

func TestDiscoSealOpenRoundTrip(t *testing.T) {
	a, _ := GenerateDiscoKey() // pinger
	b, _ := GenerateDiscoKey() // ponger

	tx, err := newDiscoTxID()
	if err != nil {
		t.Fatal(err)
	}
	cases := []discoMessage{
		{Type: discoPing, Tx: tx},
		{Type: discoPong, Tx: tx, Src: netip.MustParseAddrPort("203.0.113.7:41641")},
		{Type: discoPong, Tx: tx, Src: netip.MustParseAddrPort("[2001:db8::5]:51820")},
		{Type: discoPong, Tx: tx}, // pong without an observed source
	}
	for _, m := range cases {
		// a -> b
		pkt, err := sealDisco(a, b.Public(), m)
		if err != nil {
			t.Fatalf("seal %v: %v", m.Type, err)
		}
		if !isDisco(pkt) {
			t.Fatalf("%v: sealed packet not recognized as DISCO", m.Type)
		}
		sender, got, ok := openDisco(b, pkt)
		if !ok {
			t.Fatalf("%v: open failed", m.Type)
		}
		if sender != a.Public() {
			t.Fatalf("%v: sender = %s, want %s", m.Type, sender, a.Public())
		}
		if got.Type != m.Type || got.Tx != m.Tx || got.Src != m.Src {
			t.Fatalf("%v: round-trip mismatch got %+v want %+v", m.Type, got, m)
		}
	}
}

// A datagram sealed to peer b must not open for a third party c (box
// authentication binds it to the intended recipient).
func TestDiscoWrongRecipient(t *testing.T) {
	a, _ := GenerateDiscoKey()
	b, _ := GenerateDiscoKey()
	c, _ := GenerateDiscoKey()
	tx, _ := newDiscoTxID()
	pkt, _ := sealDisco(a, b.Public(), discoMessage{Type: discoPing, Tx: tx})
	if _, _, ok := openDisco(c, pkt); ok {
		t.Fatal("a packet sealed to b must not open for c")
	}
}

// Any tamper past the header fails the box's authentication.
func TestDiscoTamperDetected(t *testing.T) {
	a, _ := GenerateDiscoKey()
	b, _ := GenerateDiscoKey()
	tx, _ := newDiscoTxID()
	pkt, _ := sealDisco(a, b.Public(), discoMessage{Type: discoPing, Tx: tx})
	pkt[len(pkt)-1] ^= 0x01 // flip a ciphertext bit
	if _, _, ok := openDisco(b, pkt); ok {
		t.Fatal("tampered DISCO packet must not open")
	}
}

func TestIsDiscoRejectsOthers(t *testing.T) {
	if isDisco(nil) || isDisco(make([]byte, discoHeaderLen-1)) {
		t.Fatal("short buffers must not read as DISCO")
	}
	// A STUN datagram must not be mistaken for DISCO (the read loop checks STUN
	// first, but the magics must be disjoint regardless).
	tx, _ := stun.NewTxID()
	if isDisco(stun.BindingRequest(tx)) {
		t.Fatal("a STUN datagram must not read as DISCO")
	}
	if stun.IsSTUN(func() []byte {
		a, _ := GenerateDiscoKey()
		b, _ := GenerateDiscoKey()
		dtx, _ := newDiscoTxID()
		p, _ := sealDisco(a, b.Public(), discoMessage{Type: discoPing, Tx: dtx})
		return p
	}()) {
		t.Fatal("a DISCO datagram must not read as STUN")
	}
}

func TestDiscoCallMeMaybeRoundTripAndValidation(t *testing.T) {
	a, _ := GenerateDiscoKey()
	b, _ := GenerateDiscoKey()

	eps := []netip.AddrPort{
		netip.MustParseAddrPort("203.0.113.7:41641"),
		netip.MustParseAddrPort("[2001:db8::5]:51820"),
		netip.MustParseAddrPort("203.0.113.7:41641"), // duplicate should be deduped
		netip.MustParseAddrPort("192.168.1.9:0"),     // port 0 dropped
	}
	pkt, err := sealDisco(a, b.Public(), discoMessage{Type: discoCallMeMaybe, Endpoints: eps})
	if err != nil {
		t.Fatalf("seal CallMeMaybe: %v", err)
	}
	if !isDisco(pkt) || looksLikeWireGuard(pkt) {
		t.Fatal("CallMeMaybe magic must match DISCO and never WireGuard")
	}
	sender, got, ok := openDisco(b, pkt)
	if !ok || sender != a.Public() || got.Type != discoCallMeMaybe {
		t.Fatalf("open CallMeMaybe: ok=%v sender=%v type=%v", ok, sender, got.Type)
	}
	if len(got.Endpoints) != 2 || got.Endpoints[0] != eps[0] || got.Endpoints[1] != eps[1] {
		t.Fatalf("decoded endpoints = %v, want [%v %v]", got.Endpoints, eps[0], eps[1])
	}

	// Empty endpoint list is valid (receiver probes existing NetMap endpoints).
	emptyPkt, err := sealDisco(a, b.Public(), discoMessage{Type: discoCallMeMaybe})
	if err != nil {
		t.Fatalf("seal empty CallMeMaybe: %v", err)
	}
	_, emptyGot, ok := openDisco(b, emptyPkt)
	if !ok || emptyGot.Type != discoCallMeMaybe || len(emptyGot.Endpoints) != 0 {
		t.Fatalf("open empty CallMeMaybe: ok=%v got=%+v", ok, emptyGot)
	}

	// Over-limit endpoint list is capped cleanly on encode.
	var many []netip.AddrPort
	for i := 1; i <= callMeMaybeMaxEndpoints+8; i++ {
		many = append(many, netip.MustParseAddrPort("203.0.113.7:"+string(rune('0'))))
		many[len(many)-1] = netip.AddrPortFrom(netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}), uint16(40000+i))
	}
	capPkt, err := sealDisco(a, b.Public(), discoMessage{Type: discoCallMeMaybe, Endpoints: many})
	if err != nil {
		t.Fatalf("seal capped CallMeMaybe: %v", err)
	}
	_, capGot, ok := openDisco(b, capPkt)
	if !ok || len(capGot.Endpoints) != callMeMaybeMaxEndpoints {
		t.Fatalf("capped CallMeMaybe len = %d, want %d", len(capGot.Endpoints), callMeMaybeMaxEndpoints)
	}

	// Malformed plaintexts must be rejected.
	badCases := [][]byte{
		{byte(discoCallMeMaybe)},                                   // missing count
		{byte(discoCallMeMaybe), callMeMaybeMaxEndpoints + 1},      // count exceeds max
		{byte(discoCallMeMaybe), 1, 4, 1, 2, 3},                    // truncated IPv4
		{byte(discoCallMeMaybe), 1, 9, 1, 2, 3, 4, 0, 1},           // invalid family
		{byte(discoCallMeMaybe), 0, 0xff},                          // trailing garbage
		{byte(discoCallMeMaybe), 1, 4, 203, 0, 113, 1, 0x00, 0x00}, // port 0
	}
	for i, raw := range badCases {
		if _, ok := decodeDiscoMessage(raw); ok {
			t.Fatalf("malformed case %d unexpectedly decoded", i)
		}
	}
}
