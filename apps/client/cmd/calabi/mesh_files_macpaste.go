package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/calabinet/calabi/apps/client/internal/filetransfer"
)

// Files copied on a remote Mac, pasted in Windows Explorer.
//
// The page of the remote Mac window hands the list to this agent through the desktop shell;
// calabi-paste puts the files on the clipboard as virtual files (the same as a mesh copy, with
// the same Calabi progress window) and asks for their bytes when Explorer pastes. The agent
// cannot reach the page, so it keeps the 64 KiB pieces Explorer is waiting for, and a few ahead;
// the page collects them ("wants"), asks the Mac and brings the bytes back ("data"). Only the
// last offer is kept. Names and contents are never logged.

const (
	macPasteChunk   = 64 << 10
	macPasteWindow  = 8 // pieces asked for at once, Explorer's included
	macPasteTimeout = 20 * time.Second
)

type macPasteFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// macPasteAction is what the desktop shell sends (fileAction.MacPaste).
type macPasteAction struct {
	Op     string         `json:"op"` // offer, clear, wants, data
	Offer  string         `json:"offer"`
	Files  []macPasteFile `json:"files,omitempty"`
	Index  int            `json:"index,omitempty"`
	Offset int64          `json:"offset,omitempty"`
	Status int            `json:"status,omitempty"` // data: 0 ok, 1 the file changed on the Mac, 2 the offer is gone there
	Data   []byte         `json:"data,omitempty"`
}

type macPasteRead struct {
	Index  int   `json:"index"`
	Offset int64 `json:"offset"`
	Count  int   `json:"count"`
}

type macPasteReply struct {
	Reads []macPasteRead `json:"reads"`
	// Live is false once the offer is no longer the one kept: the page stops asking.
	Live bool `json:"live"`
}

type macPiece struct {
	index int
	n     int64 // piece number in the file
}

func (a macPiece) before(b macPiece) bool {
	return a.index < b.index || a.index == b.index && a.n < b.n
}

type macPaste struct {
	mu       sync.Mutex
	now      func() time.Time
	offer    string
	files    []filetransfer.CopyFile
	manifest []byte
	queued   []macPiece // wanted, not collected by the page yet, in file order
	inflight map[macPiece]bool
	have     map[macPiece][]byte
	failed   string    // why reads cannot finish: source, offer or timeout; said once
	since    time.Time // when something was last asked for or arrived, for the timeout
}

func (p *macPaste) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *macPaste) resetLocked() {
	p.queued = nil
	p.inflight = map[macPiece]bool{}
	p.have = map[macPiece][]byte{}
	p.failed = ""
}

// windowsFileNames makes names copied on a Mac usable in Explorer: characters Windows refuses
// become "_", reserved device names get a "_" in front, trailing dots and spaces go, very long
// names are shortened before the extension and the same name twice (Windows ignores case) gets
// " (2)".
func windowsFileNames(names []string) []string {
	out := make([]string, len(names))
	seen := map[string]bool{}
	for i, raw := range names {
		name := windowsFileName(raw)
		stem, ext := splitExt(name)
		for k := 2; seen[strings.ToLower(name)]; k++ {
			name = fitName(fmt.Sprintf("%s (%d)", stem, k), ext)
		}
		seen[strings.ToLower(name)] = true
		out[i] = name
	}
	return out
}

func windowsFileName(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r < 32 || r == 127 || strings.ContainsRune(`<>:"/\|?*`, r) {
			r = '_'
		}
		b.WriteRune(r)
	}
	name := trimName(b.String())
	if name == "" {
		name = "_"
	}
	stem := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || stem == "CONIN$" || stem == "CONOUT$" || reservedPort(stem) {
		name = "_" + name
	}
	stem, ext := splitExt(name)
	return fitName(stem, ext)
}

// reservedPort is COM1–COM9 and LPT1–LPT9, superscript digits included. Any other four letters
// starting COM or LPT are treated alike, as the shared paste check does.
func reservedPort(stem string) bool {
	if !strings.HasPrefix(stem, "COM") && !strings.HasPrefix(stem, "LPT") {
		return false
	}
	return len(stem) == 4 || stem[3:] == "\u00b9" || stem[3:] == "\u00b2" || stem[3:] == "\u00b3"
}

func trimName(s string) string {
	for {
		t := strings.TrimRight(strings.TrimSpace(s), ". ")
		if t == s {
			return s
		}
		s = t
	}
}

// splitExt keeps a short extension apart so shortening and numbering leave it alone.
func splitExt(name string) (string, string) {
	if i := strings.LastIndex(name, "."); i > 0 && len(name)-i <= 16 {
		return name[:i], name[i:]
	}
	return name, ""
}

// fitName shortens the stem until the name fits Windows (under 260 UTF-16 units) and the file
// list (255 bytes of UTF-8).
func fitName(stem, ext string) string {
	r := []rune(stem)
	for len(r) > 1 && (len(string(r))+len(ext) > 255 || len(utf16.Encode(r))+len(utf16.Encode([]rune(ext))) >= 200) {
		r = r[:len(r)-1]
	}
	name := trimName(string(r)) + ext
	if trimName(name) != name || name == "" || name == ext {
		name = "_" + ext
	}
	return name
}

// take replaces the offer kept with a new one.
func (p *macPaste) take(id string, files []macPasteFile) error {
	if id == "" || len(id) > 64 || len(files) < 1 || len(files) > 32 {
		return errors.New("invalid offer")
	}
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Name
	}
	names = windowsFileNames(names)
	list := make([]filetransfer.CopyFile, len(files))
	for i, f := range files {
		list[i] = filetransfer.CopyFile{Name: names[i], Size: f.Size}
	}
	if !filetransfer.ValidCopyFiles(list) {
		return errors.New("invalid offer")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.offer, p.files, p.manifest = id, list, filetransfer.CopyManifest(list)
	p.resetLocked()
	return nil
}

func (p *macPaste) clear(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id == "" || id == p.offer {
		p.offer, p.files, p.manifest = "", nil, nil
		p.resetLocked()
	}
}

// state is calabi-paste's view: the offer to put on the clipboard, or none.
func (p *macPaste) state() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.offer == "" {
		return "none"
	}
	return "state " + p.offer + " " + hex.EncodeToString(p.manifest)
}

func (p *macPaste) pieceCount(at macPiece) int {
	size := p.files[at.index].Size - at.n*macPasteChunk
	return int(min(size, macPasteChunk))
}

// want asks for the pieces from `from` on, up to macPasteWindow of them, across files.
func (p *macPaste) wantLocked(from macPiece) {
	if len(p.queued) == 0 && len(p.inflight) == 0 {
		p.since = p.clock()
	}
	queued := map[macPiece]bool{}
	for _, q := range p.queued {
		queued[q] = true
	}
	at := from
	for k := 0; k < macPasteWindow && at.index < len(p.files); k++ {
		if at.n*macPasteChunk >= p.files[at.index].Size {
			at = macPiece{at.index + 1, 0}
			k--
			continue
		}
		if !queued[at] && !p.inflight[at] && p.have[at] == nil {
			p.queued = append(p.queued, at)
		}
		at.n++
	}
}

// drop forgets the pieces before `at`: Explorer has read past them.
func (p *macPaste) dropLocked(at macPiece) {
	for k := range p.have {
		if k.before(at) {
			delete(p.have, k)
		}
	}
	kept := p.queued[:0]
	for _, q := range p.queued {
		if !q.before(at) {
			kept = append(kept, q)
		}
	}
	p.queued = kept
}

// read is calabi-paste's mac_read: the bytes once they are all here, "wait" until then, or the
// error, said once (the next paste starts over).
func (p *macPaste) read(id string, index int, offset int64, count int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id == "" || id != p.offer {
		return "error offer"
	}
	if index < 0 || index >= len(p.files) || offset < 0 || count < 1 || count > macPasteChunk || offset+int64(count) > p.files[index].Size {
		return "error"
	}
	if p.failed != "" {
		reason := p.failed
		p.resetLocked()
		return "error " + reason
	}
	first, last := macPiece{index, offset / macPasteChunk}, macPiece{index, (offset + int64(count) - 1) / macPasteChunk}
	p.dropLocked(first)
	out := make([]byte, 0, count)
	for at := first; !last.before(at); at.n++ {
		b := p.have[at]
		if b == nil {
			p.wantLocked(first)
			if len(p.queued)+len(p.inflight) > 0 && p.clock().Sub(p.since) > macPasteTimeout {
				p.resetLocked()
				return "error timeout"
			}
			return "wait"
		}
		start := max(0, offset-at.n*macPasteChunk)
		end := min(int64(len(b)), offset+int64(count)-at.n*macPasteChunk)
		out = append(out, b[start:end]...)
	}
	// Keep the next pieces coming while Explorer writes these.
	p.wantLocked(first)
	return "data " + hex.EncodeToString(out)
}

// cancel is Explorer's cancel: what is on the way is forgotten, the offer stays to paste again.
func (p *macPaste) cancel(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id != "" && id == p.offer {
		p.resetLocked()
	}
}

// collect hands the page the pieces to ask the Mac for.
func (p *macPaste) collectLocked(id string) macPasteReply {
	reply := macPasteReply{Reads: []macPasteRead{}, Live: id != "" && id == p.offer}
	if !reply.Live {
		return reply
	}
	for len(p.queued) > 0 && len(p.inflight) < macPasteWindow {
		q := p.queued[0]
		p.queued = p.queued[1:]
		p.inflight[q] = true
		reply.Reads = append(reply.Reads, macPasteRead{Index: q.index, Offset: q.n * macPasteChunk, Count: p.pieceCount(q)})
	}
	return reply
}

func (p *macPaste) wants(id string) macPasteReply {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.collectLocked(id)
}

// arrived takes the Mac's answer to one read, then hands out the next reads.
func (p *macPaste) arrived(id string, index int, offset int64, status int, data []byte) macPasteReply {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id != "" && id == p.offer && index >= 0 && index < len(p.files) && offset >= 0 && offset%macPasteChunk == 0 {
		at := macPiece{index, offset / macPasteChunk}
		if p.inflight[at] {
			delete(p.inflight, at)
			switch {
			case status == 0 && len(data) == p.pieceCount(at):
				p.have[at] = data
				p.since = p.clock()
			case status == 2:
				p.failed = "offer"
			default:
				p.failed = "source"
			}
		}
	}
	return p.collectLocked(id)
}

// macPasteAction serves the desktop shell (Windows only: calabi-paste is the reader).
func (d *desktopFileAgent) macPasteAction(a *macPasteAction) (any, error) {
	if runtime.GOOS != "windows" {
		return nil, errors.New("pasting files from a Mac is only on Windows")
	}
	if a == nil {
		return nil, errors.New("invalid mac paste request")
	}
	p := &d.macPaste
	switch a.Op {
	case "offer":
		if err := p.take(a.Offer, a.Files); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "clear":
		p.clear(a.Offer)
		return map[string]bool{"ok": true}, nil
	case "wants":
		return p.wants(a.Offer), nil
	case "data":
		if len(a.Data) > macPasteChunk {
			return nil, errors.New("invalid mac paste request")
		}
		return p.arrived(a.Offer, a.Index, a.Offset, a.Status, a.Data), nil
	}
	return nil, errors.New("invalid mac paste request")
}

// macPasteRequest serves calabi-paste's lines: mac_state, mac_read, mac_cancel.
func (d *desktopFileAgent) macPasteRequest(f []string) string {
	p := &d.macPaste
	switch {
	case f[0] == "mac_state" && len(f) == 1:
		return p.state()
	case f[0] == "mac_read" && len(f) == 5:
		index, e1 := strconv.Atoi(f[2])
		offset, e2 := strconv.ParseInt(f[3], 10, 64)
		count, e3 := strconv.Atoi(f[4])
		if e1 != nil || e2 != nil || e3 != nil {
			return "error"
		}
		return p.read(f[1], index, offset, count)
	case f[0] == "mac_cancel" && len(f) == 2:
		p.cancel(f[1])
		return "ok"
	}
	return "error"
}
