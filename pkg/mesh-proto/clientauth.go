package meshproto

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"

	"golang.org/x/crypto/nacl/box"
)

// Client access key enrollment proof: a device proves to identity-svc that it
// holds the private key for the WireGuard node key it asks to bind during
// platform client registration.
//
//	server -> device:  challenge  ephPub || nonce
//	device -> server:  proof      box(magic || node key || ephPub)
//
// Uses its own magic ("calaC1") distinct from edge ("calaE1"), register
// ("calaR1"), and DERP auth so a challenge from one protocol cannot be
// replayed against another.
var clientAccessProofMagic = [6]byte{'c', 'a', 'l', 'a', 'C', '1'}

const (
	// ClientAccessChallengeLen is the encoded challenge length.
	ClientAccessChallengeLen = KeyLen + DERPAuthNonceLen
	// clientAccessProofPlaintextLen is magic + claimed key + ephemeral key.
	clientAccessProofPlaintextLen = 6 + KeyLen + KeyLen
	// ClientAccessProofLen is the length of a sealed client-access proof.
	ClientAccessProofLen = clientAccessProofPlaintextLen + box.Overhead
)

// ErrClientAccessProof is returned when an enrollment proof does not open or
// does not match the expected challenge and claimed public key.
var ErrClientAccessProof = errors.New("meshproto: client access proof rejected")

// ClientAccessChallenge is the server's one-shot challenge for binding a
// device's platform access public key.
type ClientAccessChallenge struct {
	EphPub [KeyLen]byte
	Nonce  [DERPAuthNonceLen]byte
}

// NewClientAccessChallenge generates a fresh ephemeral keypair and nonce.
func NewClientAccessChallenge() (ch ClientAccessChallenge, ephPriv [KeyLen]byte, err error) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return ch, ephPriv, fmt.Errorf("meshproto: generate client access challenge key: %w", err)
	}
	if _, err := rand.Read(ch.Nonce[:]); err != nil {
		return ch, ephPriv, fmt.Errorf("meshproto: generate client access challenge nonce: %w", err)
	}
	ch.EphPub = *pub
	return ch, *priv, nil
}

// Encode renders the challenge for transport.
func (c ClientAccessChallenge) Encode() []byte {
	out := make([]byte, 0, ClientAccessChallengeLen)
	out = append(out, c.EphPub[:]...)
	out = append(out, c.Nonce[:]...)
	return out
}

// ParseClientAccessChallenge decodes an encoded challenge.
func ParseClientAccessChallenge(b []byte) (ClientAccessChallenge, error) {
	var c ClientAccessChallenge
	if len(b) != ClientAccessChallengeLen {
		return c, fmt.Errorf("meshproto: client access challenge length %d, want %d", len(b), ClientAccessChallengeLen)
	}
	copy(c.EphPub[:], b[:KeyLen])
	copy(c.Nonce[:], b[KeyLen:])
	return c, nil
}

func clientAccessProofPlaintext(self NodeKey, ephPub [KeyLen]byte) []byte {
	out := make([]byte, 0, clientAccessProofPlaintextLen)
	out = append(out, clientAccessProofMagic[:]...)
	out = append(out, self[:]...)
	out = append(out, ephPub[:]...)
	return out
}

// SealClientAccessProof answers a challenge using the device's node private key.
func SealClientAccessProof(ch ClientAccessChallenge, self NodeKey, priv [KeyLen]byte) []byte {
	return box.Seal(nil, clientAccessProofPlaintext(self, ch.EphPub), &ch.Nonce, &ch.EphPub, &priv)
}

// OpenClientAccessProof verifies that the caller holds the private key for
// claimed against the issued challenge.
func OpenClientAccessProof(ch ClientAccessChallenge, ephPriv [KeyLen]byte, claimed NodeKey, proof []byte) error {
	if len(proof) != ClientAccessProofLen {
		return fmt.Errorf("%w: proof length %d, want %d", ErrClientAccessProof, len(proof), ClientAccessProofLen)
	}
	pub := [KeyLen]byte(claimed)
	opened, ok := box.Open(nil, proof, &ch.Nonce, &pub, &ephPriv)
	if !ok {
		return ErrClientAccessProof
	}
	if !bytes.Equal(opened, clientAccessProofPlaintext(claimed, ch.EphPub)) {
		return fmt.Errorf("%w: proof plaintext mismatch", ErrClientAccessProof)
	}
	return nil
}
