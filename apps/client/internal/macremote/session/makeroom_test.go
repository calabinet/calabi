package session

import (
	"encoding/binary"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// A full queue of pictures must not end the session when a control frame arrives: the pictures go, the
// other frames stay in order, and a key frame is asked for.
func TestMakeRoomKeepsControlFramesAndDropsPictures(t *testing.T) {
	r := &run{out: newOutQueue(4)}
	r.out.push(Frame{Type: TypeVideo}, true)
	r.out.push(Frame{Type: TypeDisplays}, false)
	r.out.push(Frame{Type: TypeVideo}, true)
	r.out.push(Frame{Type: TypeVideo}, true)
	if r.sendCtl(Frame{Type: TypeStats}, false) != true {
		t.Fatal("the control frame was refused")
	}
	if !r.evictedVideo.Load() {
		t.Fatal("dropping pictures was not noted")
	}
	r.out.close()
	got := []byte{}
	for {
		f, ok := r.out.pop()
		if !ok {
			break
		}
		got = append(got, f.Type)
	}
	if len(got) != 2 || got[0] != TypeDisplays || got[1] != TypeStats {
		t.Fatalf("queue after = %v", got)
	}
}

// Concurrent producer and consumer must preserve exact FIFO order of every control frame even while
// video frames are repeatedly evicted under load (exercised under -race).
func TestOutQueueConcurrentOrderAndEviction(t *testing.T) {
	const totalCtl = 200
	q := newOutQueue(8)
	var evictedAny bool

	var wg sync.WaitGroup
	wg.Add(1)
	got := make([]uint32, 0, totalCtl)
	go func() {
		defer wg.Done()
		for {
			f, ok := q.pop()
			if !ok {
				return
			}
			if f.Type == TypeStats {
				got = append(got, binary.BigEndian.Uint32(f.Payload))
			}
			// Simulate a slow relay write so the queue fills up with video frames.
			time.Sleep(100 * time.Microsecond)
		}
	}()

	for i := uint32(0); i < totalCtl; i++ {
		for j := 0; j < 12; j++ {
			q.push(Frame{Type: TypeVideo, Payload: []byte{byte(j)}}, true)
		}
		buf := make([]byte, 4)
		binary.BigEndian.PutUint32(buf, i)
		for {
			ok, evicted := q.push(Frame{Type: TypeStats, Payload: buf}, false)
			if evicted {
				evictedAny = true
			}
			if ok {
				break
			}
			// All 8 slots are occupied by earlier control frames: wait for the reader to catch up.
			time.Sleep(200 * time.Microsecond)
		}
	}
	q.close()
	wg.Wait()

	if !evictedAny {
		t.Fatal("expected at least one video eviction during burst")
	}
	if len(got) != totalCtl {
		t.Fatalf("got %d control frames, want %d", len(got), totalCtl)
	}
	for i, seq := range got {
		if seq != uint32(i) {
			t.Fatalf("control frame %d out of order: got seq %d", i, seq)
		}
	}
}

// finish() must ignore stale queued display lists and wait for the explicit restore confirmation
// (virtual_active:false, restored:true) before releasing the display hold and locking the Mac.
func TestFinishWaitsForRestoredDisplaysBeforeLock(t *testing.T) {
	e := newEnv(t)
	e.m.d.Display = &fakeDisplay{rec: e.rec}
	c := e.startSession()
	link := e.capture.last()

	// Activate virtual display.
	c.send(JSONFrame(TypeVirtualDisplay, map[string]any{"w": 1920, "h": 1080, "scale": 100}))
	waitFor(t, "virtual display forwarded", func() bool { return len(link.sentOfType(TypeVirtualDisplay)) == 1 })

	// End session from controller side.
	c.conn.Close()

	// Wait until finish() sends {"off":true,"ending":true}.
	waitFor(t, "virtual off sent", func() bool {
		for _, f := range link.sentOfType(TypeVirtualDisplay) {
			var v struct {
				Off    bool `json:"off"`
				Ending bool `json:"ending"`
			}
			if json.Unmarshal(f.Payload, &v) == nil && v.Off && v.Ending {
				return true
			}
		}
		return false
	})

	// Feed two stale TypeDisplays frames that must NOT release finish() prematurely.
	link.frames <- JSONFrame(TypeDisplays, map[string]any{"displays": []any{}, "virtual": true, "virtual_active": true})
	link.frames <- JSONFrame(TypeDisplays, map[string]any{"displays": []any{}, "virtual": true, "virtual_active": false})
	time.Sleep(120 * time.Millisecond)
	if e.rec.count("lock") != 0 || e.rec.count("display-release") != 0 {
		t.Fatalf("finish() unlocked/locked prematurely on stale TypeDisplays: %v", e.rec.all())
	}

	// Now send the actual restore confirmation.
	e.rec.add("restored-ack")
	link.frames <- JSONFrame(TypeDisplays, map[string]any{"displays": []any{}, "virtual": true, "virtual_active": false, "restored": true})

	waitFor(t, "locked after restore", func() bool { return e.rec.count("capture-close") == 1 })
	if !(e.rec.index("restored-ack") < e.rec.index("display-release") &&
		e.rec.index("display-release") < e.rec.index("lock") &&
		e.rec.index("lock") < e.rec.index("guard-stop")) {
		t.Fatalf("wrong teardown order: %v", e.rec.all())
	}
}

// Fallback displayMode path must also ask capture to restore before locking the screen.
func TestFinishRestoresFallbackDisplayModeBeforeLock(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	link := e.capture.last()

	c.send(JSONFrame(TypeDisplayMode, map[string]any{"id": 1, "w": 1280, "h": 800}))
	waitFor(t, "displayMode forwarded", func() bool { return len(link.sentOfType(TypeDisplayMode)) == 1 })

	c.conn.Close()
	waitFor(t, "restore off sent", func() bool { return len(link.sentOfType(TypeVirtualDisplay)) == 1 })
	link.frames <- JSONFrame(TypeDisplays, map[string]any{"displays": []any{}, "virtual": false, "virtual_active": false, "restored": true})
	waitFor(t, "locked", func() bool { return e.rec.count("lock") == 1 })
}

func TestAdaptiveBitrateBackoffAndRecovery(t *testing.T) {
	link := &fakeLink{frames: make(chan Frame, 8)}
	r := &run{
		link:        link,
		config:      []byte(`{"fps":60,"bitrate":6000000,"max_edge":2560}`),
		wantBitrate: 6_000_000,
		curBitrate:  6_000_000,
	}
	t0 := time.Now()
	r.onCongestion(t0)
	if r.curBitrate != 3_000_000 {
		t.Fatalf("after 1st congestion: got %d, want 3000000", r.curBitrate)
	}
	// Within cooldown: must not step down again immediately.
	r.onCongestion(t0.Add(500 * time.Millisecond))
	if r.curBitrate != 3_000_000 {
		t.Fatalf("within cooldown: got %d, want 3000000", r.curBitrate)
	}
	// After cooldown: halves again.
	r.onCongestion(t0.Add(3 * time.Second))
	if r.curBitrate != 1_500_000 {
		t.Fatalf("after 2nd congestion: got %d, want 1500000", r.curBitrate)
	}
	// After another cooldown: halves down to minAdaptiveBitrate (800_000).
	r.onCongestion(t0.Add(6 * time.Second))
	if r.curBitrate != minAdaptiveBitrate {
		t.Fatalf("at floor: got %d, want %d", r.curBitrate, minAdaptiveBitrate)
	}
	// Recovery before bitrateRecoverWait does nothing.
	r.maybeAdaptBitrate(t0.Add(10 * time.Second))
	if r.curBitrate != minAdaptiveBitrate {
		t.Fatalf("early recovery: got %d, want %d", r.curBitrate, minAdaptiveBitrate)
	}
	// Recovery after bitrateRecoverWait raises bitrate gradually and preserves fps.
	r.maybeAdaptBitrate(t0.Add(15 * time.Second))
	if r.curBitrate <= minAdaptiveBitrate || r.curBitrate >= 6_000_000 {
		t.Fatalf("after 1st recovery step: got %d", r.curBitrate)
	}
	cfgs := link.sentOfType(TypeConfig)
	if len(cfgs) == 0 {
		t.Fatal("expected TypeConfig frames sent to capture")
	}
	var last map[string]any
	if err := json.Unmarshal(cfgs[len(cfgs)-1].Payload, &last); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if int(last["fps"].(float64)) != 60 || int(last["bitrate"].(float64)) != r.curBitrate {
		t.Fatalf("unexpected config payload: %v", last)
	}
}

func TestCursorAndStatsAreDroppableWhenQueueFull(t *testing.T) {
	r := &run{
		out:    newOutQueue(2),
		stopCh: make(chan string, 1),
	}
	r.out.push(Frame{Type: TypeDisplays}, false)
	r.out.push(Frame{Type: TypeDisplays}, false)
	r.fromCapture(Frame{Type: TypeCursor, Payload: []byte{1, 2, 3}})
	r.fromCapture(Frame{Type: TypeStats, Payload: []byte(`{}`)})
	select {
	case reason := <-r.stopCh:
		t.Fatalf("periodic cursor/stats dropped unexpectedly ended session: %s", reason)
	default:
	}
}

func TestReturningFromBackgroundRestoresBitrate(t *testing.T) {
	now := time.Now()
	r := &run{wantBitrate: 8_400_000, curBitrate: 8_400_000}
	r.setWantedBitrate(200_000, now) // the phone goes to the background
	r.lastCongestion = now           // and is slow to read while it sleeps
	r.setWantedBitrate(8_400_000, now.Add(time.Second))
	if r.curBitrate != 8_400_000 {
		t.Fatalf("bitrate after coming back = %d, want 8400000 at once", r.curBitrate)
	}
	// A rate brought down by congestion still climbs in steps.
	r.curBitrate = 2_000_000
	r.setWantedBitrate(8_000_000, now.Add(2*time.Second))
	if r.curBitrate != 2_000_000 {
		t.Fatalf("bitrate on a congested link = %d, want it kept at 2000000", r.curBitrate)
	}
}
