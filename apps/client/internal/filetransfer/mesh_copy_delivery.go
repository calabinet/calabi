package filetransfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

// CopyDeliveryStatus describes one explicit save in the host user's Downloads/Calabi.
// A clipboard offer alone never starts a download.
type CopyDeliveryStatus struct {
	Offer string `json:"offer"`
	State string `json:"state"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Size  int64  `json:"size"`
}

type copyDelivery struct {
	CopyDeliveryStatus
	cancel context.CancelFunc
}

// CopyDeliverySnapshot serves only the ordinary-user host's private Shell IPC.
func (a *Agent) CopyDeliverySnapshot() (CopyDeliveryStatus, bool) {
	a.copyMu.Lock()
	defer a.copyMu.Unlock()
	s := a.copyLiveLocked("")
	if s == nil || !s.host || s.delivery == nil {
		return CopyDeliveryStatus{}, false
	}
	return s.delivery.CopyDeliveryStatus, true
}

func (a *Agent) CopyCancelDelivery(offer string) bool {
	a.copyMu.Lock()
	defer a.copyMu.Unlock()
	s := a.copyLiveLocked("")
	if s == nil || !s.host || s.delivery == nil || s.delivery.Offer != offer {
		return false
	}
	if s.delivery.State == "receiving" {
		s.delivery.cancel()
		s.delivery.State = "cancelled"
	}
	return true
}

// CopyDeliver starts, polls or cancels an explicitly selected phone file.
func (a *Agent) CopyDeliver(ctx context.Context, id, operation, offer string) (CopyDeliveryStatus, error) {
	if operation != "save" && operation != "save_status" && operation != "save_cancel" {
		return CopyDeliveryStatus{}, errors.New("invalid delivery operation")
	}
	a.copyMu.Lock()
	s := a.copyLiveLocked(id)
	if s == nil || s.host || s.sourceID == "" || len(s.sources) != 1 || (offer != "" && offer != s.sourceID) {
		a.copyMu.Unlock()
		return CopyDeliveryStatus{}, ErrCopyOfferUnavailable
	}
	current := s.sourceID
	size := s.sources[0].stat.Size()
	a.copyMu.Unlock()
	data, err := copyCall(ctx, s, copyMessage{Op: operation, Session: id, Offer: current})
	var status CopyDeliveryStatus
	if err == nil {
		err = json.Unmarshal(data, &status)
		if err == nil && (status.Offer != current || (status.State != "receiving" && status.State != "completed" && status.State != "failed" && status.State != "cancelled")) {
			err = errors.New("invalid delivery status")
		}
		if err == nil && (status.Size != size || status.Bytes < 0 || status.Bytes > size ||
			(status.State == "completed" && status.Bytes != size) || !validateCopyFiles([]CopyFile{{Name: status.Name, Size: size}})) {
			err = errors.New("invalid delivery progress")
		}
	}
	return status, err
}

// Called with copyMu held. Every exit releases it.
func (a *Agent) serveCopyDelivery(w http.ResponseWriter, r *http.Request, s *meshCopySession, m copyMessage) {
	if !s.host || a.cfg.CopyDownloadDirectory == nil || s.incoming != m.Offer || !validID(m.Offer) || len(s.files) != 1 {
		a.copyMu.Unlock()
		fail(w, 403, "remote save unavailable")
		return
	}
	if s.binding != "" {
		a.copyMu.Unlock()
		bound := a.cfg.MeshCopyBinding != nil && a.cfg.MeshCopyBinding(s.rdpPort, s.binding)
		a.copyMu.Lock()
		if !bound || a.copyLiveLocked(s.id) != s || s.incoming != m.Offer {
			a.copyMu.Unlock()
			fail(w, 403, "remote copy session changed")
			return
		}
	}
	d := s.delivery
	if m.Op == "save" && (d == nil || d.Offer != m.Offer) {
		ctx, cancel := context.WithCancel(s.ctx)
		d = &copyDelivery{CopyDeliveryStatus: CopyDeliveryStatus{Offer: m.Offer, State: "receiving", Name: s.files[0].Name, Size: s.files[0].Size}, cancel: cancel}
		s.delivery = d
		go a.receiveCopyDelivery(ctx, s, d)
	}
	if d == nil || d.Offer != m.Offer {
		a.copyMu.Unlock()
		fail(w, 409, "no matching delivery")
		return
	}
	if m.Op == "save_cancel" && d.State == "receiving" {
		d.cancel()
		d.State = "cancelled"
	}
	status := d.CopyDeliveryStatus
	a.copyMu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}

func (a *Agent) receiveCopyDelivery(ctx context.Context, s *meshCopySession, d *copyDelivery) {
	err := a.writeCopyDelivery(ctx, s, d)
	a.copyMu.Lock()
	defer a.copyMu.Unlock()
	if d.State == "receiving" && err != nil {
		d.State = "failed"
		if ctx.Err() != nil {
			d.State = "cancelled"
		}
	}
	d.cancel()
}

func (a *Agent) writeCopyDelivery(ctx context.Context, s *meshCopySession, d *copyDelivery) error {
	dir, err := a.cfg.CopyDownloadDirectory()
	if err != nil || !filepath.IsAbs(dir) {
		return errors.New("download directory unavailable")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := ".calabi-" + copyID() + ".part"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	defer f.Close()
	for offset := int64(0); offset < d.Size; {
		a.copyMu.Lock()
		live := a.copyLiveLocked(s.id) == s && s.incoming == d.Offer && s.delivery == d && d.State == "receiving"
		a.copyMu.Unlock()
		if !live || ctx.Err() != nil {
			return ErrCopySessionEnded
		}
		count := int(min(d.Size-offset, 65536))
		data, e := copyCall(ctx, s, copyMessage{Op: "read", Session: s.id, Offer: d.Offer, Index: 0, Offset: offset, Count: count})
		if e != nil {
			return e
		}
		if _, e = f.Write(data); e != nil {
			return e
		}
		offset += int64(len(data))
		a.copyMu.Lock()
		d.Bytes = offset
		a.copyMu.Unlock()
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if s.binding != "" && (a.cfg.MeshCopyBinding == nil || !a.cfg.MeshCopyBinding(s.rdpPort, s.binding)) {
		return ErrCopySessionEnded
	}
	// Serialize publication with cancellation and lease changes. Hard-link publication
	// is atomic and cannot replace an existing file, including a name created concurrently.
	a.copyMu.Lock()
	defer a.copyMu.Unlock()
	if ctx.Err() != nil || a.copyLiveLocked(s.id) != s || s.incoming != d.Offer || d.State != "receiving" {
		return ErrCopySessionEnded
	}
	ext := filepath.Ext(d.Name)
	stem := d.Name[:len(d.Name)-len(ext)]
	for i := 0; i < 1000; i++ {
		name := d.Name
		if i > 0 {
			name = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if !validateCopyFiles([]CopyFile{{Name: name, Size: d.Size}}) {
			return errors.New("download filename too long")
		}
		if err = root.Link(tmp, name); errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_ = root.Remove(tmp)
		d.Name = name
		d.State = "completed"
		return nil
	}
	return errors.New("too many matching download names")
}
