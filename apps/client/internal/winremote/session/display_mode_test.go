package session

import (
	"encoding/json"
	"log/slog"
	"testing"
)

func TestPhysicalDisplayRequests(t *testing.T) {
	link := newFakeAgentLink()
	r := &run{link: link, displayIDs: map[uint32]bool{1: true}, m: &Manager{d: Deps{Logger: slog.Default()}}}
	ask := func(id, w, h, scale int) {
		p, _ := json.Marshal(map[string]int{"id": id, "w": w, "h": h, "scale": scale})
		if reason := r.fromController(Frame{Type: TypeDisplayMode, Payload: p}); reason != "" {
			t.Fatalf("ended: %s", reason)
		}
	}
	count := func() int { return len(link.out) }

	for _, bad := range [][4]int{{2, 1920, 1080, 0}, {1, 1920, 0, 0}, {1, 20000, 1080, 0}, {1, 1920, 1080, 90}, {1, 0, 0, 501}} {
		ask(bad[0], bad[1], bad[2], bad[3])
	}
	if count() != 0 || r.mode != nil {
		t.Fatalf("invalid requests were forwarded: %d", count())
	}
	ask(1, 0, 0, 150)
	ask(1, 1920, 1080, 150)
	if count() != 2 || r.mode == nil {
		t.Fatalf("sent %d, mode %s", count(), r.mode)
	}
	// Putting the screen back is forwarded, and not repeated to a new agent.
	ask(1, 0, 0, 0)
	if count() != 3 || r.mode != nil {
		t.Fatalf("sent %d, mode %s", count(), r.mode)
	}
}
