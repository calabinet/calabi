package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/calabinet/calabi/apps/client/internal/filetransfer"
)

// Files copied on a remote Mac, pasted in Explorer.

func TestMacPasteNamesBecomeWindowsNames(t *testing.T) {
	long := strings.Repeat("长", 300) + ".txt"
	got := windowsFileNames([]string{"a:b.txt", "CON.txt", "lpt1", "x. ", `q"?*<>|.md`, "A.txt", "a.txt", "照片.jpg", long, "...", " lead.txt", "tab\tname", "COMA.txt", "com\u00b9.log", "LPT0"})
	want := []string{"a_b.txt", "_CON.txt", "_lpt1", "x", "q______.md", "A.txt", "a (2).txt", "照片.jpg", "", "_", "lead.txt", "tab_name", "_COMA.txt", "_com\u00b9.log", "_LPT0"}
	for i := range want {
		if i == 8 {
			if !strings.HasSuffix(got[i], ".txt") || len(got[i]) > 255 || len(utf16.Encode([]rune(got[i]))) >= 260 {
				t.Fatalf("a long name is not shortened before its extension: %d bytes", len(got[i]))
			}
			continue
		}
		if got[i] != want[i] {
			t.Fatalf("name %d: got %q, want %q", i, got[i], want[i])
		}
	}
	files := make([]filetransfer.CopyFile, len(got))
	for i, n := range got {
		files[i] = filetransfer.CopyFile{Name: n, Size: 1}
	}
	if !filetransfer.ValidCopyFiles(files) {
		t.Fatal("the renamed files are not a valid paste")
	}
}

func TestMacPasteOfferRules(t *testing.T) {
	var p macPaste
	many := make([]macPasteFile, 33)
	for i := range many {
		many[i] = macPasteFile{Name: "f" + strings.Repeat("x", i), Size: 1}
	}
	for name, c := range map[string]struct {
		id    string
		files []macPasteFile
	}{
		"no id":         {"", []macPasteFile{{"a", 1}}},
		"no files":      {"m1", nil},
		"33 files":      {"m1", many},
		"over 100 MiB":  {"m1", []macPasteFile{{"a", 60 << 20}, {"b", 41 << 20}}},
		"negative size": {"m1", []macPasteFile{{"a", -1}}},
	} {
		if p.take(c.id, c.files) == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if p.state() != "none" {
		t.Fatal("a refused offer was kept")
	}
	if err := p.take("m1", []macPasteFile{{"a:b.txt", 3}}); err != nil {
		t.Fatal(err)
	}
	want := "state m1 " + hex.EncodeToString(filetransfer.CopyManifest([]filetransfer.CopyFile{{Name: "a_b.txt", Size: 3}}))
	if p.state() != want {
		t.Fatal("the clipboard list is not the renamed files")
	}
}

// pump plays the page and the Mac: it collects the reads and answers them from contents.
func pump(t *testing.T, p *macPaste, id string, contents [][]byte) int {
	t.Helper()
	n := 0
	reply := p.wants(id)
	for len(reply.Reads) > 0 {
		r := reply.Reads[0]
		reply.Reads = reply.Reads[1:]
		n++
		next := p.arrived(id, r.Index, r.Offset, 0, contents[r.Index][r.Offset:r.Offset+int64(r.Count)])
		reply.Reads = append(reply.Reads, next.Reads...)
	}
	return n
}

func TestMacPasteReadsComeThroughThePage(t *testing.T) {
	var p macPaste
	a := bytes.Repeat([]byte("0123456789"), 10_000) // 100,000 bytes: two pieces
	b := []byte("tail bytes")
	if err := p.take("m1", []macPasteFile{{"a.bin", int64(len(a))}, {"b.txt", int64(len(b))}}); err != nil {
		t.Fatal(err)
	}
	if got := p.read("m1", 0, 0, macPasteChunk); got != "wait" {
		t.Fatalf("first read: %q", got)
	}
	if n := pump(t, &p, "m1", [][]byte{a, b}); n != 3 {
		t.Fatalf("pieces asked for: %d, want 3 (the window reaches into the next file)", n)
	}
	check := func(index int, offset int64, count int, want []byte) {
		t.Helper()
		got := p.read("m1", index, offset, count)
		if got != "data "+hex.EncodeToString(want) {
			t.Fatalf("read %d@%d+%d: %.40q", index, offset, count, got)
		}
	}
	check(0, 0, macPasteChunk, a[:macPasteChunk])
	check(0, 60_000, 10_000, a[60_000:70_000]) // across two pieces
	check(0, macPasteChunk, len(a)-macPasteChunk, a[macPasteChunk:])
	check(1, 0, len(b), b)
	if len(p.have) != 1 {
		t.Fatalf("pieces kept after Explorer read past them: %d", len(p.have))
	}
}

func TestMacPasteAsksAtMostAWindow(t *testing.T) {
	var p macPaste
	if err := p.take("m1", []macPasteFile{{"big.bin", 2 << 20}}); err != nil {
		t.Fatal(err)
	}
	p.read("m1", 0, 0, macPasteChunk)
	first := p.wants("m1")
	if len(first.Reads) != macPasteWindow || !first.Live {
		t.Fatalf("reads handed out: %d", len(first.Reads))
	}
	for i, r := range first.Reads {
		if r.Offset != int64(i)*macPasteChunk || r.Count != macPasteChunk {
			t.Fatalf("read %d: %+v", i, r)
		}
	}
	p.read("m1", 0, 0, macPasteChunk)
	if more := p.wants("m1"); len(more.Reads) != 0 {
		t.Fatalf("more reads while %d are on the way: %d", macPasteWindow, len(more.Reads))
	}
}

func TestMacPasteFailuresAreSaidOnce(t *testing.T) {
	var p macPaste
	_ = p.take("m1", []macPasteFile{{"a", 10}})
	if p.read("other", 0, 0, 10) != "error offer" || p.read("m1", 0, 5, 10) != "error" || p.read("m1", 1, 0, 1) != "error" {
		t.Fatal("bad reads are not refused")
	}
	p.read("m1", 0, 0, 10)
	r := p.wants("m1").Reads[0]
	p.arrived("m1", r.Index, r.Offset, 1, nil)
	if got := p.read("m1", 0, 0, 10); got != "error source" {
		t.Fatalf("after the Mac said the file changed: %q", got)
	}
	if got := p.read("m1", 0, 0, 10); got != "wait" {
		t.Fatalf("a new paste does not start over: %q", got)
	}
	r = p.wants("m1").Reads[0]
	p.arrived("m1", r.Index, r.Offset, 2, nil)
	if got := p.read("m1", 0, 0, 10); got != "error offer" {
		t.Fatalf("after the Mac dropped the offer: %q", got)
	}
}

func TestMacPasteTimesOut(t *testing.T) {
	now := time.Unix(1000, 0)
	p := macPaste{now: func() time.Time { return now }}
	_ = p.take("m1", []macPasteFile{{"a", 10}})
	p.read("m1", 0, 0, 10)
	now = now.Add(macPasteTimeout - time.Second)
	if p.read("m1", 0, 0, 10) != "wait" {
		t.Fatal("timed out early")
	}
	now = now.Add(2 * time.Second)
	if got := p.read("m1", 0, 0, 10); got != "error timeout" {
		t.Fatalf("no answer for %v: %q", macPasteTimeout, got)
	}
}

func TestMacPasteCancelAndClear(t *testing.T) {
	var p macPaste
	_ = p.take("m1", []macPasteFile{{"a", 10}})
	p.read("m1", 0, 0, 10)
	r := p.wants("m1").Reads[0]
	p.cancel("m1")
	p.arrived("m1", r.Index, r.Offset, 0, bytes.Repeat([]byte{1}, 10))
	if len(p.have) != 0 {
		t.Fatal("bytes for a cancelled paste were kept")
	}
	if p.state() == "none" {
		t.Fatal("a cancel dropped the offer: it cannot be pasted again")
	}
	p.clear("other")
	if p.state() == "none" {
		t.Fatal("clearing another offer dropped this one")
	}
	p.clear("m1")
	if p.state() != "none" || p.wants("m1").Live || p.read("m1", 0, 0, 10) != "error offer" {
		t.Fatal("a cleared offer is still served")
	}
}

func TestMacPasteRequestLines(t *testing.T) {
	d := &desktopFileAgent{}
	_ = d.macPaste.take("m1", []macPasteFile{{"a", 10}})
	for line, want := range map[string]string{
		"mac_read m1 0 x 10": "error",
		"mac_read m1 0 0":    "error",
		"mac_cancel m1":      "ok",
		"mac_other":          "error",
		"mac_read m1 0 0 10": "wait",
	} {
		if got := d.macPasteRequest(strings.Fields(line)); got != want {
			t.Fatalf("%q: %q, want %q", line, got, want)
		}
	}
	if !strings.HasPrefix(d.macPasteRequest([]string{"mac_state"}), "state m1 ") {
		t.Fatal("mac_state")
	}
}

// A full piece of data crosses the desktop's action channel: the size rule lets mac_paste through.
func TestMacPasteDataFitsTheActionChannel(t *testing.T) {
	data := bytes.Repeat([]byte{0xAB}, macPasteChunk)
	line, _ := json.Marshal(map[string]any{"action": "mac_paste", "mac_paste": map[string]any{"op": "data", "offer": "m1", "index": 0, "offset": 0, "data": data}})
	var got *macPasteAction
	var out bytes.Buffer
	serveFileActions(bytes.NewReader(append(line, '\n')), &out, func(a fileAction) (any, error) { got = a.MacPaste; return map[string]bool{"ok": true}, nil })
	if got == nil || !bytes.Equal(got.Data, data) {
		t.Fatalf("a %d-byte action did not get through: %s", len(line), out.String())
	}
}
