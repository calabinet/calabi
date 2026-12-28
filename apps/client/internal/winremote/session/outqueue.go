package session

import "sync"

// outQueue is a bounded FIFO queue for frames going to the controller.
// Non-droppable control frames atomically evict queued media (video/audio) frames without
// breaking FIFO order. Enqueueing TypeVideoConfig proactively evicts stale video frames from
// prior generations without flagging congestion.
type outQueue struct {
	mu     sync.Mutex
	frames []Frame
	cap    int
	closed bool
	notify chan struct{}
}

func newOutQueue(capacity int) *outQueue {
	return &outQueue{
		frames: make([]Frame, 0, capacity),
		cap:    capacity,
		notify: make(chan struct{}, 1),
	}
}

func (q *outQueue) signal() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *outQueue) push(f Frame, droppable bool) (ok bool, evictedVideo bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false, false
	}
	if f.Type == TypeVideoConfig {
		kept := q.frames[:0]
		for _, item := range q.frames {
			if item.Type == TypeVideo || item.Type == TypeVideoV2 {
				continue
			}
			kept = append(kept, item)
		}
		clear(q.frames[len(kept):])
		q.frames = kept
	}
	if len(q.frames) >= q.cap {
		if droppable {
			return false, false
		}
		kept := q.frames[:0]
		dropped := 0
		for _, item := range q.frames {
			switch item.Type {
			case TypeVideo, TypeVideoV2:
				dropped++
			case TypeAudio:
			default:
				kept = append(kept, item)
			}
		}
		clear(q.frames[len(kept):])
		q.frames = kept
		evictedVideo = dropped > 0
		if len(q.frames) >= q.cap {
			return false, evictedVideo
		}
	}
	q.frames = append(q.frames, f)
	q.signal()
	return true, evictedVideo
}

// dropMedia throws away the pictures and sound not yet sent.
func (q *outQueue) dropMedia() {
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := q.frames[:0]
	for _, item := range q.frames {
		switch item.Type {
		case TypeVideo, TypeVideoV2, TypeAudio:
		default:
			kept = append(kept, item)
		}
	}
	clear(q.frames[len(kept):])
	q.frames = kept
}

func (q *outQueue) pop() (Frame, bool) {
	for {
		q.mu.Lock()
		if len(q.frames) > 0 {
			f := q.frames[0]
			copy(q.frames, q.frames[1:])
			q.frames[len(q.frames)-1] = Frame{}
			q.frames = q.frames[:len(q.frames)-1]
			q.mu.Unlock()
			return f, true
		}
		if q.closed {
			q.mu.Unlock()
			return Frame{}, false
		}
		q.mu.Unlock()
		<-q.notify
	}
}

func (q *outQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}
