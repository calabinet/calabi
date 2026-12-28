package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// The Mac's sound: only a controller that asked gets it, the capture
// process is told to start it, and the state reaches the controller either way.
func TestSoundOnlyWhenAsked(t *testing.T) {
	for _, asked := range []bool{false, true} {
		t.Run(fmt.Sprintf("asked=%v", asked), func(t *testing.T) {
			e := newEnv(t)
			e.run()
			e.enable()
			c := e.dial()
			c.send(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "test-laptop", "audio": asked}))
			var ready struct {
				Audio bool `json:"audio"`
			}
			if json.Unmarshal(c.next(TypeReady).Payload, &ready) != nil || !ready.Audio {
				t.Fatal("ready does not say the Mac can send sound")
			}
			waitFor(t, "active", func() bool { return e.m.Status().State == "active" })
			link := e.capture.last()
			time.Sleep(50 * time.Millisecond)
			if got := len(link.sentOfType(TypeAudioOn)); (got == 1) != asked {
				t.Fatalf("the capture process was told to start sound %d time(s)", got)
			}

			unit := append(make([]byte, 8), 0x21, 0x10, 0x05)
			link.frames <- Frame{Type: TypeAudio, Payload: unit}
			state := []byte(`{"state":"on","local_muted":false}`)
			link.frames <- Frame{Type: TypeAudioState, Payload: state}
			// Frames reach the controller in order: whatever came before the state is all there is.
			sawSound := false
			timeout := time.After(3 * time.Second)
			for done := false; !done; {
				select {
				case f, ok := <-c.in:
					if !ok {
						t.Fatal("connection closed")
					}
					switch f.Type {
					case TypePing:
						c.send(Frame{Type: TypePong})
					case TypeAudio:
						if !bytes.Equal(f.Payload, unit) {
							t.Fatalf("sound was altered: %v", f.Payload)
						}
						sawSound = true
					case TypeAudioState:
						if !bytes.Equal(f.Payload, state) {
							t.Fatalf("sound state: %s", f.Payload)
						}
						done = true
					}
				case <-timeout:
					t.Fatal("no sound state")
				}
			}
			if sawSound != asked {
				t.Fatalf("sound reached the controller: %v", sawSound)
			}
		})
	}
}

func TestSoundLimits(t *testing.T) {
	if captureLimit(TypeAudio) != 8<<10 || captureLimit(TypeAudioState) != 4<<10 {
		t.Fatal("sound limits")
	}
	for _, typ := range []byte{TypeAudio, TypeAudioState, TypeAudioOn} {
		if controllerLimit(typ) != -1 {
			t.Fatalf("a controller may send sound frame %d", typ)
		}
	}
}

// Sound a controller cannot keep up with is dropped; it is never the reason to end a session: a
// control frame that finds the queue full of sound takes its place, and losing sound asks for no key frame.
func TestSoundMakesRoomForControlFrames(t *testing.T) {
	q := newOutQueue(2)
	audio := Frame{Type: TypeAudio, Payload: make([]byte, 16)}
	ok1, _ := q.push(audio, true)
	ok2, _ := q.push(audio, true)
	ok3, _ := q.push(audio, true)
	if !ok1 || !ok2 || ok3 {
		t.Fatalf("sound pushes into a queue of two: %v %v %v", ok1, ok2, ok3)
	}
	ok, evictedVideo := q.push(Frame{Type: TypeStats, Payload: []byte("{}")}, false)
	if !ok {
		t.Fatal("a control frame found no room behind sound: the session would end as too slow")
	}
	if evictedVideo {
		t.Fatal("dropping sound asked for a key frame")
	}
	if f, _ := q.pop(); f.Type != TypeStats {
		t.Fatalf("queue holds %d first", f.Type)
	}
}
