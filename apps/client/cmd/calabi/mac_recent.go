package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/calabinet/calabi/apps/client/internal/filecontrol"
)

// The Macs the person has signed in to successfully, kept like the Windows and Linux ones so the
// remote list can offer them again. A record is written
// only after a login worked, and only for one of the person's own Macs.

func macRecentFile(profile string) string { return "mac-recent-" + profile + ".json" }

func macPreviewID(record remoteRecent) string {
	return rdpHash("mac\x00" + record.Peer + "\x00" + record.Account)
}

// macTarget returns the member for a Mac the person may remote-login to. The remote workspace knows a
// Mac by its overlay address, the list by its device key: either names it.
func macTarget(v filecontrol.Snapshot, peer string) (filecontrol.Member, error) {
	keys := macTargetKeys(v)
	for _, m := range v.Members {
		if (m.DeviceKey == peer || m.IP == peer) && slices.Contains(keys, m.DeviceKey) {
			return m, nil
		}
	}
	return filecontrol.Member{}, errors.New("Mac is no longer an authorized target")
}

func winNativeTarget(v filecontrol.Snapshot, peer string) (filecontrol.Member, bool) {
	keys := winNativeTargetKeys(v)
	for _, m := range v.Members {
		if (m.DeviceKey == peer || m.IP == peer) && slices.Contains(keys, m.DeviceKey) {
			return m, true
		}
	}
	return filecontrol.Member{}, false
}

// winRecent remembers a high frame rate login (mac_record) or its latest picture (mac_preview)
// among the remote desktop logins, one per computer, keeping what an RDP login saved there.
func (d *desktopFileAgent) winRecent(profile string, member filecontrol.Member, a fileAction) error {
	file := "rdp-recent-" + profile + ".json"
	records, err := readRemoteRecent(d.dir, file)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(records, func(r remoteRecent) bool { return r.Peer == member.DeviceKey })
	if a.Action == "mac_preview" {
		if at < 0 {
			return errors.New("Remote login record no longer exists")
		}
		return writeRDPPreview(d.dir, profile, member.DeviceKey, a.SSHPreview)
	}
	if len(a.RDPAccount) > 128 || strings.ContainsFunc(a.RDPAccount, unicode.IsControl) {
		return errors.New("Invalid remote login record")
	}
	name := []rune(a.RDPName)
	record := remoteRecent{Peer: member.DeviceKey, Account: a.RDPAccount}
	if at >= 0 {
		record = records[at]
		records = slices.Delete(records, at, at+1)
	}
	record.Name, record.IP, record.UsedAt = string(name[:min(len(name), 120)]), member.IP, time.Now().UnixMilli()
	records = append([]remoteRecent{record}, records...)
	return writeRemoteRecent(d.dir, file, records[:min(len(records), 32)])
}

func (d *desktopFileAgent) macAction(a fileAction) (any, error) {
	v, err := filecontrol.Call(d.ctx, d.console, filecontrol.Request{Op: "snapshot", Lease: d.lease})
	if err != nil {
		return nil, err
	}
	if !v.Ready || v.Scope == "" {
		return nil, errors.New("Mesh is not ready")
	}
	profile := rdpProfile(v)
	file := macRecentFile(profile)
	// A high frame rate session with a Windows computer reports the same way. Its card is the
	// computer's remote desktop one, so it is kept in that list.
	if a.Action == "mac_record" || a.Action == "mac_preview" {
		if member, ok := winNativeTarget(v, a.Peer); ok {
			return nil, d.winRecent(profile, member, a)
		}
	}
	switch a.Action {
	case "mac_history":
		records, err := readRemoteRecent(d.dir, file)
		if err == nil {
			records = slices.DeleteFunc(records, func(record remoteRecent) bool {
				_, err := macTarget(v, record.Peer)
				return err != nil
			})
			for i := range records {
				records[i].Thumbnail = readRDPPreview(d.dir, "mac-"+profile, macPreviewID(records[i]))
			}
		}
		return map[string]any{"records": records, "profile": profile}, err
	case "mac_record":
		member, err := macTarget(v, a.Peer)
		if err != nil {
			return nil, err
		}
		if a.RDPAccount == "" || len(a.RDPAccount) > 128 || strings.ContainsFunc(a.RDPAccount, unicode.IsControl) {
			return nil, errors.New("Invalid Mac login record")
		}
		name := []rune(a.RDPName)
		records, err := readRemoteRecent(d.dir, file)
		if err != nil {
			return nil, err
		}
		updated := []remoteRecent{{
			Peer: member.DeviceKey, Name: string(name[:min(len(name), 120)]), IP: member.IP,
			Account: a.RDPAccount, UsedAt: time.Now().UnixMilli(),
		}}
		for _, record := range records {
			if len(updated) < 32 && (record.Peer != member.DeviceKey || record.Account != a.RDPAccount) {
				updated = append(updated, record)
			}
		}
		if err := writeRemoteRecent(d.dir, file, updated); err != nil {
			return nil, err
		}
		for _, record := range records {
			if !slices.ContainsFunc(updated, func(kept remoteRecent) bool { return macPreviewID(kept) == macPreviewID(record) }) {
				_ = os.Remove(filepath.Join(d.dir, rdpPreviewName("mac-"+profile, macPreviewID(record))))
			}
		}
		return nil, nil
	case "mac_preview":
		member, err := macTarget(v, a.Peer)
		if err != nil {
			return nil, err
		}
		records, err := readRemoteRecent(d.dir, file)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			if record.Peer == member.DeviceKey && record.Account == a.RDPAccount {
				return nil, writeRDPPreview(d.dir, "mac-"+profile, macPreviewID(record), a.SSHPreview)
			}
		}
		return nil, errors.New("Mac login record no longer exists")
	}
	return nil, errors.New("unknown Mac action")
}
