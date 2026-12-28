package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/mesh"
	"github.com/calabinet/calabi/apps/client/internal/status"
	proto "github.com/calabinet/calabi/pkg/protocol"
)

// An address that goes to another device costs that tunnel and no other, and
// the tunnel comes back by itself when the address does.
func TestATakenAddressEndsOneTunnelAndIsAskedForAgain(t *testing.T) {
	first, most := tunnelRetryFirst, tunnelRetryMax
	tunnelRetryFirst, tunnelRetryMax = 50*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { tunnelRetryFirst, tunnelRetryMax = first, most })

	isolateDataDir(t)
	t.Setenv("CALABI_MODE", clientModeStandalone)
	coord := startFakeSHCoord(t, true)
	e := startFakeGrantEdge(t, coord.grantPub())
	coord.setEdge(e.addr, e.pin)
	key := joinedDevice(t, coord)
	_, oe, err := signInOneShot(t)
	if err != nil {
		t.Fatal(err)
	}
	// A one-shot command would not notice, and must not say that it does.
	if e.mu.Lock(); slices.Contains(e.features, proto.FeatureServerClose) {
		t.Error("a one-shot command says it takes CLOSE_PROXY")
	}
	e.mu.Unlock()

	logger := quietTestLogger()
	sv := newLocalSupervisor(logger, localConfig{}, filepath.Join(t.TempDir(), "t.yaml"), planTunnels(logger, []localTunnelConfig{
		{Name: "a", Type: "http", Local: "8080", Domain: "a.example.com"},
		{Name: "b", Type: "http", Local: "8081", Domain: "b.example.com"},
	}))
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = runLocalSession(ctx, logger, sv, oe.read, func() (mesh.PrivateKey, error) { return key, nil },
			status.New("test", ""), newDaemonInspector())
	}()
	t.Cleanup(func() { cancel(); <-ended })
	up := func(want ...bool) func() bool {
		return func() bool {
			for i, tn := range sv.Tunnels() {
				if (tn.EdgeNodeID != 0) != want[i] {
					return false
				}
			}
			return true
		}
	}
	waitFor(t, "both tunnels", 10*time.Second, up(true, true))
	sessions := e.sessions()
	e.setTaken("a.example.com", true)
	waitFor(t, "only the taken one to go down", 5*time.Second, up(false, true))
	e.mu.Lock()
	asked := e.asked
	e.mu.Unlock()
	waitFor(t, "it to be asked for again", 5*time.Second, func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.asked >= asked+2
	})
	e.setTaken("a.example.com", false)
	waitFor(t, "it to come back", 5*time.Second, up(true, true))
	if e.sessions() != sessions {
		t.Fatal("the session was not kept")
	}
	e.mu.Lock()
	asked = e.asked
	e.mu.Unlock()
	time.Sleep(500 * time.Millisecond)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.asked != asked {
		t.Fatal("asks for tunnels that are up")
	}
}

func TestTakenAddressIsSaidInASentence(t *testing.T) {
	msg, _ := registerRefusal(proto.NewError(proto.CodeAddressTaken, "k", "m"))
	if !strings.Contains(msg, "another device") {
		t.Fatal(msg)
	}
	if msg, _ := registerRefusal(errors.New("x")); msg != "" {
		t.Fatal(msg)
	}
}
