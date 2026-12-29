// What the hub's resolution and scale choices mean for a Mac.
// The two are independent, as they are for a remote Windows desktop:
//  - scale is the Mac's own display scaling ("looks like" size, as in System Settings > Displays): 100 % is one
//    pixel per point at the panel's own pixel size, 200 % is the usual retina setting. A Mac offers only a
//    handful of modes, so the nearest one is used. It changes how large things are, not the picture size.
//  - resolution is the size of the picture sent to this window (the longest edge in pixels); it never
//    changes the Mac's screen.
export interface MacMode { w: number; h: number }

/** The mode nearest to the one that scale asks for on a panel of this many pixels. */
export function modeForScale(modes: readonly MacMode[], panel: MacMode, scalePercent: number): MacMode | null {
  if (!modes.length || !(panel.w > 0) || !(panel.h > 0) || !(scalePercent > 0)) return null;
  const want = { w: (panel.w * 100) / scalePercent, h: (panel.h * 100) / scalePercent };
  let best = modes[0], bestDistance = Infinity;
  for (const m of modes) {
    const distance = Math.abs(Math.log(m.w / want.w)) + Math.abs(Math.log(m.h / want.h));
    if (distance < bestDistance) { best = m; bestDistance = distance; }
  }
  return best;
}

/** The scale in percent: the one chosen, else this window's own (so the Mac looks as large as local things). */
export const scalePercent = (choice: number | null, dpr: number): number => choice ?? Math.round(dpr * 100);

/** Match Windows per-monitor DPI steps, including the wider intervals above 250%. */
export function windowsScalePercent(choice: number | null, dpr: number): number {
  const wanted = scalePercent(choice, dpr);
  return [100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500].reduce(
    (best, step) => Math.abs(step - wanted) < Math.abs(best - wanted) ? step : best,
  );
}

/** Maximum virtual display pixel bounding box (4K UHD: 3840×2160 landscape, 2160×3840 portrait).
 *  Prevents macOS HiDPI 2× backing stores (e.g. 2560×1440 @ dpr=2 → 5120×2880) from exceeding a
 *  4K panel, distorting aspect ratio via independent clamping, or exceeding H.264 Level 5.2 limits. */
export const VIRTUAL_MAX_LONG = 3840;
export const VIRTUAL_MAX_SHORT = 2160;

/** Computes the virtual display pixel size [w, h], preserving aspect ratio inside the 4K bounding box. */
export function virtualDisplaySize(
  resolution: readonly [number, number] | null,
  area: { width: number; height: number },
  dpr: number,
): [number, number] {
  const { w, h } = fitDisplay(resolution, area, dpr);
  return [w, h];
}

function fitDisplay(resolution: readonly [number, number] | null, area: Area, dpr: number) {
  const scale = dpr > 0 ? dpr : 1;
  const rawW = resolution ? resolution[0] : area.width * scale;
  const rawH = resolution ? resolution[1] : area.height * scale;
  const landscape = rawW >= rawH;
  const maxW = landscape ? VIRTUAL_MAX_LONG : VIRTUAL_MAX_SHORT;
  const maxH = landscape ? VIRTUAL_MAX_SHORT : VIRTUAL_MAX_LONG;
  const factor = Math.min(1, maxW / rawW, maxH / rawH);
  const even = (v: number, min: number, max: number) =>
    Math.min(max, Math.max(min, Math.round(v / 2) * 2));
  return { w: even(rawW * factor, 320, maxW), h: even(rawH * factor, 200, maxH), factor };
}

type Area = { width: number; height: number };

/**
 * The area the remote desktop is sized for in the desktop client: this screen in full screen, not the
 * window. A window keeps the picture's shape and only scales it, so dragging it never changes the
 * remote resolution. What full screen really offers is remembered per screen, because it can be
 * smaller than the screen itself (the notch of a MacBook).
 */
export function fullScreenArea(
  area: Area, win: Area, screen: Area, dpr: number,
  memory: Pick<Storage, "getItem" | "setItem">,
  pixels?: readonly [number, number] | null,
): Area {
  const key = `calabi.remote.full.${screen.width}x${screen.height}@${dpr}`;
  if (win.width >= screen.width && win.height >= screen.height - 40) {
    // Undo CSS rounding only for a matching full-screen viewport. A snapshot
    // from the previous monitor can arrive during a move.
    if (pixels && Math.abs(area.width * dpr - pixels[0]) <= dpr * 2 &&
        Math.abs(area.height * dpr - pixels[1]) <= dpr * 2) {
      area = { width: pixels[0] / dpr, height: pixels[1] / dpr };
    }
    memory.setItem(key, `${area.width}x${area.height}`);
    return area;
  }
  const [width, height] = (memory.getItem(key) ?? "").split("x").map(Number);
  return width > 0 && height > 0 ? { width, height } : { width: screen.width, height: screen.height };
}

/** Above this long edge, choosing a size asks first. Hosts also start here until the controller says more. */
export const DEFAULT_STREAM_EDGE = 2560;

export type StreamMode = { width: number; height: number; fps: number };

/** True when the picture arriving is slower or smaller than what was chosen. */
export function streamShortfall(
  fps: number, resolution: readonly [number, number] | null, stream: StreamMode | null,
): boolean {
  if (!stream) return false;
  if (stream.fps < fps) return true;
  // A few pixels go to keeping the shape and even sizes.
  return !!resolution && Math.max(stream.width, stream.height) + 16 < Math.max(...resolution);
}

/** What to ask a Windows computer for: the same size as its made-up display, so the desktop is
 *  not shrunk on the way. Rounded up like streamEdge; 0 while there is nothing to measure. */
export function windowsStreamEdge(
  resolution: readonly [number, number] | null, area: { width: number; height: number }, dpr: number,
): number {
  if (!resolution && !(area.width && area.height)) return 0;
  return Math.min(VIRTUAL_MAX_LONG, streamEdge(resolution, area, dpr));
}

/** The longest edge of the picture to ask for: the chosen size's, else the window's own pixels (in steps of 160
 *  so that dragging the window does not restart the capture over and over). */
export function streamEdge(
  resolution: readonly [number, number] | null, window: { width: number; height: number }, dpr: number,
): number {
  const edge = resolution ? Math.max(resolution[0], resolution[1]) : Math.ceil((Math.max(window.width, window.height) * dpr) / 160) * 160;
  return Math.min(7680, Math.max(640, edge));
}

export function virtualDisplayRequest(
  resolution: readonly [number, number] | null, area: Area, dpr: number,
  choice: number | null, target: "windows" | "mac", monitorScale?: number | null,
) {
  const { w, h, factor } = fitDisplay(resolution, area, dpr);
  // Preserve the logical workspace when both settings follow the window.
  // Apply the fit before rounding to an OS scale, even on high-DPI screens.
  const localScale = monitorScale ?? dpr; // Browser or older desktop shell.
  const effectiveScale = resolution === null && choice === null && factor < 1
    ? Math.max(1, localScale * factor) : localScale;
  return target === "windows"
    ? { w, h: Math.max(320, h), scale: windowsScalePercent(choice, effectiveScale) }
    : { w, h, scale: Math.min(200, scalePercent(choice, effectiveScale)) };
}

export function windowsDisplayRequest(
  resolution: readonly [number, number] | null, area: { width: number; height: number },
  dpr: number, choice: number | null, hz: number, monitorScale?: number | null,
) {
  return { ...virtualDisplayRequest(resolution, area, dpr, choice, "windows", monitorScale), hz };
}

export function displayWarnings(info: Record<string, unknown>) {
  const own = info.virtual === false; // the computer's own screen, not a made-up one
  const warnings: { key: string; asked: number; got: number }[] = [];
  const hz = Number(info.requested_hz), actualHz = Number(info.refresh_hz) || 0;
  const scale = Number(info.requested_scale), actualScale = Number(info.actual_scale) || 0;
  if (hz > 0 && (!actualHz || actualHz < hz - 1)) {
    warnings.push({ key: own ? "screenRefreshShort" : actualHz ? "refreshShort" : "refreshUnknown", asked: hz, got: actualHz });
  }
  if (scale > 0 && actualScale !== scale) {
    warnings.push({ key: own ? "screenScaleFailed" : actualScale ? "scaleMismatch" : "scaleUnknown", asked: scale, got: actualScale });
  }
  return warnings;
}

/** A physical Windows screen as it should be; 0 for what it had before the session. */
export interface PhysicalRequest { id: number; w: number; h: number; scale: number }

/** What to send for the choices made, or null when nothing is to change. A screen is left alone until
 *  something is chosen for it, and put back when both choices are taken back. */
export function physicalRequest(
  last: PhysicalRequest | null, id: number, resolution: readonly [number, number] | null, scale: number | null,
): PhysicalRequest | null {
  const next = { id, w: resolution?.[0] ?? 0, h: resolution?.[1] ?? 0, scale: scale ?? 0 };
  const now = last?.id === id ? last : { id, w: 0, h: 0, scale: 0 };
  return next.w === now.w && next.h === now.h && next.scale === now.scale ? null : next;
}
