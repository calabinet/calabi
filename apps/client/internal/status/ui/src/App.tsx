// App.tsx — shell + routing. Pages live under src/pages/*.
//
// Layout (and all routes inside it) is wrapped in AuthGate, which
// uses /v1/me to decide whether to render or redirect to /login.
// Login itself is OUTSIDE the gate — otherwise we'd loop forever.
//
// ConsoleLockGate wraps everything, login included: a visitor from another
// machine unlocks the console before anything else (see its header).
import { Navigate, Route, Routes, useLocation } from "react-router-dom";
import { lazy, Suspense } from "react";
import AuthGate from "./components/AuthGate";
import AssistSession from "./components/AssistSession";
import { fileAction, hasNativeFiles } from "./api/files";
import ConsoleLockGate from "./components/ConsoleLockGate";
import Layout from "./components/Layout";
import Overview from "./pages/Overview";
import Tunnels from "./pages/Tunnels";
import TunnelNew from "./pages/TunnelNew";
import Mesh from "./pages/Mesh";
import Logs from "./pages/Logs";
import Login from "./pages/Login";
import Connect from "./pages/Connect";
import Settings from "./pages/Settings";
import Tools from "./pages/Tools";
import FileReceipt from "./pages/FileReceipt";
import FileBrowser from "./pages/FileBrowser";
import { hasBrowserFiles } from "./api/files";

const RemoteWorkspace = lazy(() => import("./components/RemoteWorkspace"));
const MacSession = lazy(() => import("./components/MacSession"));

// Keeps ?declare_port=… on the way through, so an old link from 工具 still
// opens the declaration form prefilled.
function ServicesMoved() {
  const { search } = useLocation();
  return <Navigate to={`/mesh/services${search}`} replace />;
}

// 端点 was at /tunnels until 2026-10, when the object was renamed from "tunnel"
// to "endpoint". Carries /new and ?prefill_port=… / ?publish_device=… over.
function TunnelsMoved() {
  const { pathname, search } = useLocation();
  return <Navigate to={pathname.replace(/^\/tunnels/, "/endpoints") + search} replace />;
}

export default function App() {
  const location = useLocation();
  if (hasBrowserFiles()) return <FileBrowser />;
  if (location.pathname === "/ssh-session" && hasNativeFiles()) {
    return <ConsoleLockGate><Suspense fallback={null}><RemoteWorkspace /></Suspense></ConsoleLockGate>;
  }
  if (location.pathname === "/assist-session" && hasNativeFiles()) {
    const params = new URLSearchParams(location.search);
    const peer = params.get("peer");
    return peer && <ConsoleLockGate><AssistSession peer={peer} name={params.get("name") || peer}
      onClose={() => { void fileAction({action:"assist_close"}); }} /></ConsoleLockGate>;
  }
  if (location.pathname === "/mac-session") {
    const params = new URLSearchParams(location.search);
    const peer = params.get("peer");
    return peer && <ConsoleLockGate><Suspense fallback={null}><MacSession peer={peer} name={params.get("name") || peer} /></Suspense></ConsoleLockGate>;
  }
  if (location.pathname === "/win-session") {
    const params = new URLSearchParams(location.search);
    const peer = params.get("peer");
    return peer && <ConsoleLockGate><Suspense fallback={null}><MacSession targetOS="windows" peer={peer} name={params.get("name") || peer} /></Suspense></ConsoleLockGate>;
  }
  if (location.pathname === "/file-requests") return <FileReceipt />;
  return (
    <ConsoleLockGate>
      <Routes>
        <Route path="login" element={<Login />} />
        {/* Outside the gate like login: reached from the sign-in page, before
            there is any account — and from a self-hosted console to add or
            change a server. */}
        <Route path="connect" element={<Connect />} />
        <Route
          element={
            <AuthGate>
              <Layout />
            </AuthGate>
          }
        >
          <Route index element={<Navigate to="/overview" replace />} />
          <Route path="overview" element={<Overview />} />
          <Route path="endpoints" element={<Tunnels />} />
          {/* The create flow is a PAGE, not a dialog the list opens: it has
              steps, it is linked to from 工具 and 服务, and it has to survive a
              reload. Nested under /endpoints so the sidebar keeps 隧道 selected
              (Layout reads the first path segment). */}
          <Route path="endpoints/new" element={<TunnelNew />} />
          {/* 组网 is one menu entry with tabs, each with its own URL so a
              tab can be linked to (工具's port scanner lands on 服务) and
              survives a reload. Same shape as the web console's 组网配置. */}
          <Route path="mesh" element={<Mesh />} />
          <Route path="mesh/files" element={<Mesh />} />
          <Route path="mesh/remote" element={<Mesh />} />
          <Route path="mesh/services" element={<Mesh />} />
          <Route path="mesh/routing" element={<Mesh />} />
          {/* 服务 was a top-level menu entry until 2026-09-16. It is a mesh
              object — declared here, confirmed by an admin, matched by svc:
              access rules — so it now lives under 组网, as it does in the web
              console. The old address still works, query string included. */}
          <Route path="services" element={<ServicesMoved />} />
          {/* The old address of 端点 and of its create page. */}
          <Route path="tunnels/*" element={<TunnelsMoved />} />
          <Route path="logs" element={<Logs />} />
          <Route path="tools" element={<Tools />} />
          <Route path="settings" element={<Settings />} />
          <Route path="*" element={<Navigate to="/overview" replace />} />
        </Route>
      </Routes>
    </ConsoleLockGate>
  );
}
