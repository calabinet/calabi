// Ctrl+Alt+Del cannot be typed to a remote computer: the controller's own system takes it (and a Mac
// keyboard has no such chord). On a locked Windows computer Ctrl+Shift+Del stands for it. Only there,
// so that the combination keeps its usual meaning on the desktop.
type KeyLike = { code: string; ctrlKey: boolean; shiftKey: boolean; altKey: boolean; metaKey: boolean };

export function isSasShortcut(e: KeyLike, isMac: boolean): boolean {
  // The Mac's "delete" key is Backspace; forward delete needs Fn.
  const del = e.code === "Delete" || (isMac && e.code === "Backspace");
  // Ctrl+Alt+Del too, where the controller's own system lets it through (a Mac: Control+Option+Delete).
  if (e.altKey) return del && e.ctrlKey && !e.shiftKey && !e.metaKey;
  if (!e.shiftKey || !del) return false;
  return isMac ? e.ctrlKey || e.metaKey : e.ctrlKey && !e.metaKey;
}
