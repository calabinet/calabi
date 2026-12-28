package rfb

import (
	"bytes"
	"crypto/aes"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer speaks enough of the server side (Apple account login, one Raw picture, key
// events) to run the client against.
type fakeServer struct {
	t      *testing.T
	user   string
	pass   string
	mu     sync.Mutex
	keys   []string
	authOK bool
	hold   chan struct{} // when set, half of each picture waits for it
}

func (s *fakeServer) serve(c net.Conn) {
	defer c.Close()
	c.Write([]byte("RFB 003.889\n"))
	ver := make([]byte, 12)
	if _, err := io.ReadFull(c, ver); err != nil {
		return
	}
	c.Write([]byte{1, 30})
	sec := make([]byte, 1)
	if _, err := io.ReadFull(c, sec); err != nil || sec[0] != 30 {
		return
	}
	const k = 32
	prime, _ := rand.Prime(rand.Reader, k*8)
	g := big.NewInt(2)
	priv := make([]byte, k)
	rand.Read(priv)
	x := new(big.Int).SetBytes(priv)
	pub := new(big.Int).Exp(g, x, prime)
	hdr := binary.BigEndian.AppendUint16(nil, 2)
	hdr = binary.BigEndian.AppendUint16(hdr, k)
	c.Write(hdr)
	c.Write(prime.FillBytes(make([]byte, k)))
	c.Write(pub.FillBytes(make([]byte, k)))
	enc := make([]byte, 128+k)
	if _, err := io.ReadFull(c, enc); err != nil {
		return
	}
	clientPub := new(big.Int).SetBytes(enc[128:])
	shared := new(big.Int).Exp(clientPub, x, prime)
	key := md5.Sum(shared.FillBytes(make([]byte, k)))
	block, _ := aes.NewCipher(key[:])
	cred := enc[:128]
	for i := 0; i < len(cred); i += aes.BlockSize {
		block.Decrypt(cred[i:], cred[i:])
	}
	u := string(cred[:bytes.IndexByte(cred[:64], 0)])
	p := string(cred[64 : 64+bytes.IndexByte(cred[64:], 0)])
	if u != s.user || p != s.pass {
		c.Write([]byte{0, 0, 0, 1, 0, 0, 0, 6})
		c.Write([]byte("denied"))
		return
	}
	s.authOK = true
	c.Write([]byte{0, 0, 0, 0})
	one := make([]byte, 1)
	io.ReadFull(c, one) // ClientInit
	init := binary.BigEndian.AppendUint16(nil, 4)
	init = binary.BigEndian.AppendUint16(init, 4)
	init = append(init, make([]byte, 16)...)
	init = binary.BigEndian.AppendUint32(init, 4)
	init = append(init, "mac!"...)
	c.Write(init)
	for {
		t := make([]byte, 1)
		if _, err := io.ReadFull(c, t); err != nil {
			return
		}
		switch t[0] {
		case 0:
			io.CopyN(io.Discard, c, 19)
		case 2:
			h := make([]byte, 3)
			io.ReadFull(c, h)
			io.CopyN(io.Discard, c, int64(binary.BigEndian.Uint16(h[1:]))*4)
		case 3:
			io.CopyN(io.Discard, c, 9)
			// One Raw picture of the whole 4x4 screen, bright.
			up := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 4}
			up = binary.BigEndian.AppendUint32(up, 0)
			up = append(up, bytes.Repeat([]byte{200, 200, 200, 255}, 16)...)
			if s.hold != nil {
				c.Write(up[:40])
				<-s.hold
				up = up[40:]
			}
			c.Write(up)
		case 4:
			b := make([]byte, 7)
			io.ReadFull(c, b)
			sym := binary.BigEndian.Uint32(b[3:])
			s.mu.Lock()
			if b[0] == 1 && sym < 0xf000 { // printable keys only; Shift and Return are not recorded
				s.keys = append(s.keys, string(rune(sym)))
			}
			s.mu.Unlock()
		}
	}
}

func dialFake(t *testing.T, user, pass string) (*Client, *fakeServer, error) {
	a, b := net.Pipe()
	s := &fakeServer{t: t, user: "alice", pass: "s3cret!"}
	go s.serve(b)
	t.Cleanup(func() { a.Close(); b.Close() })
	c, err := Dial(a, user, pass)
	return c, s, err
}

func TestClientLogsInAndSeesThePicture(t *testing.T) {
	c, _, err := dialFake(t, "alice", "s3cret!")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if w, h := c.Size(); w != 4 || h != 4 || c.Name() != "mac!" {
		t.Fatalf("screen %dx%d name %q", w, h, c.Name())
	}
	select {
	case <-c.Changed():
	case <-time.After(2 * time.Second):
		t.Fatal("no picture arrived")
	}
	if c.Lit() < 0.9 {
		t.Fatalf("the picture is not shown: lit %.2f", c.Lit())
	}
	var png bytes.Buffer
	if err := c.WritePNG(&png); err != nil || png.Len() == 0 {
		t.Fatalf("png: %v", err)
	}
}

func TestClientWithAWrongPasswordIsRefusedAndSaysWhy(t *testing.T) {
	_, _, err := dialFake(t, "alice", "wrong")
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("expected a refusal with the server's reason, got %v", err)
	}
}

func TestTypeSendsKeysAndShift(t *testing.T) {
	c, s, err := dialFake(t, "alice", "s3cret!")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Type("aB1!"); err != nil {
		t.Fatal(err)
	}
	if err := c.Tap(KeyReturn); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		n := len(s.keys)
		s.mu.Unlock()
		if n >= 4 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	got := strings.Join(s.keys, "")
	if !strings.Contains(got, "aB1!") {
		t.Fatalf("keys received: %q", got)
	}
}

func TestTypeRefusesWhatItCannotType(t *testing.T) {
	c, _, err := dialFake(t, "alice", "s3cret!")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Type("日本"); err == nil {
		t.Fatal("typed a character the keyboard layout cannot make")
	}
}

// A picture that has only half arrived is reported as arriving, then with its whole size.
func TestProgressTellsAnArrivingPicture(t *testing.T) {
	a, b := net.Pipe()
	s := &fakeServer{t: t, user: "alice", pass: "s3cret!", hold: make(chan struct{})}
	go s.serve(b)
	t.Cleanup(func() { a.Close(); b.Close() })
	c, err := Dial(a, "alice", "s3cret!")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	until := func(what string, ok func(Progress) bool) Progress {
		t.Helper()
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
			if p := c.Progress(); ok(p) {
				return p
			}
		}
		t.Fatalf("%s: %+v", what, c.Progress())
		return Progress{}
	}
	until("half a picture", func(p Progress) bool { return p.Receiving && p.Size == 40 && p.Updates == 0 })
	time.Sleep(60 * time.Millisecond)
	if p := c.Progress(); p.Idle < 40*time.Millisecond || p.Took < 40*time.Millisecond {
		t.Fatalf("the wait is not counted: %+v", p)
	}
	s.hold <- struct{}{}
	// The next one begins at once, so look at what stays: one complete, the next arriving.
	p := until("one picture and the next", func(p Progress) bool { return p.Updates == 1 && p.Receiving && p.Size == 40 })
	const whole = 16 + 64
	if p.Bytes < whole+40 {
		t.Fatalf("bytes: %+v", p)
	}
}
