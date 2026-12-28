package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// Copying files: only a controller whose hello allowed files can offer
// them to the Mac or answer its reads, and only then does the Mac's progress reach it.
func TestFilesOnlyWhenAllowed(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		t.Run(fmt.Sprintf("allowed=%v", allowed), func(t *testing.T) {
			e := newEnv(t)
			e.run()
			e.enable()
			c := e.dial()
			c.send(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "test-laptop", "files": allowed}))
			var ready struct {
				Files bool `json:"files"`
			}
			if json.Unmarshal(c.next(TypeReady).Payload, &ready) != nil || !ready.Files {
				t.Fatal("ready does not say the Mac takes files")
			}
			waitFor(t, "active", func() bool { return e.m.Status().State == "active" })
			link := e.capture.last()

			offer := JSONFrame(TypeFileOffer, map[string]any{"offer": "a1", "files": []map[string]any{{"name": "a.txt", "size": 3}}})
			data := Frame{Type: TypeFileData, Payload: []byte{0, 0, 0, 1, 0, 'a', 'b', 'c'}}
			cancel := JSONFrame(TypeFileCancel, map[string]string{"offer": "a1"})
			for _, f := range []Frame{offer, data, cancel} {
				c.send(f)
			}
			read := []byte(`{"offer":"a1","seq":1,"index":0,"offset":0,"count":3}`)
			link.frames <- Frame{Type: TypeFileRead, Payload: read}
			state := []byte(`{"offer":"a1","state":"done","done":3,"total":3}`)
			link.frames <- Frame{Type: TypeFileState, Payload: state}
			// A marker after them: once it arrives, whatever came before has arrived too.
			marker := []byte(`{"state":"on"}`)
			link.frames <- Frame{Type: TypeAudioState, Payload: marker}
			var got []byte
			timeout := time.After(3 * time.Second)
			for done := false; !done; {
				select {
				case f, ok := <-c.in:
					if !ok {
						t.Fatal("connection closed: a file frame ended the session")
					}
					switch f.Type {
					case TypePing:
						c.send(Frame{Type: TypePong})
					case TypeFileRead, TypeFileState:
						got = append(got, f.Type)
					case TypeAudioState:
						done = true
					}
				case <-timeout:
					t.Fatal("no marker")
				}
			}
			want := []byte(nil)
			if allowed {
				want = []byte{TypeFileRead, TypeFileState}
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("frames from the Mac that reached the controller: %v, want %v", got, want)
			}
			c.settle(link)
			sent := 0
			for _, typ := range []byte{TypeFileOffer, TypeFileData, TypeFileCancel} {
				sent += len(link.sentOfType(typ))
			}
			if want := map[bool]int{false: 0, true: 3}[allowed]; sent != want {
				t.Fatalf("file frames passed to the capture process: %d, want %d", sent, want)
			}
			if allowed {
				if f := link.sentOfType(TypeFileData); len(f) != 1 || !bytes.Equal(f[0].Payload, data.Payload) {
					t.Fatalf("file data was altered: %v", f)
				}
			}
			if e.m.Status().State != "active" {
				t.Fatal("the session did not stay active")
			}
		})
	}
}

func TestFileLimits(t *testing.T) {
	if controllerLimit(TypeFileData) != 5+64<<10 || controllerLimit(TypeFileOffer) != 32<<10 || controllerLimit(TypeFileCancel) != 256 {
		t.Fatal("controller file limits")
	}
	if captureLimit(TypeFileRead) != 512 || captureLimit(TypeFileState) != 4<<10 {
		t.Fatal("capture file limits")
	}
	for _, typ := range []byte{TypeFileRead, TypeFileState} {
		if controllerLimit(typ) != -1 {
			t.Fatalf("a controller may send %d", typ)
		}
	}
	for _, typ := range []byte{TypeFileOffer, TypeFileData, TypeFileCancel} {
		if captureLimit(typ) != -1 {
			t.Fatalf("the capture process may send %d", typ)
		}
	}
}

// Files copied on the Mac: the capture process is told only when files
// are allowed, and only then do its offers and data reach the controller and the controller's reads
// reach it.
func TestMacFilesOnlyWhenAllowed(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		t.Run(fmt.Sprintf("allowed=%v", allowed), func(t *testing.T) {
			e := newEnv(t)
			e.run()
			e.enable()
			c := e.dial()
			c.send(JSONFrame(TypeHello, map[string]any{"version": ProtocolVersion, "name": "test-laptop", "files": allowed}))
			c.next(TypeReady)
			waitFor(t, "active", func() bool { return e.m.Status().State == "active" })
			link := e.capture.last()
			if got := len(link.sentOfType(TypeFilesOn)); (got == 1) != allowed {
				t.Fatalf("files-on frames to the capture process: %d (allowed %v)", got, allowed)
			}

			read := JSONFrame(TypeMacFileRead, map[string]any{"offer": "m1", "seq": 1, "index": 0, "offset": 0, "count": 3})
			c.send(read)
			link.frames <- Frame{Type: TypeMacFileOffer, Payload: []byte(`{"offer":"m1","files":[{"name":"a.txt","size":3}]}`)}
			chunk := append([]byte{0, 0, 0, 1, 0}, bytes.Repeat([]byte{7}, FileChunk)...)
			link.frames <- Frame{Type: TypeMacFileData, Payload: chunk}
			link.frames <- Frame{Type: TypeAudioState, Payload: []byte(`{"state":"on"}`)}
			var got []byte
			var data []byte
			timeout := time.After(3 * time.Second)
			for done := false; !done; {
				select {
				case f, ok := <-c.in:
					if !ok {
						t.Fatal("connection closed: a file frame ended the session")
					}
					switch f.Type {
					case TypePing:
						c.send(Frame{Type: TypePong})
					case TypeMacFileOffer, TypeMacFileData:
						got = append(got, f.Type)
						if f.Type == TypeMacFileData {
							data = f.Payload
						}
					case TypeAudioState:
						done = true
					}
				case <-timeout:
					t.Fatal("no marker")
				}
			}
			want := []byte(nil)
			if allowed {
				want = []byte{TypeMacFileOffer, TypeMacFileData}
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("Mac file frames that reached the controller: %v, want %v", got, want)
			}
			if allowed && !bytes.Equal(data, chunk) {
				t.Fatal("a full chunk was altered on the way")
			}
			c.settle(link)
			if n := len(link.sentOfType(TypeMacFileRead)); n != map[bool]int{false: 0, true: 1}[allowed] {
				t.Fatalf("reads passed to the capture process: %d (allowed %v)", n, allowed)
			}
			if e.m.Status().State != "active" {
				t.Fatal("the session did not stay active")
			}
		})
	}
}

func TestMacFileLimits(t *testing.T) {
	if controllerLimit(TypeMacFileRead) != 512 || captureLimit(TypeMacFileOffer) != 32<<10 || captureLimit(TypeMacFileData) != 5+FileChunk {
		t.Fatal("Mac file limits")
	}
	for _, typ := range []byte{TypeMacFileOffer, TypeMacFileData, TypeFilesOn} {
		if controllerLimit(typ) != -1 {
			t.Fatalf("a controller may send %d", typ)
		}
	}
	for _, typ := range []byte{TypeMacFileRead, TypeFilesOn} {
		if captureLimit(typ) != -1 {
			t.Fatalf("the capture process may send %d", typ)
		}
	}
}
