import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Alert, Button, Checkbox, Input, Modal, Space, Spin, Switch } from "antd";
import { useTranslation } from "react-i18next";
import "./MacSession.css";
import { freshLocalToken } from "../api/client";
import { fileAction } from "../api/files";
import { macWorkspace } from "../api/macWorkspace";
import { modeForScale, scalePercent, streamEdge, windowsStreamEdge, virtualDisplayRequest, windowsDisplayRequest, fullScreenArea, physicalRequest, type PhysicalRequest } from "../lib/macRemote/displayFit";
import { cursorCss } from "../lib/macRemote/cursor";
import { notifyMacControls, registerMacControls, registerMacStats, type MacControls } from "../lib/macRemote/registry";
import { nativeAssist } from "./AssistSession";
import { MacSession as Session, endedReasonKey, signInStep, type Host } from "../lib/macRemote/session";
import { buttonPayload, keyHidPayload, keyPayload, movePayload, scrollPayload, textPayload } from "../lib/macRemote/protocol";
import { keyUp, translateKey, type Mods } from "../lib/macRemote/keys";
import { recordPrivacyWarning } from "../lib/remote/privacyWarning";
import { WinKeyMapper } from "../lib/remote/winKeys";
import { toLocalText } from "../lib/macRemote/clipboard";
import { isBrowserPasteShortcut, resolveBrowserPasteAction } from "../lib/macRemote/browserPaste";
import { isSasShortcut } from "../lib/macRemote/sasShortcut";
import { AudioPlayer } from "../lib/macRemote/audio";
import type { FileListing, PasteReply } from "../lib/macRemote/session";

/** Base64 from the desktop client to bytes. */
function toBase64(bytes: Uint8Array): string {
  let raw = "";
  for (let i = 0; i < bytes.length; i += 0x8000) raw += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(raw);
}

function fromBase64(text: string): Uint8Array {
  const raw = atob(text);
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}

const ACCOUNT_KEY = "calabi_mac_remote_account";
// The account last signed in with is remembered per Mac, the last one overall as the fallback.
const accountOf = (peer: string) => localStorage.getItem(`${ACCOUNT_KEY}/${peer}`) ?? localStorage.getItem(ACCOUNT_KEY) ?? "";
const rememberAccount = (peer: string, account: string) => {
  localStorage.setItem(ACCOUNT_KEY, account);
  localStorage.setItem(`${ACCOUNT_KEY}/${peer}`, account);
};
const HEX = Array.from({ length: 256 }, (_, i) => i.toString(16).padStart(2, "0"));
const CTRL_KEY = "calabi_mac_remote_ctrl_as_cmd";
const WIN_MAC_CTRL_KEY = "calabi_win_remote_mac_as_ctrl";
const FPS_KEY = "calabi_mac_remote_fps";
const WIN_FPS_KEY = "calabi_win_remote_fps";
const CODEC_KEY = "calabi_mac_remote_codec";
const FPS_OPTIONS = [30, 60, 120] as const;
const CODEC_OPTIONS = ["auto", "hevc", "h264", "av1"] as const;
type CodecPref = (typeof CODEC_OPTIONS)[number];
const sanitizeFps = (raw: number): number => (FPS_OPTIONS.includes(raw as 30 | 60 | 120) ? raw : 60);
const sanitizeCodecPref = (raw: string | null): CodecPref =>
  (CODEC_OPTIONS.includes(raw as CodecPref) ? (raw as CodecPref) : "auto");
function codecBitrateFactor(codec: string): number {
  if (codec === "hevc") return 0.7;
  if (codec === "av1") return 0.55;
  return 1;
}
function autoBitrateFor(fps: number, resolution: [number, number] | null, area: { width: number; height: number }, dpr: number, codec = "h264"): number {
  const edge = resolution ? Math.max(resolution[0], resolution[1]) : Math.max(area.width * dpr, area.height * dpr);
  let base: number;
  if (edge > 0 && edge <= 1000) base = fps >= 120 ? 6_000_000 : fps >= 60 ? 4_000_000 : 3_000_000;
  else if (edge > 0 && edge <= 1400) base = fps >= 120 ? 10_000_000 : fps >= 60 ? 6_000_000 : 4_000_000;
  else if (edge > 2200) base = fps >= 120 ? 35_000_000 : fps >= 60 ? 20_000_000 : 10_000_000;
  else base = fps >= 120 ? 20_000_000 : fps >= 60 ? 12_000_000 : 6_000_000;
  return Math.max(200_000, Math.round((base * codecBitrateFactor(codec)) / 100_000) * 100_000);
}
const isWindows = () => /Win/i.test(navigator.platform || navigator.userAgent);
const isMacController = () => /Mac|iPhone|iPad/i.test(navigator.platform || navigator.userAgent);

// The window of one Mac remote login: the picture, the
// keyboard and mouse, and the steps around them. All the connection logic is in lib/macRemote.
//
// In the desktop client the window is the remote workspace (the same one the Windows and SSH sessions
// use): `embedded` gives the session's id, whether it is the one in front, and where to hand the
// thumbnail. The workspace's hub then does full screen, closing and the connection info.
export default function MacSession({ peer, name, targetOS = "darwin", embedded: embeddedProp, active = true, onPreview, monitorScale, fullscreenPixels }: {
  peer: string; name: string;
  monitorScale?: number | null;
  fullscreenPixels?: [number, number] | null;
  targetOS?: "darwin" | "windows";
  embedded?: { id: string };
  active?: boolean;
  onPreview?: (id: string, image: string) => void;
}) {
  const isWinTarget = targetOS === "windows";
  // The workspace hands a new object on every render: keep one per session id.
  const embedded = useMemo(() => (embeddedProp ? { id: embeddedProp.id } : undefined), [embeddedProp?.id]); // eslint-disable-line react-hooks/exhaustive-deps
  const { t } = useTranslation();
  const [, bump] = useState(0);
  const canvas = useRef<HTMLCanvasElement>(null);
  const stage = useRef<HTMLDivElement>(null);
  const root = useRef<HTMLElement>(null);
  const capture = useRef<HTMLInputElement>(null);
  const [area, setArea] = useState({ width: 0, height: 0 });
  const [size, setSize] = useState({ w: 0, h: 0 });
  const [fullscreen, setFullscreen] = useState(false);
  // In the Windows desktop app the sign-in is a native dialog of its own; elsewhere (or if that
  // cannot be shown) it is the dialog inside this window.
  const [nativeOff, setNativeOff] = useState(false);
    const [unlockOpen, setUnlockOpen] = useState(false);
  const [unlockPw, setUnlockPw] = useState("");
  const [account, setAccount] = useState(() => accountOf(peer));
  const [password, setPassword] = useState("");
  const [playAudio, setPlayAudio] = useState(false); // like the Windows sign-in: off unless ticked
  const [allowFiles, setAllowFiles] = useState(true); // Windows remote file copy: on by default
  // Like a remote Windows desktop: a chosen resolution and scale, or null to follow the window.
  const [resolution, setResolution] = useState<[number, number] | null>(null);
  const [scaleChoice, setScaleChoice] = useState<number | null>(null);
  const fpsKey = isWinTarget ? WIN_FPS_KEY : FPS_KEY;
  const [fps, setFpsState] = useState<number>(() => sanitizeFps(Number(localStorage.getItem(fpsKey))));
  const setFps = useCallback((next: number) => {
    const clean = sanitizeFps(next);
    setFpsState(clean);
    localStorage.setItem(fpsKey, String(clean));
  }, [fpsKey, isWinTarget]);
  const [videoPref, setVideoPrefState] = useState<CodecPref>(() => sanitizeCodecPref(localStorage.getItem(CODEC_KEY)));
  const ctrlStorageKey = isWinTarget ? WIN_MAC_CTRL_KEY : CTRL_KEY;
  const [ctrlAsCmd, setCtrlAsCmd] = useState(() => {
    if (isWinTarget) {
      if (!isMacController()) return false;
      const v = localStorage.getItem(WIN_MAC_CTRL_KEY);
      return v === null ? true : v === "1";
    }
    if (isMacController()) return false;
    const v = localStorage.getItem(CTRL_KEY);
    return v === null ? true : v === "1";
  });
  const ctrlRef = useRef(ctrlAsCmd);
  ctrlRef.current = isWinTarget
    ? (isMacController() ? ctrlAsCmd : false)
    : (isMacController() ? false : ctrlAsCmd);

  // Text and PNG images copied on the Mac go to this computer's clipboard; set below, once `embedded` is known.
  const clipboardSink = useRef<(text: string) => void>(() => undefined);
  const clipboardImageSink = useRef<(png: Uint8Array) => void>(() => undefined);
  // The Mac's sound: one player per window, made when the browser can decode AAC.
  const player = useMemo(() => AudioPlayer.available() ? new AudioPlayer() : null, []);
  useEffect(() => () => player?.close(), [player]);
  const sizeNow = useRef<() => ReturnType<typeof windowsDisplayRequest> | null>(() => null);
  const host = useMemo<Host>(() => ({
    onClipboard: text => clipboardSink.current(text),
    onClipboardImage: png => clipboardImageSink.current(png),
    audio: player ? { configure: (c, r, n) => player.configure(c, r, n), push: f => player.push(f), stop: () => player.close() } : undefined,
    // Files are read by the desktop client; a page in a browser offers none.
    files: embedded ? {
      read: async (offer, index, offset, count) =>
        fromBase64(await macWorkspace<string>({ op: "mac_files_read", id: embedded.id, offer, index, offset, count })),
    } : undefined,
    // Files copied on the Mac go to Explorer (Windows) or Finder's CalabiRemoteFiles menu (macOS).
    paste: embedded && (isWindows() || isMacController()) ? {
      offer: async (offer, files) => {
        const r = await macWorkspace<{ ok?: boolean; error?: string }>({ op: "mac_paste_offer", id: embedded.id, offer, files });
        return r?.ok === true;
      },
      clear: async offer => { await macWorkspace({ op: "mac_paste_offer", id: embedded.id, offer, files: [] }); },
      wants: offer => macWorkspace<PasteReply>({ op: "mac_paste_wants", id: embedded.id, offer }),
      data: (offer, index, offset, status, bytes) =>
        macWorkspace<PasteReply>({ op: "mac_paste_data", id: embedded.id, offer, index, offset, status, data: toBase64(bytes) }),
    } : undefined,
    onState: () => {
      bump(n => n + 1);
      const c = canvas.current;
      if (c) setSize(s => (s.w === c.width && s.h === c.height ? s : { w: c.width, h: c.height }));
    },
    onPrivacyWarning: recordPrivacyWarning,
    canvas: () => canvas.current,
    token: freshLocalToken,
    targetOS,
    videoPreference: sanitizeCodecPref(localStorage.getItem(CODEC_KEY)),
    url: `${location.protocol === "https:" ? "wss" : "ws"}://${location.host}${isWinTarget ? "/v1/win-remote/connect" : "/v1/mac-remote/connect"}`,
    displaySize: () => sizeNow.current(),
    peer, name: "Calabi",
  }), [peer, player, embedded, targetOS, isWinTarget]);
  const session = useMemo(() => new Session(host), [host]);
  const view = session.view;
  // The hand-over's waiting time counts up on screen.
  useEffect(() => {
    if (view.k !== "handover" && !session.signingIn) return;
    const timer = window.setInterval(() => bump(n => n + 1), 1000);
    return () => window.clearInterval(timer);
  }, [view.k, session, session.signingIn]);

  // ---- clipboard text ------------------------------------------------------------------
  // Only the desktop shell can inspect native clipboard exclusion markers.
  // Browser export requires a trusted paste into the remote keyboard input.
  clipboardSink.current = (text: string) => {
    if (!active) return;
    const local = toLocalText(text, isWindows());
    void (embedded ? macWorkspace({ op: "mac_clipboard_write", id: embedded.id, text: local }) : navigator.clipboard.writeText(local)).catch(() => undefined);
  };
  clipboardImageSink.current = (png: Uint8Array) => {
    if (!active) return;
    if (embedded) {
      void macWorkspace({ op: "mac_clipboard_write_image", id: embedded.id, data: toBase64(png) }).catch(() => undefined);
    } else if (typeof ClipboardItem !== "undefined" && navigator.clipboard?.write) {
      const copy = new Uint8Array(png);
      void navigator.clipboard.write([new ClipboardItem({ "image/png": new Blob([copy], { type: "image/png" }) })]).catch(() => undefined);
    }
  };
  const browserPasteKey = useRef<{ mods: Mods & { repeat?: boolean }; timer: number } | null>(null);
  const clearBrowserPaste = () => {
    const pending = browserPasteKey.current;
    if (pending) {
      window.clearTimeout(pending.timer);
      browserPasteKey.current = null;
    }
  };
  const clipboardReady = view.k === "session" && session.clipboardOk && session.userReady && !session.locked;
  const clipboardEpoch = session.clipboardEpoch;
  const embeddedOfferRef = useRef<(() => Promise<void>) | null>(null);
  useEffect(() => {
    if (!clipboardReady || !active) {
      embeddedOfferRef.current = null;
      return;
    }
    let cancelled = false;
    const current = () => !cancelled && clipboardEpoch === session.clipboardEpoch && document.hasFocus();
    // Browsers cannot inspect native password-manager markers. Only accept an explicit paste.
    if (!embedded) {
      embeddedOfferRef.current = null;
      const paste = (ev: ClipboardEvent) => {
        if (!ev.isTrusted || ev.target !== capture.current || !current() || !ev.clipboardData) return;
        ev.preventDefault();
        const pending = browserPasteKey.current;
        clearBrowserPaste();
        const pasteKey = () => {
          if (pending && current() && !session.inputPaused) {
            sendCode("KeyV", true, pending.mods);
            sendCode("KeyV", false, pending.mods);
          }
        };
        const action = resolveBrowserPasteAction(ev.clipboardData, session.clipboardImageOk);
        if (action.kind === "text") {
          session.offerClipboard(action.text);
          pasteKey();
          return;
        }
        if (action.kind === "png") {
          void action.file.arrayBuffer().then(b => {
            if (current()) {
              session.offerClipboardImage(new Uint8Array(b));
              pasteKey();
            }
          }).catch(() => { pasteKey(); });
          return;
        }
        pasteKey();
      };
      window.addEventListener("paste", paste);
      return () => { cancelled = true; clearBrowserPaste(); window.removeEventListener("paste", paste); };
    }
    let inflight: Promise<void> | null = null;
    const offer = (): Promise<void> => {
      if (inflight) return inflight;
      if (!current()) return Promise.resolve();
      const job = (async () => {
        try {
          if (session.filesOk) {
            const r = await macWorkspace<{ offer?: string; files?: FileListing["files"]; error?: string }>({ op: "mac_files_offer", id: embedded.id });
            if (!current()) return;
            if (r.offer && r.files) { session.offerFiles({ offer: r.offer, files: r.files }); return; }
            session.offerFiles(null);
            if (r.error) { setFilesRefused(r.error); return; }
          }
          const text = await macWorkspace<string>({ op: "mac_clipboard_read", id: embedded.id });
          if (!current()) return;
          if (text) { session.offerClipboard(text); return; }
          if (session.clipboardImageOk) {
            const b64 = await macWorkspace<string>({ op: "mac_clipboard_read_image", id: embedded.id });
            if (current() && b64) session.offerClipboardImage(fromBase64(b64));
          }
        } catch { /* Clipboard inaccessible or focus changed. */ }
      })();
      inflight = job;
      return job.finally(() => { if (inflight === job) inflight = null; });
    };
    embeddedOfferRef.current = offer;
    void offer();
    window.addEventListener("focus", offer);
    // Poll while focused so macOS overlay screenshots (⌘⇧⌃4) that never blur the window still sync.
    const poll = window.setInterval(() => { if (current()) void offer(); }, 750);
    return () => {
      cancelled = true;
      if (embeddedOfferRef.current === offer) embeddedOfferRef.current = null;
      window.clearInterval(poll);
      window.removeEventListener("focus", offer);
    };
  }, [clipboardReady, clipboardEpoch, active, embedded, session]);

  useEffect(() => {
    const leave = () => session.disconnect();
    window.addEventListener("pagehide", leave);
    return () => { window.removeEventListener("pagehide", leave); session.disconnect(); };
  }, [session]);

  // Fit the picture into the window.
  useEffect(() => {
    const el = stage.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setArea({ width: e.contentRect.width, height: e.contentRect.height }));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const scale = size.w && size.h && area.width && area.height ? Math.min(area.width / size.w, area.height / size.h) : 0;
  const shown = (view.k === "session" || view.k === "login") && size.w > 0;
  // The Mac's pointer in the shape it has now, at the size the picture shows it. The login window
  // (the Mac's own screen sharing) draws its pointer into the picture, so the page's stays the plain arrow there.
  const shownDisplay = session.displays.find(d => d.id === session.display);
  const cssPerPoint = view.k === "session" && shownDisplay?.w && scale ? Math.round(Math.floor(size.w * scale) / shownDisplay.w * 100) / 100 : 0;
  const pointer = useMemo(() => {
    if (session.cursor?.hidden) return "none";
    return session.cursor && cssPerPoint ? cursorCss(session.cursor, cssPerPoint) : undefined;
  }, [session.cursor, cssPerPoint]);

  useEffect(() => {
    const on = () => setFullscreen(document.fullscreenElement === root.current);
    document.addEventListener("fullscreenchange", on);
    return () => document.removeEventListener("fullscreenchange", on);
  }, []);

  // ---- input --------------------------------------------------------------------------------
  const interactive = !session.inputPaused && !session.signingIn && (view.k === "session" || (view.k === "login" && view.phase === "manual"));
  const down = useRef(new Map<string, { code: number; flags: number }>());
  const winKeys = useRef(new WinKeyMapper());
  useEffect(() => {
    // The agent releases held input when capture is lost. Forget local
    // remappings too, so a later key-up cannot restore stale modifiers.
    if (isWinTarget && !interactive) winKeys.current.releaseAll();
  }, [isWinTarget, interactive]);
  const lastMove = useRef(0);

  const point = (e: { clientX: number; clientY: number }) => {
    const r = canvas.current!.getBoundingClientRect();
    return { x: (e.clientX - r.left) / r.width, y: (e.clientY - r.top) / r.height };
  };
  const disp = () => session.display || 0;
  const focusCapture = () => capture.current?.focus({ preventScroll: true });

  useEffect(() => {
    const c = canvas.current;
    if (!c) return;
    const wheel = (e: WheelEvent) => {
      if (!interactive) return;
      e.preventDefault();
      const px = e.deltaMode === 0;
      if (isWinTarget) {
        const k = px ? 1 : e.deltaMode === 1 ? 40 : 120;
        session.sendInput(scrollPayload(e.deltaX * k, -e.deltaY * k, px));
      } else {
        const k = px ? 1 : e.deltaMode === 1 ? 1 : 10;
        session.sendInput(scrollPayload(-e.deltaX * k, -e.deltaY * k, px));
      }
    };
    c.addEventListener("wheel", wheel, { passive: false });
    return () => c.removeEventListener("wheel", wheel);
  }, [interactive, session, shown, isWinTarget]);

  const onMove = (e: React.MouseEvent) => {
    if (!interactive) return;
    const now = performance.now();
    if (now - lastMove.current < 12) return;
    lastMove.current = now;
    const p = point(e);
    session.sendInput(movePayload(disp(), p.x, p.y));
  };
  const onButton = (e: React.MouseEvent, isDown: boolean) => {
    if (!interactive) return;
    e.preventDefault();
    focusCapture();
    const p = point(e);
    const button = e.button === 2 ? 1 : e.button === 1 ? 2 : isWinTarget && e.button === 3 ? 3 : isWinTarget && e.button === 4 ? 4 : 0;
    session.sendInput(buttonPayload(disp(), p.x, p.y, button, isDown, e.detail || 1));
  };

  const sendKey = (e: React.KeyboardEvent, isDown: boolean) => {
    if (!interactive) return;
    if (isWinTarget && session.locked && isSasShortcut(e, isMacController())) {
      e.preventDefault();
      if (isDown && !e.nativeEvent.repeat) {
        releaseAll(); // the modifiers already went down on the remote computer
        session.sendSystemAction("sas");
      }
      return;
    }
    // Text typed through an input method arrives at compositionend.
    if (e.nativeEvent.isComposing || e.key === "Process" || e.keyCode === 229) return;
    if (embedded && clipboardReady && isBrowserPasteShortcut(e, isMacController())) {
      // Ensure any just-captured local screenshot/text finishes syncing before KeyV hits the remote host.
      e.preventDefault();
      if (isDown && !e.nativeEvent.repeat) {
        const mods: Mods & { repeat?: boolean } = e.nativeEvent;
        const sync = embeddedOfferRef.current?.() ?? Promise.resolve();
        void Promise.race([sync, new Promise<void>(r => window.setTimeout(r, 800))]).finally(() => {
          if (!session.inputPaused && document.hasFocus()) {
            sendCode("KeyV", true, mods);
            sendCode("KeyV", false, mods);
          }
        });
      }
      return;
    }
    if (!embedded && clipboardReady && isBrowserPasteShortcut(e, isMacController())) {
      // Allow the browser to produce a trusted paste event before forwarding the shortcut.
      // Fallback timer ensures KeyV still reaches the remote desktop if the browser suppresses paste.
      if (isDown) {
        clearBrowserPaste();
        const mods: Mods & { repeat?: boolean } = e.nativeEvent;
        const timer = window.setTimeout(() => {
          const pending = browserPasteKey.current;
          if (!pending || pending.timer !== timer) return;
          browserPasteKey.current = null;
          if (!session.inputPaused && document.hasFocus()) {
            sendCode("KeyV", true, pending.mods);
            sendCode("KeyV", false, pending.mods);
          }
        }, 40);
        browserPasteKey.current = { mods, timer };
      }
      return;
    }
    if (sendCode(e.code, isDown, e.nativeEvent)) e.preventDefault();
  };
  // One key as the Mac gets it. True when the key is handled (the caller then keeps the browser from acting on it).
  // A key goes up as the Mac key it went down as, with the modifiers held now.
  const sendCode = (code: string, isDown: boolean, mods: Mods & { repeat?: boolean }): boolean => {
    if (isWinTarget) {
      const steps = isDown
        ? winKeys.current.keyDown(code, mods, ctrlRef.current)
        : winKeys.current.keyUp(code, mods, ctrlRef.current);
      if (steps === null) return false;
      for (const st of steps) session.sendInput(keyHidPayload(st.usage, st.down, st.modifiers));
      return true;
    }
    const pressed = down.current.get(code);
    const key = isDown ? translateKey(code, mods, ctrlRef.current) : pressed && keyUp(pressed, mods, ctrlRef.current);
    if (key === undefined) return !isDown && translateKey(code, mods, ctrlRef.current) !== undefined;
    if (isDown) down.current.set(code, key); else down.current.delete(code);
    session.sendInput(keyPayload(key.code, isDown, key.flags));
    return true;
  };
  const releaseAll = () => {
    clearBrowserPaste();
    if (isWinTarget) {
      for (const st of winKeys.current.releaseAll()) session.sendInput(keyHidPayload(st.usage, false, 0));
      return;
    }
    for (const key of down.current.values()) session.sendInput(keyPayload(key.code, false, 0));
    down.current.clear();
  };
  const lastText = useRef({ text: "", at: 0 });
  const sendText = (text: string) => {
    if (!text || !interactive) return;
    const now = performance.now();
    if (lastText.current.text === text && now - lastText.current.at < 250) return; // compositionend and input both fire for one commit
    lastText.current = { text, at: now };
    session.sendInput(textPayload(text));
  };

  // The sign-in window (the same native one the Windows remote login uses) stays up while the
  // login runs; this window stays hidden until it has worked (or has something to say).
  // A Windows computer is signed in to the same way, always from the shared workspace.
  const nativeLogin = (!isWinTarget || !!embedded) && nativeAssist() && !nativeOff;
  const dialogUp = useRef(false);
  const dialogGen = useRef(0);
  // In the workspace the session is brought to the front (and the window shown) once the login worked;
  // in its own window the window itself is hidden and shown.
  const showWindow = useCallback((visible: boolean) => {
    if (embedded) { if (visible) void macWorkspace({ op: "mac_ready", id: embedded.id }).catch(() => undefined); return; }
    if (nativeAssist()) void fileAction({ action: "mac_window", visible }).catch(() => undefined);
  }, [embedded]);
  type LoginReply = { account?: string; password?: string; audio?: boolean; files?: boolean; shown?: boolean; cancelled?: boolean };
  const loginOpen = useCallback((): Promise<LoginReply> => {
    const account = accountOf(peer);
    return embedded ? macWorkspace<LoginReply>({ op: "mac_login_open", id: embedded.id, name, account })
      : fileAction<LoginReply>({ action: "mac_login_open", name, account });
  }, [embedded, name]);
  const loginNext = useCallback((): Promise<LoginReply> => embedded ? macWorkspace<LoginReply>({ op: "mac_login_next" }) : fileAction<LoginReply>({ action: "mac_login_next" }), [embedded]);
  const loginReply = useCallback((reply: string) => (embedded ? macWorkspace({ op: "mac_login_reply", reply }) : fileAction({ action: "mac_login_reply", reply })).catch(() => undefined), [embedded]);
  const closeSession = useCallback(() => {
    if (embedded) void macWorkspace({ op: "close", id: embedded.id }).catch(() => undefined);
    else void fileAction({ action: "mac_close" }).catch(() => undefined);
  }, [embedded]);
  const finishNativeLogin = useCallback(() => {
    if (!dialogUp.current) return;
    dialogUp.current = false;
    dialogGen.current++;
    void Promise.resolve(loginReply("ok")).finally(() => showWindow(true));
  }, [loginReply, showWindow]);
  // The computer checks the password before its desktop is shown: the dialog stays until it has,
  // and says so there if it was wrong. A Mac always needs both; a Windows computer without them
  // is signed in to at its own lock screen.
  const submitDialog = useCallback((r: LoginReply) => {
    const who = r.account?.trim() ?? "";
    const signIn = !!who && !!r.password;
    if (r.cancelled || (!isWinTarget && !signIn)) { dialogUp.current = false; session.disconnect(); closeSession(); return; }
    if (who) rememberAccount(peer, who);
    void session.connect({ account: signIn ? who : "", password: signIn ? r.password! : "", auto: !isWinTarget, audio: r.audio === true, files: r.files === true });
    // An old macOS stops a hidden window's page, so the shell has brought the window up already.
    if (r.shown) finishNativeLogin();
  }, [session, peer, isWinTarget, closeSession, finishNativeLogin]);
  const refused = useRef<object | null>(null);
  useEffect(() => {
    if (!nativeLogin) return;
    if (view.k === "form" && !dialogUp.current) {
      dialogUp.current = true;
      const gen = ++dialogGen.current;
      showWindow(false);
      void loginOpen().then(r => {
        if (gen === dialogGen.current) submitDialog(r);
      }).catch(() => { dialogUp.current = false; setNativeOff(true); showWindow(true); });
      return;
    }
    if (!dialogUp.current) return;
    const step = signInStep(view);
    if (step === "refused" && refused.current !== view) {
      refused.current = view;
      const gen = dialogGen.current;
      void loginReply("auth");
      void loginNext().then(r => { if (gen === dialogGen.current && dialogUp.current) submitDialog(r); }).catch(() => undefined);
    } else if (step === "accepted") {
      finishNativeLogin();
    } else if (step === "failed") {
      // Not a password problem: the reason is shown in the session window.
      dialogUp.current = false;
      dialogGen.current++;
      void Promise.resolve(loginReply("dismiss")).finally(() => showWindow(true));
    }
  }, [view, nativeLogin, showWindow, loginOpen, loginNext, loginReply, submitDialog, finishNativeLogin]);
  // Without the native dialog the form is in this window, so the session has to be in front.
  useEffect(() => { if (embedded && !nativeLogin) showWindow(true); }, [embedded, nativeLogin, showWindow]);

  // The workspace's connection info and the thumbnail on the hub's card.
  // `embedded` is a new object on every render of the workspace: key the effects on its id, or the
  // timer below is restarted before it ever fires.
  const embeddedId = embedded?.id;
  const recorded = useRef(false);
  const savedAt = useRef(0);
  const previewRef = useRef(onPreview);
  previewRef.current = onPreview;
  useEffect(() => {
    if (!embeddedId) return;
    return registerMacStats(embeddedId, () => session.stats());
  }, [embeddedId, session]);
  // The controls of the former top bar live in the workspace's hub now.
  const controlsRef = useRef<MacControls>();
  const hostScreen = isWinTarget && !session.virtualOk ? session.displays.find(d => d.id === session.display) : undefined;
  controlsRef.current = {
    targetOS,
    ctrlAsCmd,
    displays: view.k === "session" ? session.displays.map(d => d.id) : [],
    display: session.display,
    resolution, setResolution, scale: scaleChoice, setScale: setScaleChoice,
    hostSizes: hostScreen?.sizes?.length ? hostScreen.sizes : undefined,
    hostScales: hostScreen?.sizes?.length ? hostScreen.scales ?? [] : undefined,
    fps, setFps,
    stream: session.streamMode,
    canDecode: (width, height, rate) => session.canDecode(width, height, rate),
    videoProtocol: session.videoProtocol,
    videoPreference: videoPref,
    activeCodec: session.videoCodec,
    codecFallback: session.videoFallbackNotice,
    setVideoPreference: pref => {
      const clean = sanitizeCodecPref(pref);
      const res = session.setVideoPreference(clean);
      if (res.ok) {
        setVideoPrefState(clean);
        localStorage.setItem(CODEC_KEY, clean);
      }
      return res;
    },
    getLogs: () => session.getDiagnosticLogs(),
    clearLogs: () => session.clearDiagnosticLogs(),
    logSummary: () => session.diagnosticSummary() + ` monitorScale=${monitorScale ?? "web"}`,
    // null while the host makes up its own display: then there is no real display mode to explain.
    mode: session.virtualOk ? null : session.displays.find(d => d.id === session.display)?.mode ?? null,
    setCtrlAsCmd: v => { setCtrlAsCmd(v); localStorage.setItem(ctrlStorageKey, v ? "1" : "0"); releaseAll(); },
    selectDisplay: id => { releaseAll(); session.selectDisplay(id); },
    sendSystemAction: isWinTarget ? action => session.sendSystemAction(action) : undefined,
    beforeClose: isWinTarget ? () => session.gracefulDisconnect() : undefined,
  };
  useEffect(() => {
    if (!embeddedId) return;
    return registerMacControls(embeddedId, () => controlsRef.current!);
  }, [embeddedId]);
  // Scale is the Mac's display mode; resolution is the size of the picture sent. Neither changes the other.
  // What is asked for is the same every time for the same inputs, so once it is in place nothing more is sent.
  const dm = session.displays.find(d => d.id === session.display);
  const modesKey = (dm?.modes ?? []).map(m => `${m.w}x${m.h}`).join(",");
  // Without a virtual screen a Windows computer's own screen is set, once something is chosen, and put back at the end.
  const physical = isWinTarget && view.k === "session" && !session.virtualOk && !!dm?.sizes?.length;
  const physicalAsked = useRef<PhysicalRequest | null>(null);
  useEffect(() => { if (view.k !== "session") physicalAsked.current = null; }, [view.k]);
  useEffect(() => {
    if (!physical) return;
    const last = physicalAsked.current;
    if (last && last.id !== session.display) {
      // The choices were for the screen that was shown until now.
      if (last.w || last.scale) session.setPhysicalDisplay({ id: last.id, w: 0, h: 0, scale: 0 });
      physicalAsked.current = null;
      setResolution(null);
      setScaleChoice(null);
      return;
    }
    const next = physicalRequest(last, session.display, resolution, scaleChoice);
    if (!next) return;
    physicalAsked.current = next;
    session.setPhysicalDisplay(next);
  }, [physical, session, session.display, resolution, scaleChoice]);
  const currentMode = dm?.mode ? `${dm.mode.w}x${dm.mode.h}` : "";
  // When the Mac can make up a display, resolution and scale are exactly what they are on a Windows desktop:
  // the desktop has the chosen pixels (or the window's own shape), and scale only changes how big things look.
  const virtualAsked = useRef<{ w: number; h: number; pct: number; hz: number } | null>(null);
  useEffect(() => { if (view.k !== "session") virtualAsked.current = null; }, [view.k]);
  // The desktop client sizes the remote screen, and the picture sent from it, for full screen
  // and lets the window scale it.
  const sizedArea = (dpr: number, measured = area) => embedded
    ? fullScreenArea(measured, { width: window.innerWidth, height: window.innerHeight }, window.screen, dpr, localStorage, fullscreenPixels)
    : measured;
  // Sent with the connection, worked out for the screen this window is on at that moment.
  sizeNow.current = () => {
    const dpr = window.devicePixelRatio || 1;
    // A fast connection can open before the first ResizeObserver callback.
    const measured = area.width && area.height ? area : {
      width: stage.current?.clientWidth || window.innerWidth,
      height: stage.current?.clientHeight || window.innerHeight,
    };
    const sized = sizedArea(dpr, measured);
    if (!resolution && (!sized.width || !sized.height)) return null;
    return windowsDisplayRequest(resolution, sized, dpr, scaleChoice, fps, monitorScale);
  };
  useEffect(() => {
    if (view.k !== "session" || !session.virtualOk || !area.width || !area.height) return;
    // The first request goes out at once (the Mac starts with its own screen shape, black bars on the sides);
    // later ones wait until the window has stopped changing, because each one rearranges the Mac's desktop.
    const timer = window.setTimeout(() => {
      const dpr = window.devicePixelRatio || 1;
      const { w, h, scale: pct } = virtualDisplayRequest(
        resolution, sizedArea(dpr), dpr, scaleChoice, isWinTarget ? "windows" : "mac", monitorScale,
      );
      const last = virtualAsked.current;
      // A few pixels of difference is not worth rearranging the Mac's desktop for.
      // Windows gives its made-up display the frame rate as refresh rate, so a new rate asks again.
      const hz = isWinTarget ? fps : 0;
      const same = last && last.hz === hz && last.pct === pct && (resolution ? last.w === w && last.h === h : Math.abs(last.w - w) < 16 && Math.abs(last.h - h) < 16);
      if (!same) { virtualAsked.current = { w, h, pct, hz }; session.setVirtualDisplay(w, h, pct); }
    }, virtualAsked.current ? 1200 : 150);
    return () => window.clearTimeout(timer);
  }, [view.k, session, session.virtualOk, resolution, scaleChoice, area.width, area.height, isWinTarget, fps, embedded,
    monitorScale, fullscreenPixels?.[0], fullscreenPixels?.[1]]);
  // The window keeps the shape of the picture, so scaling it leaves no bars.
  const inSession = view.k === "session";
  useEffect(() => {
    if (!embeddedId) return;
    const shaped = inSession && size.w > 0 && size.h > 0;
    void macWorkspace({ op: "aspect_lock", id: embeddedId, width: shaped ? size.w : null, height: shaped ? size.h : null }).catch(() => undefined);
  }, [embeddedId, inSession, size.w, size.h]);
  useEffect(() => {
    if (view.k !== "session" || session.virtualOk || !dm?.modes?.length || !dm.panel) return;
    const timer = window.setTimeout(() => {
      const target = modeForScale(dm.modes!, dm.panel!, scalePercent(scaleChoice, monitorScale ?? (window.devicePixelRatio || 1)));
      if (target && `${target.w}x${target.h}` !== currentMode) session.setDisplayMode(session.display, target.w, target.h);
    }, 800);
    return () => window.clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view.k, session, session.virtualOk, session.display, modesKey, currentMode, scaleChoice, monitorScale]);
  const sentConfig = useRef("");
  const lastFpsSent = useRef(0);
  const lastCodecSent = useRef("");
  useEffect(() => { if (view.k !== "session") { sentConfig.current = ""; lastFpsSent.current = 0; lastCodecSent.current = ""; } }, [view.k]);
  useEffect(() => {
    if (view.k !== "session") return;
    const dpr = window.devicePixelRatio || 1;
    const codec = session.videoCodec;
    // A made-up display is sized for full screen, so the picture is too; a real one follows the window.
    const sized = session.virtualOk && area.width && area.height ? sizedArea(dpr) : area;
    // A Windows computer is told the size also for a made-up display; it stops at 2560 otherwise.
    const edge = isWinTarget ? windowsStreamEdge(resolution, sized, dpr)
      : !session.virtualOk && area.width && area.height ? streamEdge(resolution, area, dpr) : 0;
    const bitrate = autoBitrateFor(fps, resolution, sized, dpr, codec);
    const key = `${fps}|${bitrate}|${edge}`;
    if (key === sentConfig.current) return;
    const immediate = sentConfig.current === "" || lastFpsSent.current !== fps || lastCodecSent.current !== codec;
    const timer = window.setTimeout(() => {
      sentConfig.current = key;
      lastFpsSent.current = fps;
      lastCodecSent.current = codec;
      session.setConfig(edge ? { fps, bitrate, max_edge: edge } : { fps, bitrate });
    }, immediate ? 0 : 800);
    return () => window.clearTimeout(timer);
  }, [view.k, session, session.virtualOk, session.videoCodec, fps, resolution, area.width, area.height,
    fullscreenPixels?.[0], fullscreenPixels?.[1]]);
  const controlsKey = [targetOS, session.displays.map(d => `${d.id}:${d.mode?.w}x${d.mode?.h}:${d.sizes?.join("/") ?? ""}:${d.scales?.join("/") ?? ""}`).join(","), resolution, scaleChoice, fps, videoPref, session.videoProtocol, session.videoCodec, session.videoFallbackNotice?.failedCodec ?? "", session.videoFallbackNotice?.reason ?? "", ctrlAsCmd, view.k, session.display, session.displays.map(d => d.id).join(",")].join("|");
  useEffect(() => { if (embeddedId) notifyMacControls(); }, [embeddedId, controlsKey]);
  useEffect(() => {
    if (!embeddedId) return;
    const thumb = document.createElement("canvas");
    thumb.width = 192; thumb.height = 108;
    const timer = window.setInterval(() => {
      const src = canvas.current;
      if (!src || !src.width || !src.height || !session.settled) return;
      const ctx = thumb.getContext("2d");
      if (!ctx) return;
      const scale = Math.min(thumb.width / src.width, thumb.height / src.height);
      ctx.fillStyle = "#080c16";
      ctx.fillRect(0, 0, thumb.width, thumb.height);
      ctx.drawImage(src, (thumb.width - src.width * scale) / 2, (thumb.height - src.height * scale) / 2, src.width * scale, src.height * scale);
      previewRef.current?.(embeddedId, thumb.toDataURL("image/jpeg", 0.65));
      // The first time the desktop shows, the login has worked: remember this computer in the
      // remote list. A Windows computer may be signed in already, with no account typed.
      {
        const account = accountOf(peer);
        if (!recorded.current && (account || isWinTarget)) {
          recorded.current = true;
          void macWorkspace({ op: "mac_record", id: embeddedId, name, account }).catch(() => { recorded.current = false; });
        }
        if (recorded.current && Date.now() - savedAt.current >= 10000) {
          savedAt.current = Date.now();
          const rgba = ctx.getImageData(0, 0, thumb.width, thumb.height).data;
          let pixels = HEX[thumb.width] + HEX[thumb.height];
          for (let i = 0; i < rgba.length; i++) pixels += HEX[rgba[i]];
          void macWorkspace({ op: "mac_preview", id: embeddedId, account, pixels }).catch(() => undefined);
        }
      }
    }, 2000); // the hub's card does not need a live picture
    return () => window.clearInterval(timer);
  }, [embeddedId, session, isWinTarget, name, peer]);

  // ---- actions ------------------------------------------------------------------------------
  const submitLogin = useCallback((auto: boolean) => {
    if (isWinTarget) {
      const trimmed = account.trim();
      if (trimmed && password) {
        rememberAccount(peer, trimmed);
        const pw = password;
        setPassword("");
        void session.connect({ account: trimmed, password: pw, auto: false, audio: playAudio, files: !!embedded && allowFiles, privacy: true });
      } else {
        setPassword("");
        void session.connect({ account: "", password: "", auto: false, audio: playAudio, files: !!embedded && allowFiles, privacy: true });
      }
      return;
    }
    if (!account.trim() || !password) return;
    rememberAccount(peer, account.trim());
    const pw = password;
    setPassword("");
    void session.connect({ account: account.trim(), password: pw, auto, audio: playAudio, files: !!embedded && allowFiles });
  }, [account, password, session, playAudio, allowFiles, isWinTarget, peer, embedded]);

  const submitUnlock = () => {
    if (!unlockPw) return;
    session.sendUnlock(unlockPw);
    setUnlockPw(""); setUnlockOpen(false);
  };
  const toggleFullscreen = () => {
    // In the desktop shell the window itself goes full screen; a browser uses the page API.
    if (nativeAssist()) {
      void fileAction({ action: "mac_window", enabled: !fullscreen }).then(() => setFullscreen(f => !f)).catch(() => undefined);
      return;
    }
    if (document.fullscreenElement) void document.exitFullscreen();
    else void root.current?.requestFullscreen?.();
  };

  const failureText = (code: string, _reason?: string) => {
    if (isWinTarget) {
      const winFix = t(`macRemote.win.fix.${code}`, { defaultValue: "" });
      if (winFix) return winFix;
      const winCode = t(`macRemote.win.codes.${code}`, { defaultValue: "" });
      if (winCode) return winCode;
    }
    if (t(`macRemote.fix.${code}`, { defaultValue: "" })) return t(`macRemote.fix.${code}`);
    const known = t(`macRemote.codes.${code}`, { defaultValue: "" });
    return known || t("macRemote.codes.other", { code });
  };

  const notice = session.unlockNotice;
  // A successful unlock needs no message (the desktop appearing says it); a failure shows a small toast for a few seconds.
  const [noticeGone, setNoticeGone] = useState(false);
  useEffect(() => {
    setNoticeGone(false);
    if (!notice || notice.ok) return;
    const timer = window.setTimeout(() => setNoticeGone(true), 5000);
    return () => window.clearTimeout(timer);
  }, [notice]);
  // Files to the Mac: progress while receiving, a short note when done, the reason when not.
  const [filesRefused, setFilesRefused] = useState<string | null>(null);
  // Files copied on the Mac that cannot be pasted here say why, in the same place.
  const macRefusal = session.macRefusal;
  useEffect(() => { if (macRefusal) setFilesRefused("mac_" + macRefusal.reason); }, [macRefusal]);
  useEffect(() => {
    if (!filesRefused) return;
    const timer = window.setTimeout(() => setFilesRefused(null), 6000);
    return () => window.clearTimeout(timer);
  }, [filesRefused]);
  const transfer = session.fileTransfer;
  const [transferGone, setTransferGone] = useState<string | null>(null);
  // Progress, and Cancel, are in the Calabi window the Mac shows; here only a failure is said.
  useEffect(() => setTransferGone(null), [transfer]);
  const showTransfer = view.k === "session" && transfer && transfer.state === "failed" && transferGone !== transfer.offer + transfer.state;
  // The sound notice stays until it is closed; a new one (another state) shows again.
  const [audioNoticeGone, setAudioNoticeGone] = useState(false);
  useEffect(() => setAudioNoticeGone(false), [session.audioNotice]);
  // Said once per reason, until it is closed: what the person does there can be seen.
  const [exposedGone, setExposedGone] = useState("");
  const exposed = isWinTarget && view.k === "session" && ["restart", "hdr", "unsupported"].includes(session.privacyExposed)
    && exposedGone !== session.privacyExposed ? session.privacyExposed : "";
  const [dismissedDisplay, dismissDisplay] = useState("");
  const displayMessage = session.displayNotices.map(({ key, asked, got }) =>
    t(`macRemote.win.${key}`, { asked, got })).join(" ");
  useEffect(() => { if (!displayMessage) dismissDisplay(""); }, [displayMessage]);
  // Windows security desktop / Winlogon lightweight bottom-center toast (auto-dismisses after 6s, never full-width banner).
  const errorNotice = session.errorNotice;
  const [errorNoticeGone, setErrorNoticeGone] = useState(0);
  useEffect(() => {
    if (!errorNotice) return;
    if (errorNotice.code === "no_display" || errorNotice.code === "capture_unavailable") return;
    const seq = errorNotice.seq;
    const timer = window.setTimeout(() => setErrorNoticeGone(seq), 6000);
    return () => window.clearTimeout(timer);
  }, [errorNotice]);
  // input_unavailable only says the desktop is changing over: not worth a message.
  const showErrorNotice = !!errorNotice && errorNotice.code !== "input_unavailable" && view.k === "session" && errorNoticeGone !== errorNotice.seq;

  const handleCloseStandalone = useCallback(() => {
    const finish = () => {
      if (nativeAssist()) void fileAction({ action: "mac_close" }).catch(() => undefined);
      else window.close();
    };
    if (isWinTarget && view.k === "session") {
      void session.gracefulDisconnect().then(res => {
        if (res.lockWarning) {
          window.alert(t(res.timedOut ? "macRemote.win.privacyLockTimeout" : "macRemote.win.privacyLockWarning"));
        }
        finish();
      });
      return;
    }
    session.disconnect();
    finish();
  }, [isWinTarget, view.k, session, t]);

  const handleReconnect = useCallback(() => {
    if (isWinTarget && view.k === "session") {
      void session.gracefulDisconnect().then(res => {
        if (!res.lockWarning) session.showForm();
      });
      return;
    }
    session.showForm();
  }, [isWinTarget, view.k, session]);
  // Web Audio starts only after the person has interacted with the page.
  useEffect(() => {
    if (!player) return;
    const wake = () => player.resume();
    window.addEventListener("pointerdown", wake, true);
    window.addEventListener("keydown", wake, true);
    return () => { window.removeEventListener("pointerdown", wake, true); window.removeEventListener("keydown", wake, true); };
  }, [player]);
  const lit = session.lit;
  const displays = session.displays;

  const Root = embedded ? "section" : "main";
  return <Root ref={root as never} className={"mac-session" + (fullscreen ? " mac-fullscreen" : "") + (embedded ? " mac-embedded remote-session" : "")} hidden={embedded ? !active : undefined}>
    {!embedded && <div className="mac-toolbar">
      <span className="mac-title">{t("macRemote.title", { name })}</span>
      {!isWinTarget && !isMacController() && <Space size={6}>
        <span>{t("macRemote.ctrlAsCmd")}</span>
        <Switch size="small" checked={ctrlAsCmd} onChange={v => { setCtrlAsCmd(v); localStorage.setItem(CTRL_KEY, v ? "1" : "0"); releaseAll(); }} />
      </Space>}
      {isWinTarget && isMacController() && <Space size={6}>
        <span>{t("macRemote.win.macAsCtrl")}</span>
        <Switch size="small" checked={ctrlAsCmd} onChange={v => { setCtrlAsCmd(v); localStorage.setItem(WIN_MAC_CTRL_KEY, v ? "1" : "0"); releaseAll(); }} />
      </Space>}
      {view.k === "session" && displays.length > 1 && displays.map((d, i) =>
        <Button key={d.id} size="small" type={session.display === d.id ? "primary" : "default"} onClick={() => { releaseAll(); session.selectDisplay(d.id); }}>{t("macRemote.display", { n: i + 1 })}</Button>)}
      {view.k === "session" && !isWinTarget && <Button size="small" onClick={() => setUnlockOpen(true)}>{t("macRemote.unlock")}</Button>}
      {view.k === "session" && isWinTarget && <>
        <Button size="small" onClick={() => session.sendSystemAction("sas")}>{t("macRemote.win.actionSas")}</Button>
        <Button size="small" onClick={() => session.sendSystemAction("win_key")}>{t("macRemote.win.actionWin")}</Button>
        <Button size="small" onClick={() => session.sendSystemAction("task_manager")}>{t("macRemote.win.actionTaskMgr")}</Button>
        <Button size="small" onClick={() => session.sendSystemAction("lock")}>{t("macRemote.win.actionLock")}</Button>
      </>}
      {!embedded && <Button size="small" onClick={toggleFullscreen}>{t("macRemote.fullscreen")}</Button>}
      <Button size="small" onClick={handleReconnect}>{t("macRemote.reconnect")}</Button>
      {!embedded && <Button size="small" danger onClick={handleCloseStandalone}>{t("macRemote.close")}</Button>}
    </div>}

    <div ref={stage} className="mac-stage" onContextMenu={e => e.preventDefault()}>
      <canvas ref={canvas} className={shown ? "" : "mac-hidden"} width={size.w || 16} height={size.h || 9}
        style={shown && scale ? { width: Math.floor(size.w * scale), height: Math.floor(size.h * scale), cursor: pointer } : undefined}
        onMouseMove={onMove} onMouseDown={e => onButton(e, true)} onMouseUp={e => onButton(e, false)}
        onContextMenu={e => e.preventDefault()} />
      {/* A password field: the controller's own input method is switched off for it, so every key goes to the Mac
          as a key and the Mac's input method does the composing. */}
      <input ref={capture} type="password" className="mac-capture" data-remote-keyboard aria-label="keyboard" autoComplete="new-password" spellCheck={false}
        autoFocus
        onKeyDown={e => sendKey(e, true)} onKeyUp={e => sendKey(e, false)} onBlur={releaseAll}
        onCompositionEnd={e => { sendText(e.data); e.currentTarget.value = ""; }}
        onInput={e => {
          const ev = e.nativeEvent as InputEvent;
          if (ev.isComposing) return;
          if (ev.inputType === "insertText" && ev.data) sendText(ev.data);
          e.currentTarget.value = "";
        }} />

      {view.k === "connecting" && <div className="mac-overlay mac-solid">
        <Spin />
        <div>{t(session.reconnecting ? "macRemote.reconnecting" : "macRemote.connecting", { name })}</div>
        {!isWinTarget && session.reconnecting && <Button onClick={() => {
          if (embedded) { session.disconnect(); closeSession(); }
          else handleCloseStandalone();
        }}>{t("macRemote.close")}</Button>}
      </div>}
      {session.signingIn && view.k === "session" && <div className="mac-overlay mac-solid"><div className="mac-card">
        <Spin />
        <div>{t("macRemote.win.stepVerified")}</div>
        <div>{t("macRemote.stepDesktop", { s: session.signingSeconds })}</div>
      </div></div>}
      {session.closing && <div className="mac-overlay mac-dim"><Spin /><div>{t("macRemote.win.disconnectingPrivacy")}</div></div>}
      {session.cover && session.hostOS === "windows" && <div className="mac-overlay mac-solid"><div className="mac-steps">
        {["connected", "signin", "resize", "open"].map((key, i) => <div key={key} className={i > session.signInStep ? "mac-step mac-step-waiting" : "mac-step"}>
          <span className="mac-step-mark">{i < session.signInStep ? "✓" : i === session.signInStep ? <Spin size="small" /> : "·"}</span>
          {t(`macRemote.win.steps.${key}`)}
        </div>)}
        <div className="mac-progress"><div className={`mac-progress-${session.signInStep}`} /></div>
        <div className="mac-step-hint">{t("macRemote.win.steps.hint")}</div>
      </div></div>}
      {/* One element from typing the password to the desktop, so the bar does not restart. */}
      {!isWinTarget && session.hostOS !== "windows" && (view.k === "handover" || (view.k === "login" && view.phase !== "manual") || (view.k === "session" && session.cover)) && (() => {
        const step = view.k === "session" && session.desktopUp ? (session.resizing ? 2 : 3) : 1;
        const loading = step === 1 && (view.k === "handover" || session.afterLogin);
        const hint = loading ? t("macRemote.handoverHint") : view.k === "login" && !lit ? t("macRemote.waking") : "";
        return <div className="mac-overlay mac-solid"><div className="mac-steps">
          {["macSteps.connected", "macSteps.signin", "win.steps.resize", "win.steps.open"].map((key, i) => <div key={key} className={i > step ? "mac-step mac-step-waiting" : "mac-step"}>
            <span className="mac-step-mark">{i < step ? "✓" : i === step ? <Spin size="small" /> : "·"}</span>
            {t(`macRemote.${key}`)}
          </div>)}
          <div className="mac-progress"><div className={`mac-progress-mac-${loading ? "load" : step}`} /></div>
          {hint && <div className="mac-step-hint">{hint}</div>}
        </div></div>;
      })()}
      {view.k === "login" && view.phase === "manual" && <div style={{ position: "absolute", top: 8, left: 8, right: 8, pointerEvents: "none" }}>
        <Alert type="info" showIcon message={t("macRemote.manualHint")}
          description={session.loginSteps.length > 0 ? <span style={{ opacity: 0.55, fontSize: 11 }}>{session.loginSteps.join(" ")}</span> : undefined} />
      </div>}
      {view.k === "form" && !nativeLogin && <div className="mac-overlay mac-dim"><div className="mac-card mac-dialog">
        <h3>{t("macRemote.formTitle", { name })}</h3>
        <div>{t(isWinTarget ? "macRemote.win.formHint" : "macRemote.formHint")}</div>
        {view.message === "wrong_password" && <Alert type="error" showIcon message={t("macRemote.wrongPassword")} />}
        {view.message === "login_not_done" && <Alert type="warning" showIcon message={t("macRemote.loginNotDone")} />}
        <Input value={account} placeholder={t(isWinTarget ? "macRemote.win.account" : "macRemote.account")} autoComplete="off" onChange={e => setAccount(e.target.value)} />
        <Input.Password value={password} placeholder={t(isWinTarget ? "macRemote.win.password" : "macRemote.password")} autoComplete="off" onChange={e => setPassword(e.target.value)}
          onPressEnter={() => submitLogin(true)} />
        {embedded && <Checkbox checked={allowFiles} onChange={e => setAllowFiles(e.target.checked)}>{t("macRemote.win.allowFiles")}</Checkbox>}
        {player && <Checkbox checked={playAudio} onChange={e => setPlayAudio(e.target.checked)}>{t("macRemote.playAudio")}</Checkbox>}
        {player && playAudio && <div style={{ opacity: 0.65, fontSize: 12 }}>{t("macRemote.playAudioNote")}</div>}
        {isWinTarget
          ? <Button type="primary" onClick={() => submitLogin(false)}>{account.trim() && password ? t("macRemote.login") : t("macRemote.win.directConnect")}</Button>
          : <Button type="primary" disabled={!account.trim() || !password} onClick={() => submitLogin(true)}>{t("macRemote.login")}</Button>}
      </div></div>}
      {view.k === "failed" && <div className="mac-overlay mac-solid"><div className="mac-card">
        <h3>{t("macRemote.failedTitle")}</h3>
        {view.afterLogin && <div>{t("macRemote.afterLogin")}</div>}
        {session.privacyLockWarning && <Alert type="warning" showIcon message={t("macRemote.win.privacyLockWarning")} />}
        <div>{failureText(view.code, view.reason)}</div>
        {(view.afterLogin || view.code === "closed" || view.code === "other") && session.trail.length > 0 && <div style={{ opacity: 0.55, fontSize: 11 }}>{session.trail.join(" ")}</div>}
        <Button type="primary" onClick={() => session.showForm()}>{t("macRemote.reconnect")}</Button>
      </div></div>}
      {view.k === "ended" && <div className="mac-overlay mac-solid"><div className="mac-card">
        {session.privacyLockWarning && <Alert type="warning" showIcon message={t("macRemote.win.privacyLockWarning")} />}
        <div>{(() => {
          const key = endedReasonKey(view.reason);
          if (!key) return t(isWinTarget ? "macRemote.win.ended" : "macRemote.ended");
          if (isWinTarget) {
            const winEnded = t(`macRemote.win.endedReasons.${key}`, { defaultValue: "" });
            if (winEnded) return winEnded;
          }
          return t(`macRemote.endedReasons.${key}`);
        })()}</div>
        <Button type="primary" onClick={() => session.showForm()}>{t("macRemote.reconnect")}</Button>
      </div></div>}
      {showErrorNotice && errorNotice && <div className="mac-toast mac-toast-top mac-toast-error">
        <span>{t(`macRemote.win.errors.${errorNotice.code}`, { defaultValue: errorNotice.detail || errorNotice.code })}</span>
        <button type="button" aria-label="close" onClick={() => setErrorNoticeGone(errorNotice.seq)}>×</button>
      </div>}
      {isWinTarget && view.k === "session" && session.privacyLockWarning && <div className="mac-toast mac-toast-top mac-toast-error">
        <span>{t("macRemote.win.privacyLockWarning")}</span>
      </div>}
      {exposed && !showErrorNotice && !session.privacyLockWarning && <div className="mac-toast mac-toast-top mac-toast-error">
        <span>{t(`macRemote.win.privacyExposed.${exposed}`)}</span>
        <button type="button" aria-label="close" onClick={() => setExposedGone(exposed)}>×</button>
      </div>}
      {view.k === "session" && session.networkStalled && !showErrorNotice && !exposed && !session.privacyLockWarning && <div className="mac-toast mac-toast-top">
        <span>{t("macRemote.networkStalled", { name })}</span>
      </div>}
      {showTransfer && transfer && <div className="mac-toast mac-toast-top mac-toast-files mac-toast-error">
        <span>{t(`macRemote.files.failed.${transfer.reason}`, { defaultValue: t("macRemote.files.failed.other") })}</span>
        <button type="button" aria-label="close" onClick={() => setTransferGone(transfer.offer + transfer.state)}>×</button>
      </div>}
      {view.k === "session" && filesRefused && !showTransfer && <div className="mac-toast mac-toast-top">
        <span>{t(`macRemote.files.refused.${filesRefused}`, { defaultValue: t("macRemote.files.refused.unreadable") })}</span>
        <button type="button" aria-label="close" onClick={() => setFilesRefused(null)}>×</button>
      </div>}
      {view.k === "session" && !session.networkStalled && displayMessage && displayMessage !== dismissedDisplay && !exposed && !(session.audioNotice && !audioNoticeGone) && <div className="mac-toast mac-toast-top">
        <span>{displayMessage}</span>
        <button type="button" aria-label="close" onClick={() => dismissDisplay(displayMessage)}>×</button>
      </div>}
      {view.k === "session" && !session.networkStalled && session.audioNotice && !audioNoticeGone && !exposed && <div className="mac-toast mac-toast-top">
        <span>{isWinTarget && session.audioNotice === "notMuted"
          ? t("macRemote.win.audioNotMuted")
          : isWinTarget && session.audioNotice === "failed"
            ? t("macRemote.win.audioFailed")
            : t(`macRemote.audio.${session.audioNotice}`)}</span>
        <button type="button" aria-label="close" onClick={() => setAudioNoticeGone(true)}>×</button>
      </div>}
      {view.k === "session" && session.lidClosed && <div className="mac-toast mac-toast-error"><span>{t("macRemote.lidClosed")}</span></div>}
      {notice && !notice.ok && !session.lidClosed && notice.reason !== "not-locked" && view.k === "session" && !noticeGone && <div className="mac-toast mac-toast-error">
        <span>{isWinTarget
          ? t("macRemote.win.unlockFailed")
          : t("macRemote.unlockFailed", { reason: notice.reason && t(`macRemote.${notice.reason}`, { defaultValue: notice.reason }) })}</span>
        <button type="button" aria-label="close" onClick={() => setNoticeGone(true)}>×</button>
      </div>}
    </div>

    <Modal open={unlockOpen} title={t("macRemote.unlock")} okText={t("macRemote.unlock")} onOk={submitUnlock} onCancel={() => { setUnlockPw(""); setUnlockOpen(false); }}
      okButtonProps={{ disabled: !unlockPw }} destroyOnClose afterClose={focusCapture}>
      <div style={{ marginBottom: 8 }}>{t("macRemote.unlockHint")}</div>
      <Input.Password autoFocus value={unlockPw} autoComplete="off" onChange={e => setUnlockPw(e.target.value)} onPressEnter={submitUnlock} />
    </Modal>
  </Root>;
}
