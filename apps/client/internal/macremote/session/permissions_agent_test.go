package session

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/macremote"
)

// pipeListener hands out one in-memory connection per Dial.
type pipeListener struct {
	ch   chan net.Conn
	once sync.Once
	done chan struct{}
}

func newPipeListener() *pipeListener {
	return &pipeListener{ch: make(chan net.Conn, 4), done: make(chan struct{})}
}
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, errors.New("closed")
	}
}
func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *pipeListener) Addr() net.Addr { return &net.UnixAddr{Name: "test", Net: "unix"} }

// fakeAgent plays the part of `calabi-capture --check-socket`: it connects when launched, reads
// the question and answers with reply.
type fakeAgent struct {
	ln       *pipeListener
	reply    string
	asked    chan string
	startErr error
	silent   bool
}

func (a *fakeAgent) Start(ctx context.Context) error {
	if a.startErr != nil {
		return a.startErr
	}
	server, client := net.Pipe()
	a.ln.ch <- server
	go func() {
		defer client.Close()
		line, _ := bufio.NewReader(client).ReadString('\n')
		a.asked <- strings.TrimSpace(line)
		if !a.silent {
			_, _ = client.Write([]byte(a.reply + "\n"))
		}
	}()
	return nil
}

type denyPeer struct{}

func (denyPeer) Check(net.Conn) error { return errors.New("not the agent") }

func TestSocketCheckerAsksAndParses(t *testing.T) {
	ln := newPipeListener()
	agent := &fakeAgent{ln: ln, asked: make(chan string, 2),
		reply: `{"accessibility":true,"input_monitoring":false,"os":"27.2.1","post_event":true,"screen_recording":true}`}
	c := &SocketChecker{Listen: func() (net.Listener, error) { return ln, nil }, Launcher: agent}
	p, err := c.Check(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if q := <-agent.asked; q != "check" {
		t.Fatalf("asked %q", q)
	}
	if m := p.Missing(); len(m) != 1 || m[0] != PermInputMonitoring {
		t.Fatalf("missing %v", m)
	}
	ln2 := newPipeListener()
	agent2 := &fakeAgent{ln: ln2, asked: make(chan string, 2), reply: agent.reply}
	c2 := &SocketChecker{Listen: func() (net.Listener, error) { return ln2, nil }, Launcher: agent2}
	if _, err := c2.Check(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if q := <-agent2.asked; q != "request" {
		t.Fatalf("a request must say so, asked %q", q)
	}
}

func TestSocketCheckerFailuresAreNeverAPass(t *testing.T) {
	ln := newPipeListener()
	// nobody logged in
	c := &SocketChecker{Listen: func() (net.Listener, error) { return ln, nil }, Launcher: &fakeAgent{ln: ln, startErr: macremote.ErrNoConsoleUser}}
	if _, err := c.Check(context.Background(), false); !errors.Is(err, errNoConsoleUser) {
		t.Fatalf("got %v", err)
	}
	// garbage answer
	ln = newPipeListener()
	c = &SocketChecker{Listen: func() (net.Listener, error) { return ln, nil }, Launcher: &fakeAgent{ln: ln, asked: make(chan string, 1), reply: "hello"}}
	p, err := c.Check(context.Background(), false)
	if err == nil || len(p.Missing()) != 3 {
		t.Fatalf("garbage accepted: %+v %v", p, err)
	}
	// a process that is not the agent is ignored, so the check times out instead of trusting it
	ln = newPipeListener()
	c = &SocketChecker{Listen: func() (net.Listener, error) { return ln, nil }, Launcher: &fakeAgent{ln: ln, asked: make(chan string, 1), reply: `{"screen_recording":true}`}, Peer: denyPeer{}}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := c.Check(ctx, false); err == nil {
		t.Fatal("an unverified peer was believed")
	}
	// the agent connects but never answers
	ln = newPipeListener()
	c = &SocketChecker{Listen: func() (net.Listener, error) { return ln, nil }, Launcher: &fakeAgent{ln: ln, asked: make(chan string, 1), silent: true}}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel2()
	if _, err := c.Check(ctx2, false); err == nil {
		t.Fatal("silence was taken as an answer")
	}
	// cannot listen
	c = &SocketChecker{Listen: func() (net.Listener, error) { return nil, errors.New("no socket") }, Launcher: &fakeAgent{}}
	if _, err := c.Check(context.Background(), false); err == nil {
		t.Fatal("no listener must be an error")
	}
}
