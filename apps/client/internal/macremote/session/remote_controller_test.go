package session

import (
	"encoding/binary"
	"net"
	"os"
	"testing"
	"time"
)

// TestRemoteController is not a unit test: run from ANOTHER device of the same owner, on the
// mesh, against a Mac whose remote control is switched on:
//
//	CALABI_RC_ADDR=100.64.0.54:17403 go test -run RemoteController -v ./apps/client/internal/macremote/session/
//
// CALABI_RC_EXPECT=refused makes it expect to be turned away instead (a device of someone else,
// or a switch that is off).
func TestRemoteController(t *testing.T) {
	addr := os.Getenv("CALABI_RC_ADDR")
	if addr == "" {
		t.Skip("CALABI_RC_ADDR is not set")
	}
	expectRefused := os.Getenv("CALABI_RC_EXPECT") == "refused"
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		if expectRefused {
			t.Logf("refused at connect: %v", err)
			return
		}
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()
	all := func(byte) int { return 16 << 20 }
	_, _ = conn.Write(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "remote-controller-test"}).Encode())
	_ = conn.SetReadDeadline(time.Now().Add(40 * time.Second))
	start := time.Now()
	first, err := ReadFrame(conn, all)
	if expectRefused {
		if err == nil && first.Type == TypeReady {
			t.Fatal("this device was let in but must not be")
		}
		t.Logf("turned away as expected (%v, %v)", first.Type, err)
		return
	}
	if err != nil || first.Type != TypeReady {
		t.Fatalf("no ready frame: type=%d err=%v payload=%s", first.Type, err, first.Payload)
	}
	t.Logf("ready after %v: %s", time.Since(start), first.Payload)
	_, _ = conn.Write(Frame{Type: TypeKeyframe}.Encode())
	frames, keys, bytes := 0, 0, 0
	// CALABI_RC_PW (set by the person at their own terminal, never logged) makes the test also
	// ask the Mac to unlock itself with that password a few seconds into the session.
	pw := os.Getenv("CALABI_RC_PW")
	unlockAt := time.Now().Add(4 * time.Second)
	unlockSent := false
	// CALABI_RC_TEXT is typed into whatever has the keyboard focus on the Mac, as one text input
	// frame (UTF-8, injected as Unicode): checks Chinese and other non-ASCII text.
	text := os.Getenv("CALABI_RC_TEXT")
	textSent := false
	hold := 6 * time.Second
	if v, err := time.ParseDuration(os.Getenv("CALABI_RC_HOLD")); err == nil {
		hold = v // e.g. 120s, to change something on the Mac while the session is up
	}
	// CALABI_RC_RECORD=<file> keeps the H.264 stream (see tools/mac-remote-agent/tests/webcodecs/
	// for the page that decodes it). The file holds a picture of the Mac's desktop: delete it.
	var record *os.File
	if path := os.Getenv("CALABI_RC_RECORD"); path != "" {
		record, err = os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer record.Close()
	}
	deadline := time.Now().Add(hold)
	_ = conn.SetReadDeadline(deadline.Add(15 * time.Second))
	for time.Now().Before(deadline) {
		f, err := ReadFrame(conn, all)
		if err != nil {
			if hold > 6*time.Second {
				t.Logf("stream ended after %v: %v", time.Since(start), err)
				return
			}
			t.Fatalf("stream broke: %v", err)
		}
		if f.Type == TypeEnd {
			t.Logf("the Mac ended the session after %v: %s", time.Since(start), f.Payload)
			return
		}
		if f.Type == TypeUnlockResult {
			t.Logf("unlock result after %v: %s", time.Since(start), f.Payload)
		}
		if text != "" && !textSent && time.Now().After(unlockAt) {
			textSent = true
			_, _ = conn.Write(Frame{Type: TypeInput, Payload: append([]byte{5}, text...)}.Encode())
			t.Logf("text sent at %v (%d bytes)", time.Since(start), len(text))
		}
		if pw != "" && !unlockSent && time.Now().After(unlockAt) {
			unlockSent = true
			_, _ = conn.Write(Frame{Type: TypeUnlock, Payload: []byte(pw)}.Encode())
			t.Logf("unlock requested at %v", time.Since(start))
		}
		if f.Type == TypePing {
			_, _ = conn.Write(Frame{Type: TypePong}.Encode())
		}
		if f.Type == TypeVideo && len(f.Payload) > 17 {
			frames++
			bytes += len(f.Payload)
			if f.Payload[16]&1 != 0 {
				keys++
			}
			if record != nil {
				// u32 length of the Annex B data, u8 key flag, u64 timestamp (microseconds), data.
				hdr := make([]byte, 13)
				binary.BigEndian.PutUint32(hdr[0:4], uint32(len(f.Payload)-17))
				hdr[4] = f.Payload[16] & 1
				copy(hdr[5:13], f.Payload[8:16])
				_, _ = record.Write(hdr)
				_, _ = record.Write(f.Payload[17:])
			}
		}
	}
	t.Logf("%v: %d video frames (%d key), %d bytes", hold, frames, keys, bytes)
	if frames == 0 || keys == 0 {
		t.Fatal("no picture arrived")
	}
	conn.Close() // a controller ends the session by hanging up
}
