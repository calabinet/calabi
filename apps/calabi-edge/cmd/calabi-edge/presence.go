package main

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/calabinet/calabi/apps/calabi-edge/internal/platform/identity"
	"github.com/calabinet/calabi/apps/calabi-edge/internal/session"
)

// defaultPresenceInterval is the heartbeat cadence. It was configurable via
// edge.yaml `presence.interval_seconds` until 2.0.0, which no deployed config
// ever set; that key is refused now (layout.go).
// 15s pairs with the 35s default freshness window in
// identity-svc.GetClientStatuses (≈2× heartbeat + slack).
//
// History: the cadence was hard-coded to 10s, and that turned out to
// dominate PG QPS at 10k clients. The upserts were then batched into one tx
// per tick, and this change made the cadence operator-tunable so
// prod can run at 15-20s without code changes.
const defaultPresenceInterval = 15 * time.Second
const devicePresenceExpiry = 45 * time.Second

// runPresenceReporter walks the live session set every `interval`
// and uploads the active sessions to identity-svc. The response includes
// sessions that no longer meet the organization's device access policy.
//
// interval=0 falls back to defaultPresenceInterval. It stopped being
// configurable in 2.0.0 — the parameter stays so this stays testable.
//
// identityCli is optional; nil disables reporting entirely (dev path
// where identity-svc isn't wired). The loop exits when ctx is cancelled.
//
// kick is an optional channel: any send wakes the loop and
// triggers an immediate publish before going back to the regular tick.
// Wired by main to the listener's session-close hook so a daemon
// disconnect propagates within seconds — without this the row would
// sit at "online" until the freshness window expires (~50s p99).
// Buffered so kicks coalesce: multiple sessions ending in the same
// tick window result in a single publish, not a flood.
func runPresenceReporter(
	ctx context.Context,
	logger *slog.Logger,
	identityCli *identity.Verifier,
	mgr *session.Manager,
	edgeNodeID int64,
	edgeNodeLabel string,
	interval time.Duration,
	kick <-chan struct{},
) error {
	if identityCli == nil {
		// No identity-svc — nothing to report to.
		<-ctx.Done()
		return nil
	}
	if interval <= 0 {
		interval = defaultPresenceInterval
	}
	log := logger.With("component", "presence-reporter", "edge", edgeNodeID, "interval", interval)
	t := time.NewTicker(interval)
	defer t.Stop()
	lastPolicyCheck := time.Now()

	publish := func() {
		entries := make([]identity.PresenceEntry, 0, 16)
		proved := make([]*session.Session, 0, 16)
		mgr.All(func(s *session.Session) bool {
			if s.DeviceVerified {
				proved = append(proved, s)
			}
			orgID, _ := strconv.ParseInt(strings.TrimSpace(s.TenantID), 10, 64)
			entries = append(entries, identity.PresenceEntry{
				ClientID:       s.DeviceID,
				OrgID:          orgID,
				ConnEpoch:      s.ConnEpoch,
				SessionID:      s.ID,
				DeviceVerified: s.DeviceVerified,
			})
			return true
		})
		// Always report — empty set is a valid signal ("nobody home").
		// identity-svc tolerates the empty list AND uses
		// it as the trigger to clear any stale rows still stamped with
		// this edge_node_id.
		revoked, err := identityCli.ReportPresence(ctx, edgeNodeID, edgeNodeLabel, entries)
		if err != nil {
			log.Debug("presence report failed", "err", err, "n", len(entries))
			if time.Since(lastPolicyCheck) >= devicePresenceExpiry {
				for _, s := range proved {
					_ = s.Close()
				}
			}
			return
		}
		lastPolicyCheck = time.Now()
		for _, id := range revoked {
			if s := mgr.Get(id); s != nil {
				_ = s.Close()
			}
		}
		if len(entries) > 0 {
			log.Debug("presence reported", "n", len(entries))
		}
	}

	// Fire once immediately so a fresh edge advertises its sessions
	// without waiting a full interval.
	publish()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			publish()
		case <-kick:
			// Drain any other pending kicks so a burst of session-end
			// events collapses to one publish instead of N.
		drain:
			for {
				select {
				case <-kick:
				default:
					break drain
				}
			}
			publish()
		}
	}
}
