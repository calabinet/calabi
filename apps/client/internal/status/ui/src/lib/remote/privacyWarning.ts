// The main window and the workspace share an origin. Store only the warning,
// never the remote account or connection details. The session also warns inline.
export const privacyWarningKey = "calabi_win_remote_lock_unconfirmed";

export function recordPrivacyWarning() {
  try { localStorage.setItem(privacyWarningKey, String(Date.now())); } catch { /* storage disabled */ }
}

export function hasPrivacyWarning() {
  try { return !!localStorage.getItem(privacyWarningKey); } catch { return false; }
}
