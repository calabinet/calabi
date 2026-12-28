package session

import (
	"testing"

	"github.com/calabinet/calabi/apps/client/internal/remote/video"
)

func TestRestartedAgentGetsCurrentPreferences(t *testing.T) {
	// Negotiated before the controller said anything: the default 2560 edge at 60 fps.
	r := &run{negotiatedChoiceW: 3840, negotiatedChoiceH: 2160, negotiatedCapFPS: 120, displayW: 3840, displayH: 2160}
	sel := video.Select{MaxEdge: 2560, FPS: 60, Bitrate: 1_000_000}

	r.applyCurrentPreferences(&sel)
	if sel.MaxEdge != 2560 || sel.FPS != 60 {
		t.Fatalf("nothing asked for, selection changed: %+v", sel)
	}

	r.config = []byte(`{"max_edge":3840,"fps":120}`)
	r.curBitrate = 9_000_000
	r.applyCurrentPreferences(&sel)
	if sel.MaxEdge != 3840 || sel.FPS != 120 || sel.Bitrate != 9_000_000 {
		t.Fatalf("selection = %+v", sel)
	}
	if r.negotiatedMaxEdge != 3840 {
		t.Fatalf("negotiatedMaxEdge = %d", r.negotiatedMaxEdge)
	}
}
