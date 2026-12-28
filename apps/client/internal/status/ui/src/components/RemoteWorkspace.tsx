import { useCallback, useEffect, useLayoutEffect, useReducer, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { remoteWorkspace, type RdpStats, type RemoteWorkspace as WorkspaceState } from "../api/ssh";
import MeshGlyph from "./MeshGlyph";
import RemoteDesktop from "./RemoteDesktop";
import SshSession from "./SshSession";
import MacSession from "./MacSession";
import RemoteHub from "./RemoteHub";
import { rdpResolution, rdpScale } from "../api/rdpDisplay";
import { formatFrameRate, drainWindowsSessions, macControlsOf, macRates, macStatsOf, subscribeMacControls, type MacStats } from "../lib/macRemote/registry";
import { recordPrivacyWarning } from "../lib/remote/privacyWarning";
import { computeRdpRates, formatRdpBitrate, formatRdpDuration, rdpGraphicsModeKey, type RdpRates } from "../lib/rdpStats";
import { emptyWorkspaceCache, workspaceCache } from "../lib/workspaceCache";
import "./RemoteWorkspace.css";

// The workspace also holds Mac sessions; the shell reports
// them as protocol "mac" with the Mac's address.
type Session = { id: string; name: string; protocol: string; peer?: string; resolution?: [number, number] | null; scale?: number | null };

export default function RemoteWorkspace() {
  const { t } = useTranslation();
  const [state, setState] = useState<WorkspaceState>();
  const [infoOpen, setInfoOpen] = useState(false);
  const [rdpStats, setRdpStats] = useState<RdpStats | null>(null);
  const [rdpRates, setRdpRates] = useState<RdpRates | null>(null);
  const [macStats, setMacStats] = useState<MacStats | null>(null);
  const [macRate, setMacRate] = useState<{ fps: number; mbps: number } | null>(null);
  const [{ files, previews }, updateCache] = useReducer(workspaceCache, undefined, emptyWorkspaceCache);
  const [error, setError] = useState(false);
  const infoPanel = useRef<HTMLElement>(null);
  const revision = useRef(0);

  const refresh = useCallback(async () => {
    const observed = revision.current;
    const snapshot = await remoteWorkspace<WorkspaceState>({ op: "snapshot" });
    if (observed === revision.current) {
      updateCache({ type: "sessions", ids: snapshot.sessions.map(session => session.id) });
      setState(snapshot);
    }
  }, []);
  useEffect(() => {
    let stopped = false;
    let timer: number;
    async function poll() {
      try { await refresh(); } catch { /* An empty or closed workspace has no sessions. */ }
      if (!stopped) timer = window.setTimeout(poll, 250);
    }
    void poll();
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [refresh]);

  const onPreview = useCallback((id: string, text: string) => {
    updateCache({ type: "preview", id, text });
  }, []);
  const closeFiles = (id: string) => updateCache({ type: "files", id, open: false });
  const act = useCallback(async (request: Parameters<typeof remoteWorkspace>[0]) => {
    revision.current++;
    setError(false);
    try {
      await remoteWorkspace(request);
      revision.current++;
      await refresh();
      if (request.op !== "minimize") requestAnimationFrame(() => document.querySelector<HTMLElement>(
        ".remote-session:not([hidden]) :is([data-remote-keyboard], .xterm-helper-textarea)"
      )?.focus({ preventScroll: true }));
    } catch {
      setError(true);
    }
  }, [refresh]);

  const draining = useRef(false);
  useEffect(() => {
    const generation = state?.closeRequested;
    if (!state || generation == null || draining.current) return;
    draining.current = true;
    void (async () => {
      const warning = await drainWindowsSessions(state.sessions);
      if (warning) {
        recordPrivacyWarning();
        window.alert(t("macRemote.win.privacyLockWarning"));
      }
      await remoteWorkspace({ op: "finish_close", generation });
    })().catch(() => {
      draining.current = false;
      setError(true);
    });
  }, [state, t]);

  const hasSessions = !!state?.sessions.length;
  const sessions = (state?.sessions ?? []) as Session[];
  const activeSession = sessions.find(session => session.id === state?.active);
  const isNativeVideo = activeSession?.protocol === "mac" || activeSession?.protocol === "win_native";
  const activeMacId = isNativeVideo ? activeSession.id : null;
  const activeRdpId = activeSession?.protocol === "rdp" ? activeSession.id : null;
  const nativeDesktop = !!state?.nativeRdp && state.sessions.some(session =>
    session.id === state.active && session.protocol === "rdp");
  useEffect(() => {
    if (!infoOpen || !activeRdpId) {
      setRdpStats(null);
      setRdpRates(null);
      return;
    }
    let stopped = false;
    let timer: number;
    let previous: RdpStats | null = null;
    async function sample() {
      try {
        const next = await remoteWorkspace<RdpStats>({ op: "rdp_stats", id: activeRdpId! });
        if (stopped) return;
        setRdpRates(computeRdpRates(previous, next));
        previous = next;
        setRdpStats(next);
      } catch {
        // Session may be closing or switching.
      }
      if (!stopped) timer = window.setTimeout(sample, 1000);
    }
    void sample();
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [activeRdpId, infoOpen]);
  useEffect(() => {
    if (!infoOpen || !activeMacId) {
      setMacStats(null);
      setMacRate(null);
      return;
    }
    let previous: MacStats | null = null;
    const sample = () => {
      const next = macStatsOf(activeMacId);
      if (!next) return;
      setMacRate(macRates(previous, next));
      previous = next;
      setMacStats(next);
    };
    sample();
    const unsub = subscribeMacControls(() => {
      const next = macStatsOf(activeMacId);
      if (next) setMacStats(next);
    });
    const timer = window.setInterval(sample, 1000);
    return () => { unsub(); window.clearInterval(timer); };
  }, [activeMacId, infoOpen]);
  useLayoutEffect(() => {
    if (!nativeDesktop) return;
    const root = document.documentElement;
    root.classList.add("remote-native-backdrop");
    return () => root.classList.remove("remote-native-backdrop");
  }, [nativeDesktop]);
  useEffect(() => {
    if (!hasSessions) return;
    function fullscreenKey(event: KeyboardEvent) {
      if (event.key !== "F11" || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
      event.preventDefault();
      event.stopPropagation();
      if (!event.repeat) void act({ op: "fullscreen" });
    }
    // Catch the local shortcut before the RDP canvas or xterm can forward it.
    window.addEventListener("keydown", fullscreenKey, true);
    return () => window.removeEventListener("keydown", fullscreenKey, true);
  }, [act, hasSessions]);

  return <main className="remote-workspace" data-fullscreen={state?.fullscreen || false}
    data-native-desktop={nativeDesktop} onKeyDownCapture={event => {
    if (event.key !== "Escape") return;
    if (infoOpen && infoPanel.current?.contains(document.activeElement)) {
      event.preventDefault();
      event.stopPropagation();
      setInfoOpen(false);
    }
  }}>
    {state && sessions.map(session => session.protocol === "rdp" ? <RemoteDesktop key={session.id} id={session.id}
      active={session.id === state.active} native={!!state.nativeRdp} compare={!!state.rdpCompare} frameWait={!!state.frameWait}
      onPreview={onPreview} /> : (session.protocol === "mac" || session.protocol === "win_native") && session.peer ? <MacSession key={session.id} peer={session.peer} name={session.name}
      targetOS={session.protocol === "win_native" ? "windows" : "darwin"}
      monitorScale={state.monitorScale} fullscreenPixels={state.fullscreenPixels}
      embedded={{ id: session.id }} active={session.id === state.active} onPreview={onPreview} /> : <SshSession key={session.id} id={session.id}
      active={session.id === state.active} filesOpen={!!files[session.id]}
      onCloseFiles={() => closeFiles(session.id)} onPreview={onPreview} />)}
    <RemoteHub sessions={sessions} active={state?.active ?? undefined} previews={previews} fullscreen={!!state?.fullscreen}
      infoOpen={infoOpen} filesOpen={!!(activeSession && files[activeSession.id])} error={error}
      onSelect={id => void act({ op: "select", id })}
      onClose={session => {
        if (!window.confirm(t("remoteWorkspace.close", { name: session.name }))) return;
        const beforeClose = macControlsOf(session.id)?.beforeClose;
        if (beforeClose) {
          void beforeClose().then(res => {
            if (res.lockWarning) {
              window.alert(t(res.timedOut ? "macRemote.win.privacyLockTimeout" : "macRemote.win.privacyLockWarning"));
            }
            void act({ op: "close", id: session.id });
          });
          return;
        }
        void act({ op: "close", id: session.id });
      }}
      onFullscreen={() => void act({ op: "fullscreen" })}
      onMinimize={state?.canMinimize ? () => void act({ op: "minimize" }) : undefined}
      onInfo={() => setInfoOpen(open => !open)}
      onFiles={() => { if (activeSession) updateCache({ type: "files", id: activeSession.id }); }}
      onScale={(id, scale) => {
        setError(false);
        rdpScale(id, scale).then(refresh).catch(() => setError(true));
      }}
      onResolution={(id, size) => {
        setError(false);
        rdpResolution(id, size).then(refresh).catch(() => setError(true));
      }} />
    {infoOpen && isNativeVideo &&
      <section ref={infoPanel} className="remote-info-panel" aria-label={t("remoteWorkspace.info")}>
        <header>
          <strong>{t("remoteWorkspace.info")}</strong>
          <button type="button" className="remote-info-close" aria-label={t("remoteWorkspace.infoClose")}
            onClick={() => setInfoOpen(false)}>
            <MeshGlyph name="close" />
          </button>
        </header>
        <dl className="remote-info-list">
          <div>
            <dt>{t("remoteWorkspace.infoResolution")}</dt>
            <dd>{macStats && macStats.width > 0 && macStats.height > 0 ? `${macStats.width} × ${macStats.height}` : "—"}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoFps")}</dt>
            <dd>{formatFrameRate(macRate?.fps ?? null, macStats?.capFps)}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoBitrate")}</dt>
            <dd>{formatRdpBitrate(macRate?.mbps ?? null)}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoGraphics")}</dt>
            <dd>{macStats?.codec === "hevc" ? "HEVC" : macStats?.codec === "av1" ? "AV1" : "H.264"}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoRenderer")}</dt>
            <dd>{t("remoteWorkspace.infoRenderCanvas")}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoDuration")}</dt>
            <dd>{macStats ? formatRdpDuration(macStats.connectedMs) : "—"}</dd>
          </div>
        </dl>
      </section>}
    {infoOpen && activeSession?.protocol === "rdp" &&
      <section ref={infoPanel} className="remote-info-panel" aria-label={t("remoteWorkspace.info")}>
        <header>
          <strong>{t("remoteWorkspace.info")}</strong>
          <button type="button" className="remote-info-close" aria-label={t("remoteWorkspace.infoClose")}
            onClick={() => setInfoOpen(false)}>
            <MeshGlyph name="close" />
          </button>
        </header>
        <dl className="remote-info-list">
          <div>
            <dt>{t("remoteWorkspace.infoResolution")}</dt>
            <dd>{rdpStats && rdpStats.width > 0 && rdpStats.height > 0 ? `${rdpStats.width} × ${rdpStats.height}` : "—"}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoFps")}</dt>
            <dd>{rdpRates ? `${rdpRates.fps.toFixed(1)} fps` : "—"}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoBitrate")}</dt>
            <dd>{formatRdpBitrate(rdpRates?.mbps ?? null)}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoGraphics")}</dt>
            <dd>{rdpStats?.has_helper_stats ? t(rdpGraphicsModeKey(rdpStats.graphics_mode)) : "—"}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoRenderer")}</dt>
            <dd>{rdpStats ? t(rdpStats.native_rdp ? "remoteWorkspace.infoRenderNative" : "remoteWorkspace.infoRenderCanvas") : "—"}</dd>
          </div>
          <div>
            <dt>{t("remoteWorkspace.infoDuration")}</dt>
            <dd>{rdpStats ? formatRdpDuration(rdpStats.connected_ms) : "—"}</dd>
          </div>
        </dl>
      </section>}
  </main>;
}
