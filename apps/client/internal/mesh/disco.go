package mesh

import (
	"crypto/rand"
	"encoding/binary"
	"net/netip"

	"golang.org/x/crypto/nacl/box"

	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// DISCO is the peer-to-peer NAT-traversal protocol: short ping/pong
// probes a node sends over its direct-path UDP socket to find out which of a
// peer's candidate endpoints actually reach it. It is SEPARATE from WireGuard —
// it authenticates with the node's disco key (not the traffic key), so path
// discovery can't be used to forge or read data-plane traffic.
//
// Wire layout of a DISCO datagram (so the shared socket's read loop can tell it
// apart from STUN and WireGuard):
//
//	[6]  discoMagic
//	[32] sender disco public key   (lets the receiver pick the box key)
//	[24] nonce
//	[..] NaCl box(plaintext) sealed to (sender disco priv, receiver disco pub)
//
// The sealed plaintext is a discoMessage. The box gives confidentiality + sender
// authentication + tamper detection in one step.
var discoMagic = [6]byte{'c', 'a', 'l', 'a', 'D', '1'}

const (
	discoNonceLen  = 24
	discoHeaderLen = 6 + meshproto.KeyLen + discoNonceLen // magic + sender pub + nonce
)

type discoMsgType byte

const (
	discoPing        discoMsgType = 1
	discoPong        discoMsgType = 2
	discoCallMeMaybe discoMsgType = 3
	discoRDPQuery    discoMsgType = 4
	discoRDPReply    discoMsgType = 5

	// callMeMaybeMaxEndpoints bounds the endpoint list carried in a relay-borne
	// CallMeMaybe frame so the control datagram always stays small (<400 bytes).
	callMeMaybeMaxEndpoints = 16
)

// discoTxID ties a pong to its ping.
type discoTxID [12]byte

func newDiscoTxID() (discoTxID, error) {
	var t discoTxID
	_, err := rand.Read(t[:])
	return t, err
}

// discoMessage carries path discovery or an on-demand RDP switch check.
// Src is set only on a pong: the address the ponger saw the ping arrive from,
// so the pinger learns which candidate endpoint reached the peer (and its
// per-peer reflexive address). Endpoints is set only on CallMeMaybe: the
// sender's current candidate endpoints (public reflexive first) so both sides
// can align their UDP hole-punching window over the relay.
type discoMessage struct {
	Type       discoMsgType
	Tx         discoTxID
	Src        netip.AddrPort
	Endpoints  []netip.AddrPort
	RDPPort    uint16
	RDPEnabled bool
}

func appendDiscoAddrPort(b []byte, ap netip.AddrPort) []byte {
	a := ap.Addr().Unmap()
	if a.Is4() {
		ip := a.As4()
		b = append(b, 4)
		b = append(b, ip[:]...)
	} else {
		ip := a.As16()
		b = append(b, 16)
		b = append(b, ip[:]...)
	}
	var port [2]byte
	binary.BigEndian.PutUint16(port[:], ap.Port())
	return append(b, port[:]...)
}

func decodeDiscoAddrPort(rest []byte) (netip.AddrPort, []byte, bool) {
	if len(rest) < 1 {
		return netip.AddrPort{}, nil, false
	}
	fam := rest[0]
	rest = rest[1:]
	var ipLen int
	switch fam {
	case 4:
		ipLen = 4
	case 16:
		ipLen = 16
	default:
		return netip.AddrPort{}, nil, false
	}
	if len(rest) < ipLen+2 {
		return netip.AddrPort{}, nil, false
	}
	var a netip.Addr
	if ipLen == 4 {
		var ip [4]byte
		copy(ip[:], rest[:4])
		a = netip.AddrFrom4(ip)
	} else {
		var ip [16]byte
		copy(ip[:], rest[:16])
		a = netip.AddrFrom16(ip)
	}
	port := binary.BigEndian.Uint16(rest[ipLen : ipLen+2])
	return netip.AddrPortFrom(a, port), rest[ipLen+2:], true
}

func encodeDiscoMessage(m discoMessage) []byte {
	if m.Type == discoCallMeMaybe {
		valid := make([]netip.AddrPort, 0, min(len(m.Endpoints), callMeMaybeMaxEndpoints))
		seen := make(map[netip.AddrPort]bool, min(len(m.Endpoints), callMeMaybeMaxEndpoints))
		for _, ep := range m.Endpoints {
			if !ep.IsValid() || ep.Port() == 0 {
				continue
			}
			ep = netip.AddrPortFrom(ep.Addr().Unmap(), ep.Port())
			if seen[ep] {
				continue
			}
			seen[ep] = true
			valid = append(valid, ep)
			if len(valid) == callMeMaybeMaxEndpoints {
				break
			}
		}
		b := make([]byte, 0, 2+len(valid)*19)
		b = append(b, byte(discoCallMeMaybe), byte(len(valid)))
		for _, ep := range valid {
			b = appendDiscoAddrPort(b, ep)
		}
		return b
	}
	b := make([]byte, 0, 1+12+19)
	b = append(b, byte(m.Type))
	b = append(b, m.Tx[:]...)
	if m.Type == discoRDPQuery || m.Type == discoRDPReply {
		b = binary.BigEndian.AppendUint16(b, m.RDPPort)
		if m.Type == discoRDPReply {
			if m.RDPEnabled {
				return append(b, 1)
			}
			return append(b, 0)
		}
		return b
	}
	if m.Type == discoPong && m.Src.IsValid() {
		b = appendDiscoAddrPort(b, m.Src)
	}
	return b
}

func decodeDiscoMessage(b []byte) (discoMessage, bool) {
	if len(b) < 2 {
		return discoMessage{}, false
	}
	m := discoMessage{Type: discoMsgType(b[0])}
	switch m.Type {
	case discoRDPQuery, discoRDPReply:
		if m.Type == discoRDPQuery && len(b) != 15 || m.Type == discoRDPReply && (len(b) != 16 || b[15] > 1) {
			return discoMessage{}, false
		}
		copy(m.Tx[:], b[1:13])
		m.RDPPort = binary.BigEndian.Uint16(b[13:15])
		m.RDPEnabled = m.Type == discoRDPReply && b[15] == 1
		return m, m.RDPPort != 0
	case discoPing:
		if len(b) < 13 {
			return discoMessage{}, false
		}
		copy(m.Tx[:], b[1:13])
		return m, true
	case discoPong:
		if len(b) < 13 {
			return discoMessage{}, false
		}
		copy(m.Tx[:], b[1:13])
		rest := b[13:]
		if len(rest) == 0 {
			return m, true // a pong may omit the observed source
		}
		ap, _, ok := decodeDiscoAddrPort(rest)
		if !ok {
			return discoMessage{}, false
		}
		m.Src = ap
		return m, true
	case discoCallMeMaybe:
		count := int(b[1])
		if count > callMeMaybeMaxEndpoints {
			return discoMessage{}, false
		}
		rest := b[2:]
		if count > 0 {
			m.Endpoints = make([]netip.AddrPort, 0, count)
		}
		for i := 0; i < count; i++ {
			ap, next, ok := decodeDiscoAddrPort(rest)
			if !ok || !ap.IsValid() || ap.Port() == 0 {
				return discoMessage{}, false
			}
			m.Endpoints = append(m.Endpoints, ap)
			rest = next
		}
		if len(rest) != 0 {
			return discoMessage{}, false
		}
		return m, true
	default:
		return discoMessage{}, false
	}
}

// isDisco reports whether pkt is a DISCO datagram (magic prefix + minimum
// length) — the read-loop demux uses it after ruling out STUN.
func isDisco(pkt []byte) bool {
	if len(pkt) < discoHeaderLen {
		return false
	}
	for i := range discoMagic {
		if pkt[i] != discoMagic[i] {
			return false
		}
	}
	return true
}

// sealDisco encodes and seals a DISCO message to peerPub. The result is a
// complete datagram ready to send over the direct-path socket.
func sealDisco(myPriv DiscoPrivateKey, peerPub meshproto.DiscoKey, m discoMessage) ([]byte, error) {
	var nonce [discoNonceLen]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	myPub := myPriv.Public()
	out := make([]byte, 0, discoHeaderLen+48)
	out = append(out, discoMagic[:]...)
	out = append(out, myPub[:]...)
	out = append(out, nonce[:]...)

	priv := [32]byte(myPriv)
	pub := [32]byte(peerPub)
	out = box.Seal(out, encodeDiscoMessage(m), &nonce, &pub, &priv)
	return out, nil
}

// openDisco verifies + decrypts a DISCO datagram addressed to us, returning the
// sender's disco public key and the message. ok=false for a non-DISCO packet, a
// box that fails authentication (wrong sender/recipient or tampered), or a
// malformed plaintext.
func openDisco(myPriv DiscoPrivateKey, pkt []byte) (meshproto.DiscoKey, discoMessage, bool) {
	if !isDisco(pkt) {
		return meshproto.DiscoKey{}, discoMessage{}, false
	}
	var sender meshproto.DiscoKey
	copy(sender[:], pkt[6:6+meshproto.KeyLen])
	var nonce [discoNonceLen]byte
	copy(nonce[:], pkt[6+meshproto.KeyLen:discoHeaderLen])

	priv := [32]byte(myPriv)
	pub := [32]byte(sender)
	plain, ok := box.Open(nil, pkt[discoHeaderLen:], &nonce, &pub, &priv)
	if !ok {
		return meshproto.DiscoKey{}, discoMessage{}, false
	}
	m, ok := decodeDiscoMessage(plain)
	if !ok {
		return meshproto.DiscoKey{}, discoMessage{}, false
	}
	return sender, m, true
}
