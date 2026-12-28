//go:build windows

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	winsession "github.com/calabinet/calabi/apps/client/internal/winremote/session"
)

// logWinRemoteFocus keeps the last readings in the person's temp directory, for working out why
// the phone's keyboard did not open. No text and no window titles, only the window class.
func logWinRemoteFocus(seq uint32, attempt int, snap rdpFocusSnapshot, took time.Duration) {
	path := filepath.Join(os.TempDir(), "calabi-winremote-focus.log")
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if info, err := os.Stat(path); err == nil && info.Size() > 64<<10 {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fg, _, _ := rdpIMEGetForegroundWnd.Call()
	fmt.Fprintf(f, "%s tap=%d try=%d window=%s editing=%t at_pointer=%t took=%s\n",
		time.Now().Format("15:04:05.000"), seq, attempt, windowClassName(fg), snap.Editing, snap.PointerInInput, took.Round(time.Millisecond))
}

// runWinRemoteFocus is the self-built remote session's focus helper (session/focus.go). The daemon
// starts it as the signed-in person; after each tap it says whether a text field was hit, using the
// same UI Automation reading as the RDP auto keyboard.
func runWinRemoteFocus(args []string) int {
	fs := flag.NewFlagSet("winremote-focus", flag.ContinueOnError)
	pipe := fs.String("pipe", "", "named pipe of the daemon")
	if fs.Parse(args) != nil || *pipe == "" {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, err := winio.DialPipeContext(ctx, *pipe)
	cancel()
	if err != nil {
		return 1
	}
	defer conn.Close()

	// COM and the DPI setting belong to the thread.
	runtime.LockOSThread()
	probe := newUIAFocusProbe()
	defer probe.Close()

	for {
		f, err := winsession.ReadFrame(conn, func(t byte) int {
			if t == winsession.TypeFocus {
				return 256
			}
			return -1
		})
		if err != nil {
			return 0
		}
		var req winsession.FocusProbe
		if json.Unmarshal(f.Payload, &req) != nil {
			continue
		}
		answer := func(editing bool) bool {
			state := winsession.FocusState{Editing: editing, TapSeq: req.Seq}
			_, err := conn.Write(winsession.JSONFrame(winsession.TypeFocus, state).Encode())
			return err == nil
		}
		// The click has to reach the application first; web pages move the focus later still.
		for attempt, wait := range []time.Duration{70, 140, 300, 600} {
			time.Sleep(wait * time.Millisecond)
			var pt win32Point
			if ok, _, _ := rdpIMEGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok == 0 {
				break
			}
			started := time.Now()
			snap := probe.QueryAt(pt, true)
			logWinRemoteFocus(req.Seq, attempt, snap, time.Since(started))
			if snap.Editing && snap.PointerInInput {
				if !answer(true) {
					return 0
				}
				break
			}
			// Focus in a field the tap missed (a scroll bar, a toolbar) changes nothing.
			if attempt == 3 && !snap.Editing && !answer(false) {
				return 0
			}
		}
	}
}
