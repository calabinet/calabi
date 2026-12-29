import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Space, Switch, Tag, Typography, message } from "antd";
import { useTranslation } from "react-i18next";
import { api } from "../api/client";

const { Text } = Typography;

export default function WinRemoteSettings() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);

  const statusQ = useQuery({
    queryKey: ["win-remote-status"],
    queryFn: api.winRemoteStatus,
    staleTime: 10_000,
    retry: false,
  });

  if (!statusQ.data) return null;

  const status = statusQ.data;
  const supported = !!status.supported;

  const toggleEnabled = async (next: boolean) => {
    setBusy(true);
    try {
      const updated = await api.winRemoteSetEnabled(next);
      qc.setQueryData(["win-remote-status"], updated);
    } catch (e) {
      message.error((e as Error).message || t("macRemote.win.settings.toggleFailed"));
    } finally {
      setBusy(false);
    }
  };

  const stateTag = () => {
    if (!supported) return <Tag color="warning">{t("macRemote.win.settings.unsupported")}</Tag>;
    switch (status.state) {
      case "listening":
        return <Tag color="success">{t("macRemote.win.settings.stateListening")}</Tag>;
      case "active":
      case "starting":
        return <Tag color="processing">{t("macRemote.win.settings.stateActive")}</Tag>;
      case "waiting-network":
        return <Tag color="warning">{t("macRemote.win.settings.stateWaiting")}</Tag>;
      default:
        return null;
    }
  };

  return (
    <Space direction="vertical" size={6} style={{ width: "100%" }}>
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "flex-start", gap: 16 }}>
        <div style={{ flex: 1, minWidth: 0 }}>
          <Space size={8} wrap>
            <span style={{ fontWeight: 500 }}>{t("macRemote.win.settings.enableTitle")}</span>
            {status.enabled || !supported ? stateTag() : null}
          </Space>
          <div>
            <Text type="secondary" style={{ fontSize: 12 }}>
              {supported
                ? t("macRemote.win.settings.enableHelp")
                : status.unsupported_reason || t("macRemote.win.settings.unsupported")}
            </Text>
          </div>
          {supported && status.enabled && ["restart", "hdr", "unsupported"].includes(status.privacy_limit ?? "") && (
            <div>
              <Text type="warning" style={{ fontSize: 12 }}>{t(`macRemote.win.settings.privacyLimit.${status.privacy_limit}`)}</Text>
            </div>
          )}
          {status.problem && (
            <div>
              <Text type="warning" style={{ fontSize: 12 }}>{status.problem}</Text>
            </div>
          )}
        </div>
        <Switch
          aria-label={t("macRemote.win.settings.enableTitle")}
          checked={status.enabled}
          loading={busy}
          disabled={busy || !supported}
          onChange={next => void toggleEnabled(next)}
          style={{ flexShrink: 0, marginTop: 2 }}
        />
      </div>
    </Space>
  );
}
