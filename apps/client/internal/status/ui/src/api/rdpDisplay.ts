// The size of a remote desktop: a width and height from the
// shell's list, or neither to follow the window. Goes through the same `remote_workspace` command.
type Native = Window & { __TAURI_INTERNALS__?: { invoke<T>(command: string, args?: unknown): Promise<T> } };

export const RDP_RESOLUTIONS: ReadonlyArray<readonly [number, number]> =
  [[1280, 720], [1366, 768], [1600, 900], [1920, 1080], [2560, 1440]];

export const rdpResolution = (id: string, size: readonly [number, number] | null): Promise<void> => {
  const invoke = (window as Native).__TAURI_INTERNALS__?.invoke;
  if (!invoke) return Promise.reject(new Error("Not running in the desktop client"));
  return invoke<void>("remote_workspace", { request: { op: "rdp_resolution", id, width: size?.[0] ?? null, height: size?.[1] ?? null } });
};

// The scale of a remote desktop in percent (the size of its text and icons; the whole picture stays in view),
// or null to follow the window's own scale.
export const RDP_SCALES: ReadonlyArray<number> = [100, 125, 150, 175, 200];

export const rdpScale = (id: string, scale: number | null): Promise<void> => {
  const invoke = (window as Native).__TAURI_INTERNALS__?.invoke;
  if (!invoke) return Promise.reject(new Error("Not running in the desktop client"));
  return invoke<void>("remote_workspace", { request: { op: "rdp_scale", id, scale } });
};

/** The sizes worth offering on this screen: those that fit its pixels (a larger desktop is only shrunk to fit),
 *  plus the screen's own size when it is larger than every listed one. The one in use is always kept. */
export function resolutionsFor(
  screenWidth: number, screenHeight: number, current?: readonly [number, number] | null,
): Array<readonly [number, number]> {
  const out = RDP_RESOLUTIONS.filter(([w, h]) => w <= screenWidth && h <= screenHeight);
  const [sw, sh] = [Math.round(screenWidth), Math.round(screenHeight)];
  const biggest = RDP_RESOLUTIONS[RDP_RESOLUTIONS.length - 1];
  if (sw > biggest[0] && sw <= 4096 && sh <= 4096 && sw * sh <= 32 * 1024 * 1024 && sh >= 480) out.push([sw, sh]);
  if (current && !out.some(([w, h]) => w === current[0] && h === current[1])) out.push(current);
  return out.sort((a, b) => a[0] * a[1] - b[0] * b[1]);
}
