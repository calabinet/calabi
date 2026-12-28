package session

import (
	"context"
	"log/slog"
	"os"
	"sync"
)

// journalLimit is where the file is set aside as ".old" and started again.
const journalLimit = 1 << 20

// Journal returns a logger that also appends to the file at path. The service's own output is
// not kept anywhere, so without this nothing says afterwards why a remote session ended.
func Journal(base *slog.Logger, path string) *slog.Logger {
	file := slog.NewTextHandler(&journalFile{path: path}, nil)
	return slog.New(teeHandler{base.Handler(), file})
}

type journalFile struct {
	mu   sync.Mutex
	path string
}

// Write opens and closes the file each time: lines are few, and nothing is left to close.
func (j *journalFile) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if info, err := os.Stat(j.path); err == nil && info.Size() >= journalLimit {
		_ = os.Rename(j.path, j.path+".old")
	}
	f, err := os.OpenFile(j.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return f.Write(p)
}

type teeHandler [2]slog.Handler

func (t teeHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return t[0].Enabled(ctx, l) || t[1].Enabled(ctx, l)
}

func (t teeHandler) Handle(ctx context.Context, r slog.Record) error {
	var first error
	for _, h := range t {
		if h.Enabled(ctx, r.Level) {
			if err := h.Handle(ctx, r.Clone()); err != nil && first == nil {
				first = err
			}
		}
	}
	return first
}

func (t teeHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return teeHandler{t[0].WithAttrs(a), t[1].WithAttrs(a)}
}

func (t teeHandler) WithGroup(name string) slog.Handler {
	return teeHandler{t[0].WithGroup(name), t[1].WithGroup(name)}
}
