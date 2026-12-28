package session

import (
	"bytes"
	"testing"
)

// The picture leaves the pointer out and the controller draws it in the shape the Mac reports,
// so the shape must reach the controller unchanged.
func TestPointerShapeReachesTheController(t *testing.T) {
	e := newEnv(t)
	c := e.startSession()
	link := e.capture.last()
	shape := []byte{0, 2, 0, 1, 0, 1, 0, 0, 0, 200, 1, 2, 3, 255, 4, 5, 6, 128}
	link.frames <- Frame{Type: TypeCursor, Payload: shape}
	if f := c.next(TypeCursor); !bytes.Equal(f.Payload, shape) {
		t.Fatalf("the shape was altered: %v", f.Payload)
	}
}

func TestPointerShapeLimits(t *testing.T) {
	if got := captureLimit(TypeCursor); got != 10+128*128*4 {
		t.Fatalf("capture limit %d", got)
	}
	if got := controllerLimit(TypeCursor); got != -1 {
		t.Fatalf("a controller may send a pointer shape (limit %d)", got)
	}
}
