// Pure helpers for browser-mode (!embedded) explicit paste handling in MacSession.
// Separated from React/DOM so node:test can verify shortcut matching and fallback passthrough.

export interface PasteKeyLike {
  code: string;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
  shiftKey: boolean;
}

export interface BrowserClipboardLike {
  getData(format: string): string;
  files: ArrayLike<{ type: string; arrayBuffer(): Promise<ArrayBuffer> }>;
}

export type BrowserPasteAction =
  | { kind: "text"; text: string }
  | { kind: "png"; file: { type: string; arrayBuffer(): Promise<ArrayBuffer> } }
  | { kind: "passthrough" };

/**
 * Only intercept the platform's exact browser paste shortcut so unrelated combos
 * (Ctrl+Shift+V, macOS Ctrl+V, Windows Meta+V) are forwarded straight to the remote host.
 */
export function isBrowserPasteShortcut(e: PasteKeyLike, isMac: boolean): boolean {
  if (e.code !== "KeyV" || e.altKey || e.shiftKey) return false;
  return isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
}

/**
 * Decides what to offer from a trusted browser paste event before forwarding the KeyV shortcut.
 * Returns "passthrough" when the local browser clipboard has neither text nor an allowed PNG
 * (e.g., empty local clipboard or a file/object copied inside the remote desktop itself).
 */
export function resolveBrowserPasteAction(
  data: BrowserClipboardLike,
  allowImage: boolean,
): BrowserPasteAction {
  const text = data.getData("text/plain");
  if (text) return { kind: "text", text };
  if (allowImage) {
    for (let i = 0; i < data.files.length; i++) {
      const f = data.files[i];
      if (f && f.type === "image/png") return { kind: "png", file: f };
    }
  }
  return { kind: "passthrough" };
}
