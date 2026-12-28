// The Mac's pointer, drawn by this page. The picture leaves the
// pointer out and the Mac hides it on its own screens; it sends the pointer's shape when it changes, and
// the page shows that shape as its own pointer, so the pointer moves with the hand instead of trailing.

export interface MacCursor {
  w: number; h: number;      // pixels of the image (0 when hidden)
  x: number; y: number;      // hot spot, pixels of the image
  perPoint: number;          // image pixels per Mac point
  rgba: Uint8ClampedArray;   // w x h RGBA, not premultiplied
  hidden?: boolean;          // true when remote host explicitly hid the cursor or composited it in video
}

/** Reads a pointer-shape frame: u16 w, u16 h, u16 hot x, u16 hot y, u16 pixels per point x 100, RGBA (big endian).
 *  A 10-byte all-zero payload (w=0, h=0) means the remote cursor is hidden. */
export function parseCursor(p: Uint8Array): MacCursor | null {
  if (p.length < 10) return null;
  const v = new DataView(p.buffer, p.byteOffset, 10);
  const w = v.getUint16(0), h = v.getUint16(2), x = v.getUint16(4), y = v.getUint16(6), perPoint = v.getUint16(8) / 100;
  if (w === 0 && h === 0 && p.length === 10) {
    return { w: 0, h: 0, x: 0, y: 0, perPoint: 1, rgba: new Uint8ClampedArray(0), hidden: true };
  }
  if (!w || !h || w > 128 || h > 128 || x >= w || y >= h || !(perPoint > 0) || p.length !== 10 + w * h * 4) return null;
  return { w, h, x, y, perPoint, rgba: new Uint8ClampedArray(p.buffer, p.byteOffset + 10, w * h * 4) };
}

/** The pointer's size on this page: `cssPerPoint` is how many CSS pixels one Mac point takes in the window.
 *  Browsers take pointer images up to 128 pixels. */
export function cursorBox(c: MacCursor, cssPerPoint: number): { w: number; h: number; x: number; y: number } | null {
  if (!(cssPerPoint > 0)) return null;
  const k = Math.min(cssPerPoint / c.perPoint, 128 / c.w, 128 / c.h);
  const w = Math.max(1, Math.round(c.w * k)), h = Math.max(1, Math.round(c.h * k));
  return { w, h, x: Math.min(w - 1, Math.round(c.x * k)), y: Math.min(h - 1, Math.round(c.y * k)) };
}

/** A CSS `cursor` value for the shape at that size (the default arrow when it cannot be made). */
export function cursorCss(c: MacCursor, cssPerPoint: number): string {
  if (c.hidden) return "none";
  const box = cursorBox(c, cssPerPoint);
  if (!box) return "default";
  const src = document.createElement("canvas");
  src.width = c.w; src.height = c.h;
  src.getContext("2d")?.putImageData(new ImageData(new Uint8ClampedArray(c.rgba), c.w, c.h), 0, 0);
  const out = document.createElement("canvas");
  out.width = box.w; out.height = box.h;
  const ctx = out.getContext("2d");
  if (!ctx) return "default";
  ctx.imageSmoothingQuality = "high";
  ctx.drawImage(src, 0, 0, box.w, box.h);
  return `url(${out.toDataURL()}) ${box.x} ${box.y}, default`;
}
