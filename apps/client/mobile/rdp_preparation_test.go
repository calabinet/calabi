package mobile

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestRDPPreparationCountsActualProviderReads(t *testing.T) {
	for _, source := range []io.Reader{strings.NewReader("file data"), iotest.DataErrReader(strings.NewReader("file data")), iotest.OneByteReader(strings.NewReader("file data"))} {
		lease := &rdpCopyLease{}
		reader := &rdpPreparationReader{source, lease}
		got, err := io.ReadAll(reader)
		if err != nil || string(got) != "file data" || lease.preparedBytes.Load() != 9 {
			t.Fatalf("partial/EOF provider reads: data=%q bytes=%d err=%v", got, lease.preparedBytes.Load(), err)
		}
	}
}
