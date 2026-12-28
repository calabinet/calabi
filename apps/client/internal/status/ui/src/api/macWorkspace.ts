// Requests a Mac session makes of the remote workspace.
// They go through the same `remote_workspace` command as the other sessions' requests.
type Native = Window & { __TAURI_INTERNALS__?: { invoke<T>(command: string, args?: unknown): Promise<T> } };

export type MacWorkspaceRequest =
  | { op: "mac_ready" | "close"; id: string }
  | { op: "aspect_lock"; id: string; width: number | null; height: number | null }
  | { op: "mac_login_open"; id: string; name: string; account: string }
  | { op: "mac_record"; id: string; name: string; account: string }
  | { op: "mac_preview"; id: string; account: string; pixels: string }
  | { op: "mac_clipboard_read"; id: string }
  | { op: "mac_clipboard_write"; id: string; text: string }
  | { op: "mac_clipboard_read_image"; id: string }
  | { op: "mac_clipboard_write_image"; id: string; data: string }
  | { op: "mac_files_offer"; id: string }
  | { op: "mac_files_read"; id: string; offer: string; index: number; offset: number; count: number }
  | { op: "mac_paste_offer"; id: string; offer: string; files: { name: string; size: number }[] }
  | { op: "mac_paste_wants"; id: string; offer: string }
  | { op: "mac_paste_data"; id: string; offer: string; index: number; offset: number; status: number; data: string }
  | { op: "mac_login_next" }
  | { op: "mac_login_reply"; reply: string };

export const macWorkspace = <T = void>(request: MacWorkspaceRequest): Promise<T> => {
  const invoke = (window as Native).__TAURI_INTERNALS__?.invoke;
  if (!invoke) return Promise.reject(new Error("Not running in the desktop client"));
  return invoke<T>("remote_workspace", { request });
};
