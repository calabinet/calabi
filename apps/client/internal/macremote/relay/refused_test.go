package relay

import (
	"errors"
	"testing"
)

func TestIsRefusedRecognisesTheMeshStacksWording(t *testing.T) {
	for _, msg := range []string{"connection refused", "dial tcp 100.64.0.38:17403: connect: connection was refused"} {
		if !isRefused(errors.New(msg)) {
			t.Fatalf("%q should count as refused", msg)
		}
	}
	for _, err := range []error{nil, errors.New("i/o timeout"), errors.New("no route to host")} {
		if isRefused(err) {
			t.Fatalf("%v should not count as refused", err)
		}
	}
}
