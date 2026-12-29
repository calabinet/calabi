package session

import (
	"testing"
	"time"
)

func TestGammaRestartIsPendingUntilWindowsStartsAgain(t *testing.T) {
	boot := time.Now()
	for _, c := range []struct {
		value uint64
		set   time.Time
		want  bool
	}{
		{256, boot.Add(time.Hour), true},
		{256, boot.Add(-time.Hour), false},
		{0, boot.Add(time.Hour), false},
	} {
		if got := gammaRestartPending(c.value, c.set, boot); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
	GammaRestartPending() // reads this computer's setting, whatever it is
}
