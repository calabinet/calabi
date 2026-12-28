package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const coverReadyWait = 2 * time.Second

type processCover struct {
	session              uint32
	process              windows.Handle
	ready, release, lock windows.Handle
}

func (c *processCover) Session() uint32 { return c.session }

func (c *processCover) Close(lock bool) {
	signal := c.release
	if lock {
		signal = c.lock
	}
	_ = windows.SetEvent(signal)
	go func() {
		// A locking cover stays until the lock is confirmed; only a stuck release is killed.
		if r, _ := windows.WaitForSingleObject(c.process, 5000); r != windows.WAIT_OBJECT_0 && !lock {
			_ = windows.TerminateProcess(c.process, 1)
		}
		for _, h := range []windows.Handle{c.process, c.ready, c.release, c.lock} {
			_ = windows.CloseHandle(h)
		}
	}()
}

// disconnectedUserSessions lists the sessions a sign-in at the console could switch to.
func disconnectedUserSessions() ([]uint32, error) {
	var first *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &first, &count); err != nil {
		return nil, fmt.Errorf("WTSEnumerateSessions: %w", err)
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(first)))
	console := windows.WTSGetActiveConsoleSessionId()
	var ids []uint32
	for _, s := range unsafe.Slice(first, count) {
		// The services session and the listeners are never disconnected user sessions.
		if s.SessionID == 0 || s.SessionID == console || s.State != windows.WTSDisconnected {
			continue
		}
		var token windows.Token
		if windows.WTSQueryUserToken(s.SessionID, &token) == nil {
			_ = token.Close()
			ids = append(ids, s.SessionID)
		}
	}
	return ids, nil
}

// CoverDisconnected places a black window in every disconnected user session not in skip.
func (s *NamedPipeAgentStarter) CoverDisconnected(ctx context.Context, skip map[uint32]SessionCover) []SessionCover {
	if !s.UseConsoleSession || s.ExePath == "" {
		return nil
	}
	ids, err := disconnectedUserSessions()
	if err != nil {
		slog.Warn("winremote: cannot list sessions to cover", "err", err)
		return nil
	}
	var covers []SessionCover
	for _, id := range ids {
		if skip[id] != nil || ctx.Err() != nil {
			continue
		}
		cover, err := startCover(s.ExePath, id)
		if err != nil {
			slog.Warn("winremote: session not covered before sign-in", "session", id, "err", err)
			continue
		}
		slog.Info("winremote: covering disconnected session", "session", id)
		covers = append(covers, cover)
	}
	return covers
}

func startCover(exePath string, sessionID uint32) (*processCover, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	name := `Global\calabi-cover-` + hex.EncodeToString(random[:])
	c := &processCover{session: sessionID}
	closeAll := func() {
		for _, h := range []windows.Handle{c.process, c.ready, c.release, c.lock} {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
		}
	}
	for _, event := range []struct {
		suffix string
		into   *windows.Handle
	}{{"ready", &c.ready}, {"release", &c.release}, {"lock", &c.lock}} {
		full, err := windows.UTF16PtrFromString(name + "-" + event.suffix)
		if err != nil {
			closeAll()
			return nil, err
		}
		h, err := windows.CreateEvent(nil, 1, 0, full)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("CreateEvent: %w", err)
		}
		*event.into = h
	}
	process, err := spawnInSession(sessionID, exePath,
		[]string{"--cover-session", name, strconv.Itoa(os.Getpid())})
	if err != nil {
		closeAll()
		return nil, err
	}
	c.process = process
	r, _ := windows.WaitForMultipleObjects([]windows.Handle{c.ready, c.process}, false,
		uint32(coverReadyWait/time.Millisecond))
	if r != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(c.process, 1)
		closeAll()
		return nil, fmt.Errorf("cover process did not become ready")
	}
	return c, nil
}
