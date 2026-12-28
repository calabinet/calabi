import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Space, Switch, Tag, Typography, message } from "antd";
import { useTranslation } from "react-i18next";
import { api, ApiError, type MacPermState, type MacRemotePermissions } from "../api/client";

const { Text } = Typography;

type PermPane = "screen-recording" | "accessibility" | "input-monitoring" | "screen-sharing";

const PERM_ROWS: { key: keyof Pick<MacRemotePermissions, "screen_recording" | "accessibility" | "input_monitoring">; pane: PermPane; labelKey: string }[] = [
  { key: "screen_recording", pane: "screen-recording", labelKey: "macRemote.settings.permScreen" },
  { key: "accessibility", pane: "accessibility", labelKey: "macRemote.settings.permAccessibility" },
  { key: "input_monitoring", pane: "input-monitoring", labelKey: "macRemote.settings.permInput" },
];

export default function MacRemoteSettings() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [busy, setBusy] = useState<"enable" | "request" | "check" | PermPane | null>(null);
  const [showPermsPanel, setShowPermsPanel] = useState(false);

  const statusQ = useQuery({
    queryKey: ["mac-remote-status"],
    queryFn: api.macRemoteStatus,
    staleTime: 10_000,
    retry: false,
  });

  const supported = !!statusQ.data?.supported;
  const enabled = !!statusQ.data?.enabled;
  const checkPerms = supported && (enabled || showPermsPanel);

  const permsQ = useQuery({
    queryKey: ["mac-remote-perms"],
    queryFn: api.macRemotePermissions,
    enabled: checkPerms,
    staleTime: 5_000,
    retry: false,
  });

  // Automatically re-check permissions when the user returns from macOS System Settings.
  useEffect(() => {
    if (!checkPerms) return;
    const onFocus = () => {
      void qc.invalidateQueries({ queryKey: ["mac-remote-status"] });
      void qc.invalidateQueries({ queryKey: ["mac-remote-perms"] });
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [checkPerms, qc]);

  if (!statusQ.data || !supported) return null;

  const status = statusQ.data;
  const perms = permsQ.data ?? status.permissions;
  const screenSharingState: MacPermState =
    status.screen_sharing === "on" ? "granted" : status.screen_sharing === "off" ? "missing" : "unknown";
  const requiredGranted = !!perms &&
    perms.screen_recording === "granted" &&
    perms.accessibility === "granted" &&
    perms.input_monitoring === "granted";
  const allGranted = requiredGranted && screenSharingState === "granted";

  const describeEnableError = (e: unknown): { text: string; openPerms: boolean } => {
    const body = e instanceof ApiError && e.body && typeof e.body === "object" ? e.body as { code?: string; missing?: string[]; error?: string } : null;
    const raw = typeof body?.error === "string" ? body.error : "";
    const code = body?.code || (
      /missing permission|could not check the permissions/i.test(raw) ? "permissions" :
      /screen lock|askForPassword|require.*password/i.test(raw) ? "screen-lock" :
      /macOS \d+\.\d+ or newer|unreadable macOS version/i.test(raw) ? "unsupported-os" :
      /nobody is logged in|no user is logged in/i.test(raw) ? "no-console-user" :
      /not allowed on this Mac/i.test(raw) ? "cancelled" : ""
    );
    if (code === "permissions") {
      const labelMap: Record<string, string> = {
        "screen-recording": t("macRemote.settings.permScreen"),
        "accessibility": t("macRemote.settings.permAccessibility"),
        "input-monitoring": t("macRemote.settings.permInput"),
      };
      const names = (body?.missing ?? []).map(m => labelMap[m] || m).filter(Boolean);
      const text = names.length
        ? t("macRemote.settings.enableErrors.permissionsList", { list: names.join("、") })
        : t("macRemote.settings.enableErrors.permissions");
      return { text, openPerms: true };
    }
    if (code === "screen-lock") return { text: t("macRemote.settings.enableErrors.screenLock"), openPerms: false };
    if (code === "unsupported-os") return { text: t("macRemote.settings.enableErrors.unsupportedOs"), openPerms: false };
    if (code === "no-console-user") return { text: t("macRemote.settings.enableErrors.noConsoleUser"), openPerms: false };
    if (code === "cancelled") return { text: t("macRemote.settings.enableErrors.cancelled"), openPerms: false };
    return { text: (e as Error).message || t("macRemote.settings.toggleFailed"), openPerms: false };
  };

  const toggleEnabled = async (next: boolean) => {
    setBusy("enable");
    try {
      const updated = await api.macRemoteSetEnabled(next);
      qc.setQueryData(["mac-remote-status"], updated);
      if (next) {
        setShowPermsPanel(false);
        void qc.invalidateQueries({ queryKey: ["mac-remote-perms"] });
      }
    } catch (e) {
      const { text, openPerms } = describeEnableError(e);
      if (next && openPerms) {
        setShowPermsPanel(true);
        void qc.invalidateQueries({ queryKey: ["mac-remote-perms"] });
      }
      message.error(text);
    } finally {
      setBusy(null);
    }
  };

  const requestPermissions = async () => {
    setBusy("request");
    try {
      const updated = await api.macRemoteRequestPermissions();
      qc.setQueryData(["mac-remote-perms"], updated);
      void qc.invalidateQueries({ queryKey: ["mac-remote-status"] });
    } catch (e) {
      message.error((e as Error).message || t("macRemote.settings.permCheckFailed"));
    } finally {
      setBusy(null);
    }
  };

  const recheckPermissions = async () => {
    setBusy("check");
    try {
      const [updatedPerms, updatedStatus] = await Promise.all([
        api.macRemotePermissions(),
        api.macRemoteStatus(),
      ]);
      qc.setQueryData(["mac-remote-perms"], updatedPerms);
      qc.setQueryData(["mac-remote-status"], updatedStatus);
    } catch (e) {
      message.error((e as Error).message || t("macRemote.settings.permCheckFailed"));
    } finally {
      setBusy(null);
    }
  };

  const openPane = async (pane: PermPane) => {
    setBusy(pane);
    try {
      await api.macRemoteOpenSettings(pane);
    } catch (e) {
      message.error((e as Error).message || t("macRemote.settings.openSettingsFailed"));
    } finally {
      setBusy(null);
    }
  };

  const renderPermTag = (state?: MacPermState) => {
    if (state === "granted") return <Tag color="success">{t("macRemote.settings.granted")}</Tag>;
    if (state === "missing") return <Tag color="warning">{t("macRemote.settings.missing")}</Tag>;
    return <Tag>{t("macRemote.settings.unknown")}</Tag>;
  };

  return (
    <Space direction="vertical" size={10} style={{ width: "100%" }}>
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "flex-start", gap: 16 }}>
        <div style={{ flex: 1, minWidth: 0 }}>
          <div style={{ fontWeight: 500 }}>{t("macRemote.settings.enableTitle")}</div>
          <Text type="secondary" style={{ fontSize: 12 }}>
            {t("macRemote.settings.enableHelp")}
          </Text>
        </div>
        <Switch
          aria-label={t("macRemote.settings.enableTitle")}
          checked={status.enabled}
          loading={busy === "enable"}
          disabled={!!busy && busy !== "enable"}
          onChange={next => void toggleEnabled(next)}
          style={{ flexShrink: 0, marginTop: 2 }}
        />
      </div>

      {status.enabled && allGranted && (
        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", paddingLeft: 2 }}>
          <Tag color="success" style={{ marginInlineEnd: 0 }}>{t("macRemote.settings.permsReady")}</Tag>
        </div>
      )}

      {!status.enabled && showPermsPanel && requiredGranted && (
        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", paddingLeft: 2 }}>
          <Tag color="success" style={{ marginInlineEnd: 0 }}>{t("macRemote.settings.permsReadyToEnable")}</Tag>
        </div>
      )}

      {(status.enabled ? !allGranted : showPermsPanel && !requiredGranted) && (
        <div
          style={{
            padding: "10px 12px",
            borderRadius: 10,
            border: "1px solid var(--border, rgba(15, 23, 42, 0.1))",
            background: "var(--surface-subtle, rgba(15, 23, 42, 0.02))",
          }}
        >
          <Space direction="vertical" size={8} style={{ width: "100%" }}>
            <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, flexWrap: "wrap" }}>
              <Text strong style={{ fontSize: 13 }}>{t("macRemote.settings.permsTitle")}</Text>
              <Space size={6}>
                <Button
                  size="small"
                  type="primary"
                  loading={busy === "request"}
                  disabled={!!busy && busy !== "request"}
                  onClick={() => void requestPermissions()}
                >
                  {t("macRemote.settings.requestPerms")}
                </Button>
                <Button
                  size="small"
                  loading={busy === "check"}
                  disabled={!!busy && busy !== "check"}
                  onClick={() => void recheckPermissions()}
                >
                  {t("macRemote.settings.recheck")}
                </Button>
              </Space>
            </div>
            {PERM_ROWS.map(row => {
              const state = perms?.[row.key];
              return (
                <div
                  key={row.pane}
                  style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8 }}
                >
                  <Space size={8}>
                    <Text style={{ fontSize: 13 }}>{t(row.labelKey)}</Text>
                    {renderPermTag(state)}
                  </Space>
                  {state !== "granted" && (
                    <Button
                      size="small"
                      type="link"
                      style={{ paddingInline: 4 }}
                      loading={busy === row.pane}
                      disabled={!!busy && busy !== row.pane}
                      onClick={() => void openPane(row.pane)}
                    >
                      {t("macRemote.settings.openSettings")}
                    </Button>
                  )}
                </div>
              );
            })}
            <div
              style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8 }}
            >
              <Space size={8}>
                <Text style={{ fontSize: 13 }}>{t("macRemote.settings.permScreenSharing")}</Text>
                {renderPermTag(screenSharingState)}
              </Space>
              {screenSharingState !== "granted" && (
                <Button
                  size="small"
                  type="link"
                  style={{ paddingInline: 4 }}
                  loading={busy === "screen-sharing"}
                  disabled={!!busy && busy !== "screen-sharing"}
                  onClick={() => void openPane("screen-sharing")}
                >
                  {t("macRemote.settings.openSettings")}
                </Button>
              )}
            </div>
            <Text type="secondary" style={{ fontSize: 12 }}>
              {t("macRemote.settings.permsHint")}
            </Text>
          </Space>
        </div>
      )}
    </Space>
  );
}
