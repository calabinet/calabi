// Package rfb is a small remote framebuffer (VNC) client for the system's Screen Sharing on a
// Mac: Apple account authentication (security type 30), ZRLE, Raw and CopyRect pictures, key
// and pointer input. It exists for the login window option:
// the controller sees the login window and types the account password there. The decoder
// is the one the prototype (tools/vnc-p0) validated on a real server.
package rfb

import (
	"bufio"
	"crypto/aes"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math/big"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	encRaw      = 0
	encCopyRect = 1
	encZRLE     = 16
	encCursor   = -239
	encDesktop  = -223

	secApple = 30
)

// Key symbols (X11) used for typing.
const (
	KeyReturn = 0xff0d
	KeyEscape = 0xff1b
	KeyTab    = 0xff09
)

// Client is one connection to Screen Sharing, after the handshake and authentication.
type Client struct {
	conn net.Conn
	in   *countingReader
	r    *bufio.Reader
	wmu  sync.Mutex
	w, h uint16
	name string

	mu      sync.Mutex // guards fb and updates
	fb      *zrle
	updates int
	// The update being received (started set, done false) or the last one.
	started   time.Time
	startedAt int64 // bytes received before it
	done      bool
	size      int64
	took      time.Duration
	changed   chan struct{} // signalled (without blocking) after each picture update

	closing atomic.Bool
	errMu   sync.Mutex
	err     error
}

// Dial runs the handshake and Apple account authentication on conn, starts reading pictures,
// and returns once the server has sent its first screen description. The caller keeps no use
// of conn afterwards except through the Client.
func Dial(conn net.Conn, user, pass string) (*Client, error) {
	in := &countingReader{r: conn}
	c := &Client{conn: conn, in: in, r: bufio.NewReaderSize(in, 1<<20), changed: make(chan struct{}, 1), done: true}
	banner := make([]byte, 12)
	if _, err := io.ReadFull(c.r, banner); err != nil {
		return nil, fmt.Errorf("reading the server version: %w", err)
	}
	if string(banner[:4]) != "RFB " {
		return nil, fmt.Errorf("not a remote framebuffer server: %q", banner)
	}
	if err := c.write(banner); err != nil {
		return nil, err
	}
	n, err := c.r.ReadByte()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errors.New("the server refused: " + readReason(c.r))
	}
	types := make([]byte, n)
	if _, err := io.ReadFull(c.r, types); err != nil {
		return nil, err
	}
	if !contains(types, secApple) {
		return nil, fmt.Errorf("the server offers no Apple account login (types %v)", types)
	}
	if err := c.write([]byte{secApple}); err != nil {
		return nil, err
	}
	if err := authApple(conn, c.r, user, pass); err != nil {
		return nil, err
	}
	var res uint32
	if err := binary.Read(c.r, binary.BigEndian, &res); err != nil {
		return nil, err
	}
	if res != 0 {
		return nil, errors.New("authentication failed: " + readReason(c.r))
	}
	if err := c.write([]byte{1}); err != nil { // ClientInit: shared
		return nil, err
	}
	var si struct {
		W, H uint16
		PF   [16]byte
	}
	if err := binary.Read(c.r, binary.BigEndian, &si); err != nil {
		return nil, err
	}
	var nameLen uint32
	if err := binary.Read(c.r, binary.BigEndian, &nameLen); err != nil {
		return nil, err
	}
	if nameLen > 4096 {
		return nil, errors.New("unreasonable server name length")
	}
	name := make([]byte, nameLen)
	if _, err := io.ReadFull(c.r, name); err != nil {
		return nil, err
	}
	c.w, c.h, c.name = si.W, si.H, string(name)
	c.fb = newZRLE(int(si.W), int(si.H))

	// 32 bpp true colour, RGB888, little-endian; then the pictures this decoder understands.
	if err := c.write([]byte{0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0}); err != nil {
		return nil, err
	}
	encs := []int32{encZRLE, encCopyRect, encRaw, encDesktop, encCursor}
	msg := []byte{2, 0}
	msg = binary.BigEndian.AppendUint16(msg, uint16(len(encs)))
	for _, e := range encs {
		msg = binary.BigEndian.AppendUint32(msg, uint32(e))
	}
	if err := c.write(msg); err != nil {
		return nil, err
	}
	if err := c.request(false); err != nil {
		return nil, err
	}
	go c.readLoop()
	return c, nil
}

// Size is the width and height of the remote screen in pixels.
func (c *Client) Size() (int, int) { return int(c.w), int(c.h) }

// Name is the server's name for the screen.
func (c *Client) Name() string { return c.name }

// Err is why the connection ended, or nil while it is up.
func (c *Client) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err
}

// Close ends the connection.
func (c *Client) Close() {
	c.closing.Store(true)
	c.conn.Close()
}

// Updates counts the picture updates received so far.
func (c *Client) Updates() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.updates
}

// countingReader counts what arrives and notes when the last of it did.
type countingReader struct {
	r    io.Reader
	n    atomic.Int64
	last atomic.Int64 // unix nanoseconds
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.n.Add(int64(n))
		c.last.Store(time.Now().UnixNano())
	}
	return n, err
}

// Progress tells a picture that is still arriving from one that is not coming.
type Progress struct {
	Bytes     int64         // received since the connection was opened
	Updates   int           // complete picture updates
	Receiving bool          // an update has begun and is not complete
	Idle      time.Duration // since anything arrived
	Size      int64         // bytes of the update being received, else of the last one
	Took      time.Duration // how long that one has taken
}

// Progress says how the pictures are coming in. A picture is shown only once all of its update
// is here, which on a slow line takes seconds.
func (c *Client) Progress() Progress {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := Progress{Bytes: c.in.n.Load(), Updates: c.updates, Receiving: !c.done, Size: c.size, Took: c.took}
	if last := c.in.last.Load(); last != 0 {
		p.Idle = max(0, time.Since(time.Unix(0, last)))
	}
	if p.Receiving {
		p.Size, p.Took = p.Bytes-c.startedAt, time.Since(c.started)
	}
	return p
}

// consumed is how much was taken out of the buffer; only for the goroutine that reads.
func (c *Client) consumed() int64 { return c.in.n.Load() - int64(c.r.Buffered()) }

// Changed is signalled after each picture update (it never blocks the reader).
func (c *Client) Changed() <-chan struct{} { return c.changed }

// Lit is the fraction of sampled pixels that are not near-black: a blank screen is about 0.
func (c *Client) Lit() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fb.lit()
}

// Fingerprint is a cheap hash of sampled pixels, to see whether the picture changed.
func (c *Client) Fingerprint() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fb.fingerprint()
}

// Image returns a copy of the current picture.
func (c *Client) Image() *image.RGBA {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := image.NewRGBA(c.fb.fb.Bounds())
	copy(cp.Pix, c.fb.fb.Pix)
	return cp
}

// WritePNG writes the current picture.
func (c *Client) WritePNG(w io.Writer) error {
	c.mu.Lock()
	cp := image.NewRGBA(c.fb.fb.Bounds())
	copy(cp.Pix, c.fb.fb.Pix)
	c.mu.Unlock()
	return png.Encode(w, cp)
}

// Key sends one key event with an X11 key symbol.
func (c *Client) Key(sym uint32, down bool) error {
	b := []byte{4, 0, 0, 0}
	if down {
		b[1] = 1
	}
	return c.write(binary.BigEndian.AppendUint32(b, sym))
}

// Tap presses and releases a key.
func (c *Client) Tap(sym uint32) error {
	if err := c.Key(sym, true); err != nil {
		return err
	}
	return c.Key(sym, false)
}

// Type types printable ASCII text key by key (Shift is added for upper case and symbols). The
// text is never logged or kept. A short human-like gap between key events prevents macOS
// Screen Sharing / loginwindow from dropping back-to-back KeyEvents arriving in one TCP burst.
func (c *Client) Type(text string) error {
	for i, r := range text {
		if r < 0x20 || r > 0x7e {
			return fmt.Errorf("cannot type character %q (printable ASCII only)", r)
		}
		if i > 0 {
			time.Sleep(25 * time.Millisecond)
		}
		shift := needsShift(byte(r))
		if shift {
			if err := c.Key(0xffe1, true); err != nil {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := c.Key(uint32(r), true); err != nil {
			return err
		}
		time.Sleep(10 * time.Millisecond)
		if err := c.Key(uint32(r), false); err != nil {
			return err
		}
		if shift {
			time.Sleep(10 * time.Millisecond)
			if err := c.Key(0xffe1, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func needsShift(b byte) bool {
	return (b >= 'A' && b <= 'Z') || containsByte("~!@#$%^&*()_+{}|:\"<>?", b)
}

func containsByte(s string, b byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return true
		}
	}
	return false
}

// Pointer sends a pointer event (buttons is a bit mask, x and y are in remote pixels).
func (c *Client) Pointer(buttons byte, x, y int) error {
	b := []byte{5, buttons}
	b = binary.BigEndian.AppendUint16(b, uint16(x))
	b = binary.BigEndian.AppendUint16(b, uint16(y))
	return c.write(b)
}

func (c *Client) write(b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err := c.conn.Write(b)
	return err
}

// Refresh requests a full (non-incremental) framebuffer update from Screen Sharing.
// Needed when a sleeping/VM display wakes after the initial frame came back black.
func (c *Client) Refresh() error {
	return c.request(false)
}

func (c *Client) request(incremental bool) error {
	var b [10]byte
	b[0] = 3
	if incremental {
		b[1] = 1
	}
	binary.BigEndian.PutUint16(b[6:], c.w)
	binary.BigEndian.PutUint16(b[8:], c.h)
	return c.write(b[:])
}

func (c *Client) fail(err error) {
	if c.closing.Load() {
		err = nil
	}
	c.errMu.Lock()
	if c.err == nil && err != nil {
		c.err = err
	}
	c.errMu.Unlock()
}

func (c *Client) readLoop() {
	r := c.r
	for {
		t, err := r.ReadByte()
		if err != nil {
			c.fail(err)
			return
		}
		switch t {
		case 0: // framebuffer update
			c.mu.Lock()
			c.started, c.startedAt, c.done = time.Now(), c.consumed()-1, false
			c.mu.Unlock()
			var h struct {
				Pad  byte
				Rect uint16
			}
			if err := binary.Read(r, binary.BigEndian, &h); err != nil {
				c.fail(err)
				return
			}
			for i := 0; i < int(h.Rect); i++ {
				var rc struct {
					X, Y, W, H uint16
					Enc        int32
				}
				if err := binary.Read(r, binary.BigEndian, &rc); err != nil {
					c.fail(err)
					return
				}
				size := 0
				switch rc.Enc {
				case encRaw:
					size = int(rc.W) * int(rc.H) * 4
				case encCopyRect:
					size = 4
				case encZRLE:
					var l uint32
					if err := binary.Read(r, binary.BigEndian, &l); err != nil {
						c.fail(err)
						return
					}
					size = int(l)
				case encDesktop:
				case encCursor:
					size = int(rc.W)*int(rc.H)*4 + (int(rc.W)+7)/8*int(rc.H)
				default:
					c.fail(fmt.Errorf("unhandled encoding %d in a %dx%d rectangle", rc.Enc, rc.W, rc.H))
					return
				}
				if size < 0 || size > 64<<20 {
					c.fail(errors.New("unreasonable rectangle size"))
					return
				}
				data := make([]byte, size)
				if _, err := io.ReadFull(r, data); err != nil {
					c.fail(err)
					return
				}
				c.mu.Lock()
				var derr error
				switch rc.Enc {
				case encZRLE:
					derr = c.fb.rect(int(rc.X), int(rc.Y), int(rc.W), int(rc.H), data)
				case encRaw:
					c.fb.raw(int(rc.X), int(rc.Y), int(rc.W), int(rc.H), data)
				case encCopyRect:
					c.fb.copyRect(int(rc.X), int(rc.Y), int(rc.W), int(rc.H),
						int(binary.BigEndian.Uint16(data)), int(binary.BigEndian.Uint16(data[2:])))
				}
				c.mu.Unlock()
				if derr != nil {
					c.fail(derr)
					return
				}
			}
			c.mu.Lock()
			c.updates++
			c.done, c.size, c.took = true, c.consumed()-c.startedAt, time.Since(c.started)
			c.mu.Unlock()
			select {
			case c.changed <- struct{}{}:
			default:
			}
			if err := c.request(true); err != nil {
				c.fail(err)
				return
			}
		case 2: // bell
		case 3: // server cut text
			var h [7]byte
			if _, err := io.ReadFull(r, h[:]); err != nil {
				c.fail(err)
				return
			}
			if _, err := io.CopyN(io.Discard, r, int64(binary.BigEndian.Uint32(h[3:]))); err != nil {
				c.fail(err)
				return
			}
		default:
			c.fail(fmt.Errorf("unhandled server message type %d", t))
			return
		}
	}
}

// authApple is Apple's account login (security type 30): a Diffie-Hellman exchange, then the
// account name and password, 64 bytes each and padded with random bytes, sent AES-128
// encrypted with the MD5 of the shared secret.
func authApple(w io.Writer, r io.Reader, user, pass string) error {
	var hdr struct{ Gen, KeyLen uint16 }
	if err := binary.Read(r, binary.BigEndian, &hdr); err != nil {
		return err
	}
	k := int(hdr.KeyLen)
	if k == 0 || k > 512 {
		return fmt.Errorf("unexpected DH key length %d", k)
	}
	prime := make([]byte, k)
	serverPub := make([]byte, k)
	if _, err := io.ReadFull(r, prime); err != nil {
		return err
	}
	if _, err := io.ReadFull(r, serverPub); err != nil {
		return err
	}
	p := new(big.Int).SetBytes(prime)
	g := big.NewInt(int64(hdr.Gen))
	priv := make([]byte, k)
	if _, err := rand.Read(priv); err != nil {
		return err
	}
	x := new(big.Int).SetBytes(priv)
	pub := new(big.Int).Exp(g, x, p)
	shared := new(big.Int).Exp(new(big.Int).SetBytes(serverPub), x, p)
	key := md5.Sum(shared.FillBytes(make([]byte, k)))

	cred := make([]byte, 128)
	if _, err := rand.Read(cred); err != nil {
		return err
	}
	copy(cred[:64], zeroTerminated(user))
	copy(cred[64:], zeroTerminated(pass))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	for i := 0; i < len(cred); i += aes.BlockSize {
		block.Encrypt(cred[i:], cred[i:])
	}
	_, err = w.Write(append(cred, pub.FillBytes(make([]byte, k))...))
	return err
}

// zeroTerminated returns s plus a NUL, cut to 63 bytes; the rest of the 64-byte field keeps its
// random padding.
func zeroTerminated(s string) []byte {
	b := []byte(s)
	if len(b) > 63 {
		b = b[:63]
	}
	return append(b, 0)
}

func readReason(r io.Reader) string {
	var l uint32
	if binary.Read(r, binary.BigEndian, &l) != nil || l > 1024 {
		return "(no reason given)"
	}
	b := make([]byte, l)
	_, _ = io.ReadFull(r, b)
	return string(b)
}

func contains(b []byte, v byte) bool {
	for _, x := range b {
		if x == v {
			return true
		}
	}
	return false
}
