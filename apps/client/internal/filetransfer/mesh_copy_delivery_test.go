package filetransfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func awaitDelivery(t *testing.T, sender *Agent, id, offer string) CopyDeliveryStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		status, err := sender.CopyDeliver(context.Background(), id, "save_status", offer)
		if err != nil {
			t.Fatal(err)
		}
		if status.State != "receiving" {
			return status
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("delivery did not finish")
	return CopyDeliveryStatus{}
}

func TestCopyDeliverySavesWithoutOverwrite(t *testing.T) {
	for _, path := range []string{"direct", "relay"} {
		t.Run(path, func(t *testing.T) {
			dir := t.TempDir()
			sender, host := meshCopyPairPath(t, path, func(i int, c *AgentConfig) {
				if i == 1 {
					c.CopyDownloadDirectory = func() (string, error) { return dir, nil }
				}
			})
			ctx := context.Background()
			id, err := sender.CopyStart(ctx, host.cfg.LocalIP, 3389, "")
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, "test.txt"), []byte("keep me"), 0600); err != nil {
				t.Fatal(err)
			}
			data := bytes.Repeat([]byte("document contents\n"), 10000)
			for i, body := range [][]byte{data, nil} {
				if err = sender.CopyOfferDocument(ctx, id, "test.txt", bytes.NewReader(body)); err != nil {
					t.Fatal(err)
				}
				status, err := sender.CopyDeliver(ctx, id, "save", "")
				if err != nil {
					t.Fatal(err)
				}
				status = awaitDelivery(t, sender, id, status.Offer)
				if status.State != "completed" || status.Bytes != int64(len(body)) {
					t.Fatalf("status: %+v", status)
				}
				want := []string{"test (1).txt", "test (2).txt"}[i]
				if status.Name != want {
					t.Fatalf("name %q, want %q", status.Name, want)
				}
				got, e := os.ReadFile(filepath.Join(dir, status.Name))
				if e != nil || !bytes.Equal(got, body) {
					t.Fatalf("saved data: %v", e)
				}
				// Retrying after a lost start response must not save another copy.
				again, e := sender.CopyDeliver(ctx, id, "save", status.Offer)
				if e != nil || again != status {
					t.Fatalf("retry: %+v %v", again, e)
				}
				if _, e = sender.CopyDeliver(ctx, id, "save_status", copyID()); e == nil {
					t.Fatal("stale offer accepted")
				}
			}
			original, _ := os.ReadFile(filepath.Join(dir, "test.txt"))
			if string(original) != "keep me" {
				t.Fatal("existing file replaced")
			}
			entries, _ := os.ReadDir(dir)
			if len(entries) != 3 {
				t.Fatalf("unexpected files: %v", entries)
			}
		})
	}
}

type deliveryTransport func(*http.Request) (*http.Response, error)

func (f deliveryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCopyDeliveryCancelAndLeaseCloseLeaveNoFile(t *testing.T) {
	for _, mode := range []string{"cancel", "desktop-cancel", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			sender, host := meshCopyPairPath(t, "direct", func(i int, c *AgentConfig) {
				if i == 1 {
					c.CopyDownloadDirectory = func() (string, error) { return dir, nil }
				}
			})
			ctx := context.Background()
			id, e := sender.CopyStart(ctx, host.cfg.LocalIP, 3389, "")
			if e != nil {
				t.Fatal(e)
			}
			if e = sender.CopyOfferDocument(ctx, id, "cancel.txt", strings.NewReader("data")); e != nil {
				t.Fatal(e)
			}
			entered := make(chan struct{}, 1)
			exited := make(chan struct{})
			host.copyMu.Lock()
			s := host.copySession
			s.sender.control.Transport = deliveryTransport(func(r *http.Request) (*http.Response, error) {
				entered <- struct{}{}
				defer close(exited)
				<-r.Context().Done()
				return nil, r.Context().Err()
			})
			host.copyMu.Unlock()
			status, e := sender.CopyDeliver(ctx, id, "save", "")
			if e != nil {
				t.Fatal(e)
			}
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("download not started")
			}
			if mode == "disconnect" {
				sender.CopyClose(ctx, id)
			} else if mode == "desktop-cancel" {
				if sender.CopyCancelDelivery(status.Offer) || host.CopyCancelDelivery(copyID()) {
					t.Fatal("wrong-role or stale cancellation accepted")
				}
				before, ok := host.CopyDeliverySnapshot()
				if !ok || before.State != "receiving" || before.Offer != status.Offer {
					t.Fatalf("desktop snapshot %+v", before)
				}
				if !host.CopyCancelDelivery(status.Offer) {
					t.Fatal("desktop cancellation failed")
				}
				after, ok := host.CopyDeliverySnapshot()
				if !ok || after.State != "cancelled" {
					t.Fatalf("desktop terminal snapshot %+v", after)
				}
			} else {
				status, e = sender.CopyDeliver(ctx, id, "save_cancel", status.Offer)
				if e != nil || status.State != "cancelled" {
					t.Fatalf("cancel %+v %v", status, e)
				}
			}
			select {
			case <-exited:
			case <-time.After(time.Second):
				t.Fatal("source read not cancelled")
			}
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				entries, _ := os.ReadDir(dir)
				if len(entries) == 0 {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatal("partial or final file left after cancellation")
		})
	}
}

func TestCopyDeliveryRejectsUnavailableAndWrongDirection(t *testing.T) {
	sender, host := meshCopyPair(t)
	ctx := context.Background()
	id, e := sender.CopyStart(ctx, host.cfg.LocalIP, 3389, "")
	if e != nil {
		t.Fatal(e)
	}
	if e = sender.CopyOfferDocument(ctx, id, "test.txt", strings.NewReader("x")); e != nil {
		t.Fatal(e)
	}
	if _, e = sender.CopyDeliver(ctx, id, "save", ""); e == nil {
		t.Fatal("host without download support accepted save")
	}
	if _, e = host.CopyDeliver(ctx, id, "save", ""); !errors.Is(e, ErrCopyOfferUnavailable) {
		t.Fatalf("wrong direction: %v", e)
	}
}

func TestCopyDeliveryRejectsCorruptBlockAndRevokedBinding(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(map[bool]string{false: "binding-revoked-before-publication", true: "corrupt-block"}[corrupt], func(t *testing.T) {
			dir := t.TempDir()
			var bound atomic.Bool
			bound.Store(true)
			binding := copyID()
			sender, host := meshCopyPairPath(t, "direct", func(i int, c *AgentConfig) {
				c.MeshCopyPeer = func(_ Grant, host bool, port uint16) (bool, bool) { return host == (i == 1) && port == 3389, true }
				c.MeshCopyBinding = func(uint16, string) bool { return bound.Load() }
				if i == 1 {
					c.CopyDownloadDirectory = func() (string, error) { return dir, nil }
				}
			})
			ctx := context.Background()
			id, e := sender.CopyStart(ctx, host.cfg.LocalIP, 3389, binding)
			if e != nil {
				t.Fatal(e)
			}
			if e = sender.CopyOfferDocument(ctx, id, "unsafe.txt", strings.NewReader("data")); e != nil {
				t.Fatal(e)
			}
			host.copyMu.Lock()
			transport := host.copySession.sender.control.Transport
			host.copySession.sender.control.Transport = deliveryTransport(func(r *http.Request) (*http.Response, error) {
				resp, e := transport.RoundTrip(r)
				if e != nil {
					return nil, e
				}
				var request copyMessage
				if r.GetBody != nil {
					body, _ := r.GetBody()
					if body != nil {
						_ = json.NewDecoder(body).Decode(&request)
						body.Close()
					}
				}
				if request.Op == "read" {
					if corrupt {
						resp.Body.Close()
						resp.Body = io.NopCloser(strings.NewReader("evil"))
					} else {
						bound.Store(false)
					}
				}
				return resp, nil
			})
			host.copyMu.Unlock()
			status, e := sender.CopyDeliver(ctx, id, "save", "")
			if e != nil {
				t.Fatal(e)
			}
			// With revoked binding the status request itself is also denied; inspect
			// the worker's terminal state locally instead of relaxing that check.
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				host.copyMu.Lock()
				state := host.copySession.delivery.State
				host.copyMu.Unlock()
				if state != "receiving" {
					if state != "failed" {
						t.Fatalf("unexpected state %s", state)
					}
					if _, e = os.Stat(filepath.Join(dir, "unsafe.txt")); !errors.Is(e, os.ErrNotExist) {
						t.Fatalf("invalid file published: %v", e)
					}
					if corrupt {
						remote, e := sender.CopyDeliver(ctx, id, "save_status", status.Offer)
						if e != nil || remote.State != "failed" {
							t.Fatalf("failure receipt: %+v %v", remote, e)
						}
					}
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatal("invalid delivery did not stop")
		})
	}
}
