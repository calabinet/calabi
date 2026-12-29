import { useEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { canSelectDisplay, macControlsOf, subscribeMacControls } from "../lib/macRemote/registry";
import { rdpControlsOf, subscribeRdpControls } from "../lib/rdpControls";
import { RDP_SCALES, resolutionsFor } from "../api/rdpDisplay";
import { DEFAULT_STREAM_EDGE, streamShortfall } from "../lib/macRemote/displayFit";
import "./RemoteHub.css";

// The remote workspace's hub: a narrow rail on the right edge.
// Sessions on top (a thumbnail each; hover shows a larger one), the tools of the session in front under
// them, each opening a small panel beside the rail; full screen, minimize and end at the bottom. The
// workspace has no other toolbar.

export type HubSession = { id: string; name: string; protocol: string; resolution?: [number, number] | null; scale?: number | null };
type Panel = "display" | "input" | "logs" | null;

const svg = (children: ReactNode) => <svg viewBox="0 0 24 24" aria-hidden="true">{children}</svg>;
const icons = {
  display: svg(<><rect x="3" y="4" width="18" height="12" rx="2" /><path d="M8 20h8M12 16v4" /></>),
  input: svg(<><rect x="2.5" y="6" width="19" height="12" rx="2" /><path d="M6 10h.01M10 10h.01M14 10h.01M18 10h.01M7 14h10" /></>),
  info: svg(<><circle cx="12" cy="12" r="9" /><path d="M12 11v5M12 8h.01" /></>),
  logs: svg(<><rect x="4" y="3" width="16" height="18" rx="2" /><path d="M8 8h8M8 12h8M8 16h5" /></>),
  files: svg(<path d="M3 7a2 2 0 012-2h4l2 2h8a2 2 0 012 2v8a2 2 0 01-2 2H5a2 2 0 01-2-2z" />),
  full: svg(<path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" />),
  exit: svg(<path d="M9 4v5H4M15 4v5h5M9 20v-5H4M15 20v-5h5" />),
  end: svg(<path d="M6 6l12 12M18 6L6 18" />),
  minimize: svg(<path d="M6 17h12" />),
  monitor: svg(<><rect x="3" y="4" width="18" height="12" rx="2" /><path d="M8 20h8M12 16v4" /></>),
  terminal: svg(<><rect x="3" y="4" width="18" height="16" rx="2" /><path d="M7 9l3 3-3 3M13 15h4" /></>),
  collapse: svg(<path d="M6 6l6 6-6 6M13 6l6 6-6 6" />),
  expand: svg(<path d="M18 6l-6 6 6 6M11 6l-6 6 6 6" />),
};

// Whether the hub is tucked into the screen edge, remembered across sessions.
const COLLAPSED_KEY = "calabi.remoteHub.collapsed";
const storedCollapsed = () => { try { return window.localStorage.getItem(COLLAPSED_KEY) === "1"; } catch { return false; } };

const isMacController = () =>
  typeof navigator !== "undefined" && /Mac|iPhone|iPad/i.test(navigator.platform || navigator.userAgent);

export default function RemoteHub({ sessions, active, previews, fullscreen, infoOpen, filesOpen, error,
  onSelect, onClose, onFullscreen, onMinimize, onInfo, onFiles, onResolution, onScale }: {
  sessions: HubSession[]; active?: string; previews: Record<string, string>; fullscreen: boolean;
  infoOpen: boolean; filesOpen: boolean; error: boolean;
  onSelect: (id: string) => void; onClose: (session: HubSession) => void; onFullscreen: () => void;
  /** Absent where the window cannot be minimized from here. */ onMinimize?: () => void;
  onInfo: () => void; onFiles: () => void; onResolution: (id: string, size: readonly [number, number] | null) => void;
  onScale: (id: string, scale: number | null) => void;
}) {
  const { t } = useTranslation();
  const root = useRef<HTMLDivElement>(null);
  const [panel, setPanel] = useState<Panel>(null);
  const [ask120, setAsk120] = useState(false);
  const [askLarge, setAskLarge] = useState<[number, number] | null>(null); // a 4K choice awaiting a yes
  const [codecWarn, setCodecWarn] = useState<{ codec: string; reason: "v1" | "both" | "controller" | "host" } | null>(null);
  const [logsCopied, setLogsCopied] = useState(false);
  const [peek, setPeek] = useState<{ id: string; top: number } | null>(null);
  const hideTimer = useRef<number>();
  const [, tick] = useState(0);
  const [collapsed, setCollapsed] = useState(storedCollapsed);
  const [hovered, setHovered] = useState(false); // opens a collapsed hub for as long as it is used
  const closeTimer = useRef<number>();
  const open = () => { window.clearTimeout(closeTimer.current); setHovered(true); };
  const closeSoon = () => {
    window.clearTimeout(closeTimer.current);
    closeTimer.current = window.setTimeout(() => setHovered(false), 400);
  };
  const keepCollapsed = (value: boolean) => {
    window.clearTimeout(closeTimer.current);
    setCollapsed(value); setHovered(false); setPanel(null); setPeek(null);
    try { window.localStorage.setItem(COLLAPSED_KEY, value ? "1" : "0"); } catch { /* not remembered */ }
  };
  const show = (id: string, el: HTMLElement) => {
    window.clearTimeout(hideTimer.current);
    setPeek({ id, top: el.getBoundingClientRect().top - (root.current?.getBoundingClientRect().top ?? 0) });
  };
  const hideSoon = () => {
    window.clearTimeout(hideTimer.current);
    hideTimer.current = window.setTimeout(() => setPeek(null), 250); // time to reach the larger picture
  };
  useEffect(() => () => { window.clearTimeout(hideTimer.current); window.clearTimeout(closeTimer.current); }, []);
  useEffect(() => subscribeMacControls(() => tick(n => n + 1)), []);
  useEffect(() => subscribeRdpControls(() => tick(n => n + 1)), []);
  const session = sessions.find(s => s.id === active);
  const isNative = session?.protocol === "mac" || session?.protocol === "win_native";
  const mac = isNative ? macControlsOf(session.id) : null;
  const isWinNative = mac?.targetOS === "windows" || session?.protocol === "win_native";
  const hasInfo = session?.protocol === "rdp" || isNative;
  const rdp = session?.protocol === "rdp";
  // An office session offers the same system shortcuts and log as a native one.
  const office = rdp ? rdpControlsOf(session.id) : null;
  const showInput = !!office || (!!mac && (isWinNative || !isMacController()));
  const systemAction = office?.sendSystemAction ?? mac?.sendSystemAction;
  const commandIsCtrl = office ? office.macAsCtrl : !!mac?.ctrlAsCmd;
  const logs = office ?? mac;
  const shown: Panel =
    panel === "display" && (mac || rdp) ? "display"
    : panel === "input" && showInput ? "input"
    : panel === "logs" && logs ? "logs"
    : null;

  // Refresh the diagnostic log panel every second while it is open.
  useEffect(() => {
    if (shown !== "logs") return;
    const timer = window.setInterval(() => tick(n => n + 1), 1000);
    return () => window.clearInterval(timer);
  }, [shown]);

  // A panel closes with a click elsewhere or Escape.
  useEffect(() => {
    if (!shown) { setCodecWarn(null); setAskLarge(null); return; }
    const away = (e: PointerEvent) => { if (!root.current?.contains(e.target as Node)) setPanel(null); };
    const key = (e: KeyboardEvent) => { if (e.key === "Escape") { e.stopPropagation(); setPanel(null); } };
    window.addEventListener("pointerdown", away, true);
    window.addEventListener("keydown", key, true);
    return () => { window.removeEventListener("pointerdown", away, true); window.removeEventListener("keydown", key, true); };
  }, [shown]);

  if (!sessions.length) return null;
  const toggle = (next: Exclude<Panel, null>) => setPanel(p => (p === next ? null : next));
  const peeked = peek && sessions.find(s => s.id === peek.id);

  // An open panel or thumbnail keeps a collapsed hub out; a touch has no hover to end.
  const out = !collapsed || hovered || !!shown || !!peeked;

  return <div className={collapsed ? "remote-hub is-collapsed" : "remote-hub"} ref={root} role="toolbar" aria-orientation="vertical" aria-label={t("macRemote.hub.sessions")}
    onPointerEnter={open} onPointerLeave={e => { if (e.pointerType !== "touch") closeSoon(); }}
    onFocus={open} onBlur={e => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) closeSoon(); }}>
    {!out ? <button type="button" className="hub-tab" title={t("macRemote.hub.expand")} aria-label={t("macRemote.hub.expand")} onClick={open}>{icons.expand}</button> : <>
    {peeked && <div className="hub-peek" style={{ top: peek.top }}
      onPointerEnter={() => window.clearTimeout(hideTimer.current)} onPointerLeave={hideSoon}>
      <div className="hub-peek-picture">{previews[peeked.id] ? <img src={previews[peeked.id]} alt="" /> : icons[peeked.protocol === "ssh" ? "terminal" : "monitor"]}</div>
      <div className="hub-peek-label"><strong title={peeked.name}>{peeked.name}</strong><small>{peeked.protocol === "win_native" ? "WIN" : peeked.protocol.toUpperCase()}</small></div>
      <div className="hub-peek-actions">
        {peeked.id !== active && <button type="button" onClick={() => { onSelect(peeked.id); setPeek(null); }}>{t("macRemote.hub.switchTo")}</button>}
        <button type="button" className="hub-danger" onClick={() => { setPeek(null); onClose(peeked); }}>{t("macRemote.hub.closeSession")}</button>
      </div>
    </div>}

    <div className="hub-rail">
      <button type="button" className="hub-collapse" title={t(collapsed ? "macRemote.hub.pin" : "macRemote.hub.collapse")}
        aria-label={t(collapsed ? "macRemote.hub.pin" : "macRemote.hub.collapse")} onClick={() => keepCollapsed(!collapsed)}>{collapsed ? icons.expand : icons.collapse}</button>
      <hr />
      {sessions.map(s => <button key={s.id} type="button" className="hub-avatar" aria-pressed={s.id === active} aria-label={s.name}
        onClick={() => onSelect(s.id)}
        onPointerEnter={e => show(s.id, e.currentTarget)} onFocus={e => show(s.id, e.currentTarget)}
        onPointerLeave={hideSoon} onBlur={hideSoon}>
        {previews[s.id] ? <img src={previews[s.id]} alt="" /> : icons[s.protocol === "ssh" ? "terminal" : "monitor"]}
        <small>{s.protocol === "mac" ? "MAC" : s.protocol === "win_native" ? "WIN" : s.protocol.toUpperCase()}</small>
      </button>)}
      <hr />
      {(mac || rdp) && <button type="button" className="hub-tool" aria-pressed={shown === "display"} title={t("macRemote.hub.display")} onClick={() => toggle("display")}>{icons.display}</button>}
      {showInput && <button type="button" className="hub-tool" aria-pressed={shown === "input"} title={t("macRemote.hub.input")} onClick={() => toggle("input")}>{icons.input}</button>}
      {hasInfo && <button type="button" className="hub-tool" aria-pressed={infoOpen} title={t("macRemote.hub.info")} onClick={onInfo}>{icons.info}</button>}
      {logs && <button type="button" className="hub-tool" aria-pressed={shown === "logs"} title={t("macRemote.hub.logs")} onClick={() => toggle("logs")}>{icons.logs}</button>}
      {session?.protocol === "ssh" && <button type="button" className="hub-tool" aria-pressed={filesOpen} title={t("macRemote.hub.files")} onClick={onFiles}>{icons.files}</button>}
      {(mac || rdp || hasInfo || session?.protocol === "ssh") && <hr />}
      <button type="button" className="hub-tool" aria-keyshortcuts="F11" title={t(fullscreen ? "macRemote.hub.exitFullscreen" : "macRemote.hub.fullscreen")} onClick={onFullscreen}>{fullscreen ? icons.exit : icons.full}</button>
      {onMinimize && <button type="button" className="hub-tool" title={t("macRemote.hub.minimize")} aria-label={t("macRemote.hub.minimize")} onClick={onMinimize}>{icons.minimize}</button>}
      <button type="button" className="hub-tool hub-danger" title={t("macRemote.hub.end")} disabled={!session} onClick={() => session && onClose(session)}>{icons.end}</button>
    </div>

    {shown === "display" && session && (rdp || mac) && (() => {
      // Remote Windows and Mac look the same here: a resolution and a scale, each chosen or following the window.
      const resolution = mac ? mac.resolution : session.resolution ?? null;
      const scale = mac ? mac.scale : session.scale ?? null;
      const pickResolution = (size: [number, number] | null) => mac ? mac.setResolution(size) : onResolution(session.id, size);
      // A Windows computer makes up its own display, so 4K is offered whatever this screen is.
      const sizes = mac?.hostSizes ? [...mac.hostSizes] : resolutionsFor(window.screen.width * (window.devicePixelRatio || 1), window.screen.height * (window.devicePixelRatio || 1), resolution);
      if (isWinNative && !mac?.hostSizes && !sizes.some(([w, h]) => w === 3840 && h === 2160)) sizes.push([3840, 2160]);
      const chooseResolution = ([w, h]: readonly [number, number]) => {
        const large = isWinNative && Math.max(w, h) > DEFAULT_STREAM_EDGE && !(resolution?.[0] === w && resolution?.[1] === h);
        setAskLarge(large ? [w, h] : null);
        if (!large) pickResolution([w, h]);
      };
      const short = isWinNative && !!mac?.stream && streamShortfall(mac.fps, resolution, mac.stream);
      const wanted = resolution ?? (mac?.stream ? [mac.stream.width, mac.stream.height] as const : null);
      const shortSide = short && wanted && mac?.canDecode && !mac.canDecode(wanted[0], wanted[1], mac.fps) ? "controller" : "host";
      const pickScale = (value: number | null) => mac ? mac.setScale(value) : onScale(session.id, value);
      return <section className="hub-panel" aria-label={t("macRemote.hub.display")}>
        <h4>{t("macRemote.hub.display")}<small>{session.name}</small></h4>
        <div className="hub-label">{t("macRemote.hub.resolution")}</div>
        <div className="hub-chips">
          <button type="button" aria-pressed={!resolution} onClick={() => { setAskLarge(null); pickResolution(null); }}>{t(mac?.hostSizes ? "macRemote.hub.hostOwn" : "macRemote.hub.follow")}</button>
          {/* The screen this window is on, in physical pixels. */}
          {sizes.map(([w, h]) => <button key={`${w}x${h}`} type="button"
            aria-pressed={resolution?.[0] === w && resolution?.[1] === h}
            onClick={() => chooseResolution([w, h])}>{w}×{h}</button>)}
        </div>
        {askLarge && <div className="hub-ask" role="alertdialog" aria-label={t("macRemote.hub.largeTitle")}>
          <p>{t("macRemote.hub.largeConfirm", { size: `${askLarge[0]}×${askLarge[1]}` })}</p>
          <div className="hub-chips">
            <button type="button" onClick={() => { pickResolution(askLarge); setAskLarge(null); }}>{t("macRemote.hub.fps120Yes")}</button>
            <button type="button" onClick={() => setAskLarge(null)}>{t("macRemote.hub.fps120No")}</button>
          </div>
        </div>}
        <p className="hub-note">{t(mac?.hostSizes ? "macRemote.hub.hostScreenHint" : mac?.mode ? "macRemote.hub.macResolutionHint" : "macRemote.hub.resolutionHint")}</p>
        <div className="hub-label">{t("macRemote.hub.scale")}</div>
        <div className="hub-chips">
          <button type="button" aria-pressed={!scale} onClick={() => pickScale(null)}>{t(mac?.hostSizes ? "macRemote.hub.hostOwn" : "macRemote.hub.follow")}</button>
          {(mac?.hostScales ?? RDP_SCALES).map(v => <button key={v} type="button" aria-pressed={scale === v} onClick={() => pickScale(v)}>{v}%</button>)}
        </div>
        {!mac?.mode && <p className="hub-note">{t("macRemote.hub.scaleHint")}</p>}
        {mac?.mode && <p className="hub-note">{t("macRemote.hub.macModeHint", { size: mac.mode ? `${mac.mode.w}×${mac.mode.h}` : "—" })}</p>}
        {mac && <>
          <div className="hub-label">{t("macRemote.hub.fps")}</div>
          <div className="hub-chips">
            {[30, 60, 120].map(v => <button key={v} type="button" aria-pressed={mac.fps === v} onClick={() => {
              if (v === 120 && mac.fps !== 120) { setAsk120(true); return; }
              setAsk120(false);
              mac.setFps(v);
            }}>{v} fps</button>)}
          </div>
          {ask120 && <div className="hub-ask" role="alertdialog" aria-label={t("macRemote.hub.fps120Title")}>
            <p>{t("macRemote.hub.fps120Confirm")}</p>
            <div className="hub-chips">
              <button type="button" onClick={() => { setAsk120(false); mac.setFps(120); }}>{t("macRemote.hub.fps120Yes")}</button>
              <button type="button" onClick={() => setAsk120(false)}>{t("macRemote.hub.fps120No")}</button>
            </div>
          </div>}
          {short && mac.stream && <div className="hub-warn" role="alert">
            {t(`macRemote.hub.streamShort.${shortSide}`, { size: `${mac.stream.width}×${mac.stream.height}`, fps: mac.stream.fps })}
          </div>}
          <div className="hub-label">{t("macRemote.hub.codec")}</div>
          <div className="hub-chips">
            {(["auto", "hevc", "h264", "av1"] as const).map(c => {
              const label = c === "auto" ? t("macRemote.hub.codecAuto") : c === "hevc" ? "HEVC" : c === "av1" ? "AV1" : "H.264";
              return <button key={c} type="button"
                aria-pressed={mac.videoProtocol === 2 ? mac.videoPreference === c : c === "h264"}
                onClick={() => {
                  const res = mac.setVideoPreference(c);
                  if (res.ok) setCodecWarn(null);
                  else setCodecWarn({ codec: label, reason: res.reason });
                }}>
                {label}
              </button>;
            })}
          </div>
          {codecWarn && <div className="hub-warn" role="alert">
            {t(`macRemote.hub.codecUnsupported.${codecWarn.reason}`, { codec: codecWarn.codec })}
          </div>}
          {!codecWarn && mac.codecFallback && mac.activeCodec !== mac.codecFallback.failedCodec && <div className="hub-warn" role="alert">
            {t("macRemote.hub.codecFallback", {
              failed: mac.codecFallback.failedCodec === "hevc" ? "HEVC" : mac.codecFallback.failedCodec === "av1" ? "AV1" : "H.264",
              active: mac.activeCodec === "hevc" ? "HEVC" : mac.activeCodec === "av1" ? "AV1" : "H.264",
              reason: mac.codecFallback.reason,
            })}
          </div>}
          <p className="hub-note">
            {mac.videoProtocol === 2
              ? t("macRemote.hub.codecHint", { codec: mac.activeCodec === "hevc" ? "HEVC" : mac.activeCodec === "av1" ? "AV1" : "H.264" })
              : t("macRemote.hub.codecV1Hint")}
          </p>
        </>}
        {mac && canSelectDisplay(mac) && <>
          <div className="hub-label">{t("macRemote.hub.displays")}</div>
          <div className="hub-chips">{mac.displays.map((d, i) =>
            <button key={d} type="button" aria-pressed={mac.display === d} onClick={() => mac.selectDisplay(d)}>{t("macRemote.display", { n: i + 1 })}</button>)}</div>
        </>}
      </section>;
    })()}

    {shown === "input" && showInput && (mac || office) && <section className="hub-panel" aria-label={t("macRemote.hub.input")}>
      <h4>{t("macRemote.hub.input")}<small>{session?.name}</small></h4>
      {isWinNative || office ? <>
        {systemAction && <>
          <div className="hub-label">{t("macRemote.win.systemActions")}</div>
          <div className="hub-chips">
            <button type="button" onClick={() => systemAction("sas")}>{t("macRemote.win.actionSas")}</button>
            <button type="button" onClick={() => systemAction("win_key")}>{t("macRemote.win.actionWin")}</button>
            <button type="button" onClick={() => systemAction("task_manager")}>{t("macRemote.win.actionTaskMgr")}</button>
            <button type="button" onClick={() => systemAction("lock")}>{t("macRemote.win.actionLock")}</button>
          </div>
        </>}
        {isMacController() && <>
          <label className="hub-switch"><span>{t("macRemote.win.macAsCtrl")}</span>
            <input type="checkbox" role="switch" checked={commandIsCtrl}
              onChange={e => { office ? office.setMacAsCtrl(e.target.checked) : mac?.setCtrlAsCmd(e.target.checked); tick(n => n + 1); }} /></label>
          <p className="hub-note">{t(!commandIsCtrl ? "macRemote.win.macAsCtrlOffHint" : office ? "macRemote.win.officeMacAsCtrlOnHint" : "macRemote.win.macAsCtrlOnHint")}</p>
        </>}
      </> : mac && <>
        <label className="hub-switch"><span>{t("macRemote.hub.ctrl")}</span>
          <input type="checkbox" role="switch" checked={mac.ctrlAsCmd} onChange={e => mac.setCtrlAsCmd(e.target.checked)} /></label>
        <p className="hub-note">{t(mac.ctrlAsCmd ? "macRemote.hub.ctrlOnHint" : "macRemote.hub.ctrlOffHint")}</p>
      </>}
    </section>}
    {shown === "logs" && logs && (() => {
      const summary = logs.logSummary();
      const lines = logs.getLogs();
      const copyAll = () => {
        const text = [summary, ...lines].join("\n");
        void navigator.clipboard?.writeText(text).then(() => {
          setLogsCopied(true);
          window.setTimeout(() => setLogsCopied(false), 1800);
        }).catch(() => undefined);
      };
      return <section className="hub-panel hub-panel-logs" aria-label={t("macRemote.hub.logs")}>
        <h4>{t("macRemote.hub.logs")}<small>{session?.name}</small></h4>
        <div className="hub-log-summary">{summary}</div>
        <pre className="hub-log-body">{lines.length ? lines.join("\n") : t("macRemote.hub.logsEmpty")}</pre>
        <div className="hub-chips">
          <button type="button" onClick={copyAll}>{t(logsCopied ? "macRemote.hub.logsCopied" : "macRemote.hub.logsCopy")}</button>
          <button type="button" onClick={() => { logs.clearLogs(); tick(n => n + 1); }}>{t("macRemote.hub.logsClear")}</button>
        </div>
      </section>;
    })()}
    </>}
    {error && <div className="hub-error" role="alert">{t("remoteWorkspace.failed")}</div>}
  </div>;
}
