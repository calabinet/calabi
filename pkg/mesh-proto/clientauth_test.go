package meshproto

import (
	"crypto/rand"
	"errors"
	"testing"

	"golang.org/x/crypto/nacl/box"
)

func TestClientAccessProofRoundTrip(t *testing.T) {
	ch, ephPriv, err := NewClientAccessChallenge()
	if err != nil {
		t.Fatal(err)
	}
	wire, err := ParseClientAccessChallenge(ch.Encode())
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nodePub := NodeKey(*pub)
	proof := SealClientAccessProof(wire, nodePub, *priv)
	if err := OpenClientAccessProof(ch, ephPriv, nodePub, proof); err != nil {
		t.Fatalf("valid proof rejected: %v", err)
	}
}

func TestClientAccessProofRejectsWrongKeyAndCrossProtocol(t *testing.T) {
	ch, ephPriv, err := NewClientAccessChallenge()
	if err != nil {
		t.Fatal(err)
	}
	victimPub, _, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, malloryPriv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	victim := NodeKey(*victimPub)
	if err := OpenClientAccessProof(ch, ephPriv, victim, SealClientAccessProof(ch, victim, *malloryPriv)); !errors.Is(err, ErrClientAccessProof) {
		t.Fatalf("wrong private key: got %v, want ErrClientAccessProof", err)
	}

	// Cross-protocol: edge proof using the same ephemeral key and nonce must fail.
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nodePub := NodeKey(*pub)
	edgeCh := EdgeChallenge{EphPub: ch.EphPub, Nonce: ch.Nonce}
	if err := OpenClientAccessProof(ch, ephPriv, nodePub, SealEdgeProof(edgeCh, nodePub, *priv)); !errors.Is(err, ErrClientAccessProof) {
		t.Fatalf("edge proof accepted as client access proof: %v", err)
	}

	ch2, ephPriv2, err := NewClientAccessChallenge()
	if err != nil {
		t.Fatal(err)
	}
	if err := OpenClientAccessProof(ch2, ephPriv2, nodePub, SealClientAccessProof(ch, nodePub, *priv)); !errors.Is(err, ErrClientAccessProof) {
		t.Fatalf("replayed proof across challenges accepted: %v", err)
	}
}
