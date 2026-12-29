// Run with: node --test src/lib/macRemote.test.ts   (node >= 22 strips the types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { T, buttonPayload, decodeFrame, encodeFrame, failureKind, keyPayload, movePayload, scrollPayload, textPayload } from "./macRemote/protocol.ts";
import { avcC, parseVideo, splitNals, toAvcc } from "./macRemote/h264.ts";
import { macFlags, macKey, FLAG } from "./macRemote/keys.ts";
import { windowsDisplayRequest, displayWarnings, fullScreenArea, streamShortfall, virtualDisplaySize, windowsStreamEdge } from "./macRemote/displayFit.ts";
import { formatFrameRate } from "./macRemote/registry.ts";

test("a frame survives encode and decode, and a wrong length is refused", () => {
  const f = decodeFrame(encodeFrame(T.input, Uint8Array.of(1, 2, 3)));
  assert.equal(f?.type, T.input);
  assert.deepEqual([...f!.payload], [1, 2, 3]);
  const bad = encodeFrame(T.input, Uint8Array.of(1, 2, 3)); bad[4] = 9;
  assert.equal(decodeFrame(bad), null);
  assert.equal(decodeFrame(Uint8Array.of(1, 2)), null);
});

test("input payloads have the layout the Mac parses", () => {
  assert.deepEqual([...movePayload(1, 0, 1)], [1, 0, 0, 0, 1, 0, 0, 0xff, 0xff]);
  assert.deepEqual([...buttonPayload(2, 0.5, 0.5, 1, true, 2)], [2, 0, 0, 0, 2, 0x80, 0, 0x80, 0, 1, 1, 2]);
  assert.deepEqual([...scrollPayload(0, -3, true)], [3, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0xfd, 1]);
  const k = keyPayload(8, true, FLAG.command | FLAG.shift);
  assert.deepEqual([...k], [4, 0, 8, 1, 0, 0, 0, 0, 0, 0x12, 0, 0]);
  assert.deepEqual([...textPayload("你")], [5, 0xe4, 0xbd, 0xa0]);
  assert.equal(movePayload(1, -3, 7)[8], 0xff); // clamped
});

test("Annex B converts to length prefixed units without parameter sets", () => {
  const sps = Uint8Array.of(0x67, 0x64, 0x00, 0x28, 0xac), pps = Uint8Array.of(0x68, 0xee, 0x3c), idr = Uint8Array.of(0x65, 1, 2, 3, 4);
  const annexB = Uint8Array.of(0, 0, 0, 1, ...sps, 0, 0, 0, 1, ...pps, 0, 0, 1, ...idr);
  const units = splitNals(annexB);
  assert.deepEqual(units.map(u => u.length), [5, 3, 5]);
  assert.deepEqual([...toAvcc(units)], [0, 0, 0, 5, ...idr]);
  const d = avcC(sps, pps);
  assert.equal(d.length, 6 + 2 + 5 + 1 + 2 + 3);
  assert.deepEqual([...d.subarray(0, 4)], [1, 0x64, 0, 0x28]);

  const head = new Uint8Array(17); head[3] = 1; head[16] = 1;
  const v = parseVideo(Uint8Array.of(...head, ...annexB))!;
  assert.equal(v.key, true); assert.equal(v.display, 1);
  assert.equal(v.config?.codec, "avc1.640028");
  const delta = new Uint8Array(17);
  const dv = parseVideo(Uint8Array.of(...delta, 0, 0, 1, 0x41, 9, 9))!;
  assert.equal(dv.key, false); assert.equal(dv.config, undefined);
  assert.equal(parseVideo(new Uint8Array(5)), null);
});

test("Ctrl acts as Command for a Windows controller, and not otherwise", () => {
  assert.equal(macKey("ControlLeft", { ctrlAsCommand: true }), 55);
  assert.equal(macKey("ControlLeft", { ctrlAsCommand: false }), 59);
  assert.equal(macKey("KeyC", { ctrlAsCommand: true }), 8);
  assert.equal(macKey("Unidentified", { ctrlAsCommand: true }), undefined);
  const ev = { shiftKey: false, ctrlKey: true, altKey: false, metaKey: false, getModifierState: () => false };
  assert.equal(macFlags(ev, { ctrlAsCommand: true }), FLAG.command);
  assert.equal(macFlags(ev, { ctrlAsCommand: false }), FLAG.control);
});

test("failure codes lead to the right place", () => {
  assert.equal(failureKind("account_required"), "login");
  assert.equal(failureKind("login_failed"), "wrongPassword");
  assert.equal(failureKind("login_in_progress"), "handover");
  assert.equal(failureKind("refused"), "fix");
  assert.equal(failureKind("timeout"), "retry");
});

test("on a Mac, scale picks the display mode and resolution only sizes the picture", async () => {
  const { modeForScale, scalePercent, streamEdge, virtualDisplaySize, windowsScalePercent } = await import("./macRemote/displayFit.ts");
  const modes = [{ w: 2560, h: 1600 }, { w: 1920, h: 1200 }, { w: 1680, h: 1050 }, { w: 1440, h: 900 }, { w: 1280, h: 800 }];
  const panel = { w: 2880, h: 1800 };
  assert.deepEqual(modeForScale(modes, panel, 200), { w: 1440, h: 900 });
  assert.deepEqual(modeForScale(modes, panel, 150), { w: 1920, h: 1200 });
  assert.deepEqual(modeForScale(modes, panel, 250), { w: 1280, h: 800 });
  // Following the window, the scale is the window's own (a 1.5x screen asks for 150 %).
  assert.equal(windowsScalePercent(null, 2), 200);
  assert.equal(windowsScalePercent(125, 2), 125);
  assert.equal(windowsScalePercent(null, 0.8), 100);
  assert.equal(windowsScalePercent(280, 1), 300);
  assert.equal(scalePercent(null, 1.5), 150);
  assert.equal(scalePercent(125, 2), 125);
  assert.equal(modeForScale([], panel, 100), null);
  // The picture: the chosen size's long edge, or the window's own pixels in steps of 160.
  assert.equal(streamEdge([1920, 1080], { width: 800, height: 600 }, 2), 1920);
  assert.equal(streamEdge(null, { width: 1000, height: 700 }, 2), 2080);

  // macOS 4K panel set to "Looks like 2560x1440" (dpr=2 -> 5120x2880) must scale proportionally to 3840x2160,
  // never independently clamp width to 4096 while leaving height at 2880.
  assert.deepEqual(virtualDisplaySize(null, { width: 2560, height: 1440 }, 2), [3840, 2160]);
  assert.deepEqual(virtualDisplaySize(null, { width: 2560, height: 1380 }, 2), [3840, 2070]);
  assert.deepEqual(virtualDisplaySize(null, { width: 1920, height: 1080 }, 2), [3840, 2160]);
  assert.deepEqual(virtualDisplaySize(null, { width: 2560, height: 1440 }, 1), [2560, 1440]);
  assert.deepEqual(virtualDisplaySize(null, { width: 1440, height: 2560 }, 2), [2160, 3840]);
  assert.deepEqual(virtualDisplaySize([1920, 1080], { width: 2560, height: 1440 }, 2), [1920, 1080]);
});

test("the Mac's pointer shape is read and sized to the picture", async () => {
  const { parseCursor, cursorBox } = await import("./macRemote/cursor.ts");
  // The arrow as a real Mac sends it: 56x80 pixels, hot spot 10,10, 2 pixels per point.
  const w = 56, h = 80;
  const frame = new Uint8Array(10 + w * h * 4);
  new DataView(frame.buffer).setUint16(0, w); new DataView(frame.buffer).setUint16(2, h);
  new DataView(frame.buffer).setUint16(4, 10); new DataView(frame.buffer).setUint16(6, 10);
  new DataView(frame.buffer).setUint16(8, 200);
  const c = parseCursor(frame)!;
  assert.deepEqual([c.w, c.h, c.x, c.y, c.perPoint, c.rgba.length], [56, 80, 10, 10, 2, w * h * 4]);
  // One point shown as one CSS pixel: the arrow is 28x40, the hot spot 5,5.
  assert.deepEqual(cursorBox(c, 1), { w: 28, h: 40, x: 5, y: 5 });
  // A picture shown at 1.5 CSS pixels per point.
  assert.deepEqual(cursorBox(c, 1.5), { w: 42, h: 60, x: 8, y: 8 });
  // At most the 128 pixels a browser takes for a pointer image.
  assert.deepEqual(cursorBox(c, 10), { w: 90, h: 128, x: 16, y: 16 });
  assert.equal(cursorBox(c, 0), null);
  // Broken frames are ignored.
  assert.equal(parseCursor(frame.subarray(0, 50)), null);
  const bad = frame.slice(); new DataView(bad.buffer).setUint16(4, 60); // hot spot outside the image
  assert.equal(parseCursor(bad), null);
});

test("a picture slower or smaller than chosen is reported", () => {
  const at = (width: number, height: number, fps: number) => ({ width, height, fps });
  assert.equal(streamShortfall(120, null, null), false);
  assert.equal(streamShortfall(120, null, at(2560, 1440, 60)), true);
  assert.equal(streamShortfall(60, null, at(1920, 1080, 60)), false, "following the window has no size to miss");
  assert.equal(streamShortfall(60, [3840, 2160], at(2560, 1440, 60)), true);
  assert.equal(streamShortfall(60, [2880, 1800], at(2876, 1798, 60)), false);
});

test("the frame rate shows the agreed limit after what arrives", () => {
  assert.equal(formatFrameRate(null, 60), "—");
  assert.equal(formatFrameRate(59.84, 60), "59.8@60 fps");
  assert.equal(formatFrameRate(12, 120), "12.0@120 fps");
  assert.equal(formatFrameRate(30, undefined), "30.0 fps", "a host that sends no video_config");
});

test("a Windows picture is as large as its made-up display, up to 4K", () => {
  for (const area of [{ width: 1920, height: 1055 }, { width: 1280, height: 760 }, { width: 2560, height: 1400 }]) {
    const edge = windowsStreamEdge(null, area, 2);
    assert.ok(edge >= Math.max(...virtualDisplaySize(null, area, 2)) && edge <= 3840, `${area.width}: ${edge}`);
  }
  assert.equal(windowsStreamEdge(null, { width: 1920, height: 1055 }, 2), 3840);
  assert.equal(windowsStreamEdge([2560, 1440], { width: 1920, height: 1055 }, 2), 2560);
  assert.equal(windowsStreamEdge(null, { width: 0, height: 0 }, 2), 0);
});

test("the remote screen is sized for full screen, and a window does not change it", () => {
  const kept = new Map<string, string>();
  const memory = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => { kept.set(k, v); } };
  const screen = { width: 1512, height: 982 };
  const small = { width: 800, height: 500 };
  // Never full screen on this screen yet: the whole screen.
  assert.deepEqual(fullScreenArea(small, small, screen, 2, memory), screen);
  // Full screen below a notch is what gets asked for, and is remembered in the window afterwards.
  const full = { width: 1512, height: 945 };
  assert.deepEqual(fullScreenArea(full, full, screen, 2, memory), full);
  assert.deepEqual(fullScreenArea(small, small, screen, 2, memory), full);
  // Another screen has its own.
  assert.deepEqual(fullScreenArea(small, small, { width: 1920, height: 1080 }, 1, memory), { width: 1920, height: 1080 });
});

test("Windows hello includes physical pixels, selected refresh and DPI", () => {
  const area = { width: 1280, height: 720 };
  assert.deepEqual(windowsDisplayRequest(null, area, 1.5, null, 120),
    { w: 1920, h: 1080, hz: 120, scale: 150 });
  assert.deepEqual(windowsDisplayRequest([2560, 1440], area, 2, 125, 30),
    { w: 2560, h: 1440, hz: 30, scale: 125 });
});

test("desktop scaling uses monitor DPI independently of WebView text size", async () => {
  const { virtualDisplayRequest } = await import("./macRemote/displayFit.ts");
  const memory = { getItem: () => null, setItem: () => {} };
  const css = { width: 1670, height: 940 };
  const area = fullScreenArea(css, css, css, 1.15, memory, [1920, 1080]);
  assert.deepEqual(windowsDisplayRequest(null, area, 1.15, null, 60, 1),
    { w: 1920, h: 1080, scale: 100, hz: 60 });
  assert.deepEqual(fullScreenArea(css, css, css, 1.15, memory, [3840, 2160]), css);
  for (const target of ["windows", "mac"] as const) {
    assert.deepEqual(virtualDisplayRequest(null, area, 1.15, null, target, 1),
      { w: 1920, h: 1080, scale: 100 });
    assert.equal(virtualDisplayRequest(null, area, 1.15, 150, target, 1).scale, 150);
    assert.equal(virtualDisplayRequest([1920, 1080], area, 1.4375, null, target, 1.25).scale, 125);
    const fiveK = { width: 5120 / 2.3, height: 2880 / 2.3 };
    assert.deepEqual(virtualDisplayRequest(null, fiveK, 2.3, null, target, 2),
      { w: 3840, h: 2160, scale: 150 });
  }
  assert.equal(windowsDisplayRequest(null, area, 1.15, null, 60, null).scale, 125);
});

test("4K fitting preserves the logical desktop when both settings follow the window", async () => {
  const { virtualDisplayRequest } = await import("./macRemote/displayFit.ts");
  for (const [width, height, dpr, w, h, win, mac] of [
    [2560, 1440, 2, 3840, 2160, 150, 150],
    [3008, 1692, 2, 3840, 2160, 125, 128],
    [1440, 2560, 2, 2160, 3840, 150, 150],
    [1920, 1200, 2, 3456, 2160, 175, 180],
    [4096, 1152, 1.25, 3840, 1080, 100, 100],
    [1920, 1080, 2, 3840, 2160, 200, 200],
  ]) {
    const area = { width, height };
    assert.deepEqual(windowsDisplayRequest(null, area, dpr, null, 60), { w, h, scale: win, hz: 60 });
    assert.deepEqual(virtualDisplayRequest(null, area, dpr, null, "windows"), { w, h, scale: win });
    assert.deepEqual(virtualDisplayRequest(null, area, dpr, null, "mac"), { w, h, scale: mac });
  }
  const area = { width: 2560, height: 1440 };
  for (const target of ["windows", "mac"] as const) {
    assert.equal(virtualDisplayRequest(null, area, 2, 175, target).scale, 175);
    assert.equal(virtualDisplayRequest([5120, 2880], area, 2, null, target).scale, 200);
    assert.equal(virtualDisplayRequest([1920, 1080], area, 2, null, target).scale, 200);
  }
});

test("Windows display warnings distinguish pending, unreadable, mismatched and recovered", () => {
  assert.deepEqual(displayWarnings({}), []);
  const asked = { requested_hz: 120, requested_scale: 150 };
  assert.deepEqual(displayWarnings({ ...asked, refresh_hz: 0, actual_scale: 0 }).map(x => x.key),
    ["refreshUnknown", "scaleUnknown"]);
  assert.deepEqual(displayWarnings({ ...asked, refresh_hz: 60, actual_scale: 125 }), [
    { key: "refreshShort", asked: 120, got: 60 },
    { key: "scaleMismatch", asked: 150, got: 125 },
  ]);
  assert.deepEqual(displayWarnings({ ...asked, refresh_hz: 119, actual_scale: 150 }), []);
  assert.deepEqual(displayWarnings({ ...asked, virtual: false, refresh_hz: 60, actual_scale: 0 }).map(x => x.key),
    ["screenRefreshShort", "screenScaleFailed"]);
  assert.deepEqual(displayWarnings({ virtual: false, requested_hz: 0, refresh_hz: 0, requested_scale: 0, actual_scale: 0 }), []);
});
