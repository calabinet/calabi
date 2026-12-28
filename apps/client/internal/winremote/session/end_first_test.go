package session

import (
	"net"
	"testing"
)

// closeWatcher records what was already queued for the controller when the agent is closed.
type closeWatcher struct {
	AgentLink
	queued func() []byte
	atExit []byte
}

func (w *closeWatcher) Close() error {
	w.atExit = w.queued()
	return w.AgentLink.Close()
}

func TestEndIsSentBeforeTheAgentCloses(t *testing.T) {
	conn, peer := net.Pipe()
	defer peer.Close()
	out := newOutQueue(8)
	out.push(Frame{Type: TypeVideoV2}, true)
	out.push(Frame{Type: TypeAudio}, true)
	link := &closeWatcher{AgentLink: newFakeAgentLink(), queued: func() []byte {
		out.mu.Lock()
		defer out.mu.Unlock()
		var types []byte
		for _, f := range out.frames {
			types = append(types, f.Type)
		}
		return types
	}}
	r := run{m: NewManager(Deps{Locker: loggedOutLocker{}}), conn: conn, link: link, privacy: true, out: out}
	r.finish("controller closed session")
	if len(link.atExit) != 1 || link.atExit[0] != TypeEnd {
		t.Fatalf("queued when the agent closed: %v", link.atExit)
	}
}
