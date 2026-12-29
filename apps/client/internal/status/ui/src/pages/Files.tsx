import { useContext, useEffect, useRef, useState } from "react";
import { Alert, Button, Drawer, Input, Modal, Progress, Segmented, Select, Space, Spin, Switch, Table, Tooltip, Typography, message } from "antd";
import ListSearch from "../components/ListSearch";
import { matchesListSearch } from "../lib/listSearch";
import MeshGlyph, { deviceGlyph, fileGlyph } from "../components/MeshGlyph";
import MeshReceptionLink, { fileReceptionState } from "../components/MeshReceptionLink";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { FileWebContext, fileAction as dispatchFileAction, fileWebRequest as dispatchFileWebRequest, hasBrowserFiles, hasNativeFiles, useFileSupport, type FileSource, type FileSnapshot } from "../api/files";
import { api } from "../api/client";
import { fileTargets } from "../lib/fileTargets";
import { fileRecords, fileRecordMatches, fileRequests, fileJobState, fileJobSummary, fileRecordTime, fileRecordDisplayTime, formatFileTimestamp, type FileRecord } from "../lib/fileRecords";
import { fileErrorKey, fileJobErrorKey } from "../lib/fileErrors";
import { mergeFileSnapshot } from "../lib/fileSnapshot";
import { partitionSourcesForRemoval, removableRecordAction, runBatchRemove, type FileRemoveAction } from "../lib/fileBatchRemove";
import "../styles/files.css";
import FileBrowser from "./FileBrowser";

const bytes = (n: number) => n >= 2 ** 30 ? `${(n / 2 ** 30).toFixed(2)} GiB` : n >= 2 ** 20 ? `${(n / 2 ** 20).toFixed(1)} MiB` : n >= 1024 ? `${(n / 1024).toFixed(1)} KiB` : `${n} B`;
const percent = (offset: number, size: number) => size > 0 ? Math.min(100, Math.floor(offset * 100 / size)) : 100;

export default function Files({ blockIncoming }: { blockIncoming?: boolean }) {
  if (!hasNativeFiles()) return <FileBrowser embedded />;
  return <FileTransfers blockIncoming={blockIncoming} />;
}

export function FileTransfers({ blockIncoming }: { blockIncoming?: boolean }) {
  const context = useContext(FileWebContext);
  const web = context !== null || hasBrowserFiles();
  const fileAction = <T = FileSnapshot,>(a: Record<string, unknown>) => dispatchFileAction<T>(a, context?.base, context?.session);
  const fileWebRequest = <T,>(path: string, body?: unknown) => dispatchFileWebRequest<T>(path, body, context?.base, context?.session);
  const fileQueryKey = web ? ["file-web-files", context?.session] : ["user-files"];
  const { t } = useTranslation();
  const errorText = (error: string) => t(`files.errors.${fileErrorKey(error)}`);
  const qc = useQueryClient();
  const support = useFileSupport();
  const [params] = useSearchParams();
  const location = useLocation();
  const navigate = useNavigate();
  const deviceKey = params.get("device") || "";
  const hint = location.state?.fileTarget as { key: string; name: string; ip: string } | undefined;
  const [peer, setPeer] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [selectedRecords, setSelectedRecords] = useState<string[]>([]);
  const [batchRemoving, setBatchRemoving] = useState(false);
  const [composing, setComposing] = useState(!!deviceKey);
  const [search, setSearch] = useState("");
  const [direction, setDirection] = useState("all");
  const [catalog, setCatalog] = useState<{directory: string; files: {name: string; size: number}[]} | null>(null);
  const [serverSelection, setServerSelection] = useState<string[]>([]);
  const [serverSave, setServerSave] = useState<{id: string; name: string} | null>(null);
  const center = useRef<HTMLDivElement>(null);
  const [compact, setCompact] = useState(false);
  useEffect(() => {
    const element = center.current;
    if (!element) return;
    const update = () => setCompact(element.clientWidth < 660);
    update();
    const observer = new ResizeObserver(update);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  const reviewRequest = params.get("review");
  useEffect(() => { if (reviewRequest === "1") { setSearch(""); setDirection("incoming"); } }, [reviewRequest, location.key]);
  const pickBefore = useRef<Set<string> | null>(null);
  const mesh = useQuery({ queryKey: web ? ["file-web-mesh", context?.session] : ["mesh"], queryFn: () => web ? fileWebRequest<Awaited<ReturnType<typeof api.mesh>>>("mesh") : api.mesh(), enabled: support.data === true, refetchInterval: 3000, retry: false });
  const mutation = useMutation({ mutationFn: (action: Record<string, unknown>) => fileAction(action), onSuccess: snapshot => qc.setQueryData<FileSnapshot>(fileQueryKey, previous => mergeFileSnapshot(previous, snapshot)), onError: (err: Error) => message.error(errorText(err.message)) });
  const busy = mutation.isPending || batchRemoving;
  const query = useQuery({
    queryKey: fileQueryKey,
    queryFn: async () => {
      try {
        return await fileAction({ action: "snapshot" });
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        const cached = qc.getQueryData<FileSnapshot>(fileQueryKey);
        if (cached && /local file agent is busy/i.test(msg)) return cached;
        throw err;
      }
    },
    enabled: support.data === true,
    refetchInterval: busy ? false : 1000,
    retry: false,
  });
  const data = query.data;
  const run = (action: string, args: Record<string, unknown> = {}) => mutation.mutate({ action, ...args });
  const state = (s: string) => t(`files.states.${s}`, { defaultValue: s });
  const executeBatchRemove = async (actions: FileRemoveAction[], onDone?: () => void) => {
    if (!actions.length) return;
    setBatchRemoving(true);
    try {
      const outcome = await runBatchRemove(actions, action => fileAction(action));
      if (outcome.snapshot) {
        qc.setQueryData<FileSnapshot>(fileQueryKey, previous => mergeFileSnapshot(previous, outcome.snapshot!));
      }
      if (outcome.failed > 0 && outcome.removed > 0) {
        message.warning(t("files.removePartialFailed", { removed: outcome.removed, failed: outcome.failed }));
      } else if (outcome.failed > 0 && outcome.firstError) {
        message.error(errorText(outcome.firstError.message));
      }
      onDone?.();
    } finally {
      setBatchRemoving(false);
    }
  };
  const remove = (action: string, id: string) => {
    if (action === "forget_source" && (data?.jobs || []).some(job => job.sources?.includes(id))) {
      const name = data?.sources?.find(source => source.id === id)?.name || "";
      Modal.info({ title: t("files.sourceInUseTitle"), content: t("files.errors.sourceInUse"), closable: true, okText: t("files.viewSourceRecords"), onOk: () => { setComposing(false); setDirection("outgoing"); setSearch(name); } });
      return;
    }
    return Modal.confirm({ title: t("files.remove"), content: t(action === "forget_source" ? "files.removeSourceConfirm" : "files.removeConfirm"), onOk: () => mutation.mutateAsync({ action, id }).then(() => undefined) });
  };
  const maintain = (operation: "renew" | "reset") => Modal.confirm({ title: t(`files.identity${operation === "renew" ? "Renew" : "Reset"}`), content: t("files.identityConfirm"), onOk: () => mutation.mutateAsync({ action: `identity_${operation}`, confirmed: true }).then(() => undefined) });
  const targets = fileTargets(mesh.data?.up ? mesh.data.peers || [] : [], data?.peers || []);
  const target = targets.find(p => p.key === (deviceKey || peer));
  const targetLabel = target || (hint?.key === deviceKey ? hint : undefined);
  const targetDevice = mesh.data?.peers?.find(p => p.public_key === (deviceKey || peer));
  const targetStatus = target?.status || "notReady";
  const peerName = (ip: string, key?: string) => targets.find(target => key ? target.key === key : target.ip === ip)?.name || ip;
  const receivedMatches = (row: NonNullable<typeof data>["received"][number]) => matchesListSearch(search, row.transfer.name, row.ip, peerName(row.ip, row.device_key));
  const requests = fileRequests(data?.received || []).filter(request => request.waiting.some(receivedMatches));
  const records = fileRecords(data || { jobs: [], received: [] });
  const visible = records.filter(row => (direction === "all" || row.direction === direction) && (row.direction === "incoming" ? receivedMatches(row.received) : matchesListSearch(search, row.job.progress.transfer?.name, row.job.peer_ip, peerName(row.job.peer_ip), ...(row.job.sources || []).map(id => data?.sources.find(source => source.id === id)?.name))));
  const directionBadge = (outgoing: boolean) => <span className={`files-direction ${outgoing ? "outgoing" : "incoming"}`}><MeshGlyph name={outgoing ? "upload" : "inbox"} />{t(outgoing ? "files.outgoing" : "files.incoming")}</span>;
  const selectedFiles = (data?.sources || []).filter(source => selected.includes(source.id));
  const selectedBytes = selectedFiles.reduce((sum, source) => sum + source.size, 0);

  useEffect(() => {
    if (location.pathname !== "/mesh/files") { setComposing(false); }
    else if (deviceKey) setComposing(true);
  }, [deviceKey, location.key, location.pathname]);

  useEffect(() => {
    if (!data) return;
    setSelected(previous => previous.filter(id => data.sources.some(source => source.id === id)));
    const removableKeys = new Set(
      fileRecords(data)
        .filter(row => removableRecordAction(row) !== undefined)
        .map(row => row.key),
    );
    setSelectedRecords(previous => {
      const next = previous.filter(key => removableKeys.has(key));
      return next.length === previous.length ? previous : next;
    });
    if (pickBefore.current && !data.preparing) {
      const before = pickBefore.current;
      setSelected(previous => [...new Set([...previous, ...data.sources.filter(source => !before.has(source.id)).map(source => source.id)])]);
      pickBefore.current = null;
    }
  }, [data]);

  const closeComposer = () => {
    setComposing(false);
  };
  const chooseFiles = async () => {
    if (web) {
      try { setCatalog(await fileWebRequest("catalog")); setServerSelection([]); } catch { message.error(t("files.web.directoryError")); }
      return;
    }
    pickBefore.current = new Set(data?.sources.map(source => source.id) || []);
    const snapshot = await mutation.mutateAsync({ action: "pick" }).catch(() => null);
    if (!snapshot) { pickBefore.current = null; return; }
    if (!snapshot.preparing && pickBefore.current) {
      const before = pickBefore.current;
      setSelected(previous => [...new Set([...previous, ...snapshot.sources.filter(source => !before.has(source.id)).map(source => source.id)])]);
      pickBefore.current = null;
    }
  };
  const send = async () => {
    if (!data?.available || !target || target.status !== "ready" || !selectedFiles.length || data.preparing) return;
    const sent = await mutation.mutateAsync({ action: "send", peer: target.ip, ids: selectedFiles.map(source => source.id) }).catch(() => null);
    if (sent) { setSelected([]); setSearch(""); setDirection("outgoing"); closeComposer(); }
  };

  const task = (row: FileRecord) => {
    const outgoing = row.direction === "outgoing";
    const job = row.direction === "outgoing" ? row.job : undefined;
    const incoming = row.direction === "incoming" ? row.received : undefined;
    const transfer = job?.progress.transfer || incoming!.transfer;
    const taskError = fileJobErrorKey(job);
    const preparation = job?.state === "sending" ? job.progress.preparation : undefined;
    const status = job ? fileJobState(job) : transfer.state === "cancelled" && transfer.stop_reason ? transfer.stop_reason : transfer.state;
    const ip = job?.peer_ip || incoming!.ip;
    const label = peerName(ip, incoming?.device_key);
    const name = transfer.name || (job && data?.sources.find(source => source.id === job.sources?.[0])?.name) || t("files.unnamed");
    const summary = job ? fileJobSummary(job, data?.sources || []) : undefined;
    const batchFiles = summary && summary.files.length > 1 ? summary.files : undefined;
    const count = job?.progress.count || transfer.batch_count || 1;
    const active = fileRecordMatches(row, "active");
    const rate = job ? status === "sending" ? job.rate_bps : 0 : status === "receiving" ? transfer.rate_bps : 0;
    const remaining = job?.remaining_seconds || transfer.remaining_seconds || 0;
    const progress = preparation?.phase === "hashing" ? percent(preparation.bytes, preparation.size) : percent(summary?.offset ?? transfer.offset, summary?.size ?? transfer.size);
    const showProgress = !!preparation && preparation.phase === "hashing" || active && job?.state !== "cancelled" && status !== "connecting" && status !== "waiting";
    const timestamp = formatFileTimestamp(fileRecordDisplayTime(row));
    return { key: row.key, created: fileRecordTime(row), removable: removableRecordAction(row), direction: directionBadge(outgoing), file: <div className="files-task-file">
      <span className="files-file-icon"><MeshGlyph name={batchFiles ? "transfer" : fileGlyph(name)} /></span><div className="files-task-description">
        {batchFiles ? <div className="files-batch-list">{batchFiles.map((file, index) => <div className="files-batch-file" key={`${index}/${file.id}`}><MeshGlyph name={fileGlyph(file.name)} /><div><Typography.Text className="files-task-name">{file.name || t("files.unnamed")}</Typography.Text><Typography.Text type="secondary" className="files-secondary">{bytes(file.size)}</Typography.Text></div></div>)}</div> : <Typography.Text className="files-task-name">{name}</Typography.Text>}
        <div className="files-task-context">{directionBadge(outgoing)}<span className="files-task-peer">{t(outgoing ? "files.toPeer" : "files.fromPeer", { device: label })}</span>{label !== ip && <span className="files-peer-ip">{ip}</span>}{timestamp && <time className="files-task-time" dateTime={new Date(fileRecordDisplayTime(row)).toISOString()} title={timestamp.full}>{timestamp.short}</time>}</div>
        {count > 1 && <Typography.Text type="secondary" className="files-secondary">{job && job.state !== "completed" ? t("files.batchPosition", { index: Math.min(job.progress.index + 1, count), count }) : t("files.batchCount", { count })}</Typography.Text>}
      </div></div>, progress: <div className="files-task-progress">
        <div className="files-progress-meta"><Typography.Text type={taskError || status === "failed" ? "warning" : "secondary"}>{state(status)}</Typography.Text>{showProgress && <span>{progress}%</span>}</div>
        {showProgress && <Progress size="small" strokeWidth={4} showInfo={false} percent={progress} />}
        {preparation?.phase === "hashing" && <Typography.Text type="secondary" className="files-secondary">{t("files.hashProgress", { name: preparation.name, current: bytes(preparation.bytes), total: bytes(preparation.size), index: preparation.index + 1, count: preparation.count })}</Typography.Text>}
        <Typography.Text type="secondary" className="files-secondary">{job && preparation ? t("files.transferred") : ""} {bytes(summary?.offset ?? transfer.offset ?? 0)} / {bytes(summary?.size ?? transfer.size ?? 0)}</Typography.Text>
        {batchFiles && active && <Typography.Text type="secondary" className="files-secondary">{preparation?.name || name}</Typography.Text>}
        {(status === "sending" || status === "receiving") && <Typography.Text type="secondary" className="files-secondary">{rate ? t("files.rateEta", { rate: bytes(rate), seconds: remaining }) : t("files.measuringRate")}</Typography.Text>}
        {taskError && <Typography.Text type="danger" className="files-task-error">{t(`files.errors.${taskError}`)}</Typography.Text>}
        {job?.cancel_pending && job.stop_reason && <Typography.Text type="secondary" className="files-secondary">{state("cancelPending")}</Typography.Text>}
      </div>, actions: <Space size={4} wrap className="files-task-actions">
        {job ? <>
          {job.state === "sending" && <Tooltip title={t("files.pause")}><Button type="text" aria-label={t("files.pause")} icon={<MeshGlyph name="pause" />} disabled={busy} onClick={() => run("pause", { id: job.id })} /></Tooltip>}
          {job.state === "paused" && <Tooltip title={t(job.error ? "files.retry" : "files.resume")}><Button type="text" aria-label={t(job.error ? "files.retry" : "files.resume")} icon={<MeshGlyph name="play" />} disabled={busy} onClick={() => run("resume", { id: job.id, peer: job.peer_ip })} /></Tooltip>}
          {["paused", "sending"].includes(job.state) ? <Tooltip title={t("files.cancel")}><Button type="text" aria-label={t("files.cancel")} icon={<MeshGlyph name="close" />} disabled={busy} onClick={() => run("cancel", { id: job.id })} /></Tooltip> : <Tooltip title={t("files.remove")}><Button type="text" aria-label={t("files.remove")} icon={<MeshGlyph name="trash" />} disabled={busy} onClick={() => remove("forget_job", job.id)} /></Tooltip>}
        </> : <>
          {transfer.state === "completed" && <Button type="link" disabled={busy} onClick={() => web ? setServerSave({id:transfer.id,name:transfer.name}) : run("save", { id: transfer.id })}>{t("files.save")}</Button>}
          {["accepted", "receiving", "waiting_sender"].includes(transfer.state) && <Tooltip title={t(transfer.pause_supported ? "files.pause" : "files.updateSender")}><Button type="text" aria-label={t("files.pause")} icon={<MeshGlyph name="pause" />} disabled={busy || !transfer.pause_supported} onClick={() => run("pause_receive", { id: transfer.id })} /></Tooltip>}
          {transfer.state === "paused" && <Tooltip title={t("files.resume")}><Button type="text" aria-label={t("files.resume")} icon={<MeshGlyph name="play" />} disabled={busy} onClick={() => run("resume_receive", { id: transfer.id })} /></Tooltip>}
          {["accepted", "receiving", "paused", "waiting_sender"].includes(transfer.state) && <Button type="text" aria-label={t("files.cancel")} icon={<MeshGlyph name="close" />} disabled={busy} onClick={() => run("cancel_receive", { id: transfer.id })} />}
          {["completed", "cancelled", "failed"].includes(transfer.state) && <Button type="text" aria-label={t("files.remove")} icon={<MeshGlyph name="trash" />} disabled={busy} onClick={() => remove("forget_receive", transfer.id)} />}
        </>}
      </Space> };
  };

  const waitingRows = requests.map(request => {
    const first = request.waiting[0];
    const total = request.waiting.reduce((sum, row) => sum + row.transfer.size, 0);
    const created = Math.max(...request.rows.map(row => row.transfer.created_unix_ms || 0));
    const timestamp = formatFileTimestamp(created);
    return {
      key: `request/${request.key}`,
      created,
      removable: undefined as FileRemoveAction | undefined,
      file: <div className="files-task-file"><span className="files-file-icon"><MeshGlyph name="inbox" /></span><div className="files-task-description">
        {request.waiting.map(row => <Typography.Text key={row.transfer.id} className="files-task-name">{row.transfer.name}</Typography.Text>)}
        <div className="files-task-context">{directionBadge(false)}<span className="files-task-peer">{t("files.fromPeer", { device: peerName(first.ip, first.device_key) })}</span>{peerName(first.ip, first.device_key) !== first.ip && <span className="files-peer-ip">{first.ip}</span>}{timestamp && <time className="files-task-time" dateTime={new Date(created).toISOString()} title={timestamp.full}>{timestamp.short}</time>}</div>
      </div></div>,
      progress: <div className="files-task-progress"><Typography.Text type="secondary">{state("waiting")}</Typography.Text><Typography.Text className="files-secondary">{t("files.batchCount", { count: request.waiting.length })} · {bytes(total)}</Typography.Text>{!request.complete && <span className="files-secondary">{t("files.waitingBatch")}</span>}</div>,
      actions: <Space wrap className="files-task-actions"><Button size="small" type="text" disabled={busy} onClick={() => run("decide", { ids: request.waiting.map(row => row.transfer.id), accept: false })}>{t("files.decline")}</Button><Button size="small" type="primary" disabled={busy || !request.complete} onClick={() => Modal.confirm({ title: t("files.accept"), content: <ul>{request.waiting.map(row => <li key={row.transfer.id}>{row.transfer.name} · {bytes(row.transfer.size)}</li>)}</ul>, onOk: () => mutation.mutateAsync({ action: "decide", ids: request.waiting.map(row => row.transfer.id), accept: true }).then(() => undefined) })}>{t("files.acceptShort")}</Button></Space>,
    };
  });
  const rows = [...(direction !== "outgoing" ? waitingRows.map(row => ({ ...row, direction: directionBadge(false) })) : []), ...visible.map(task)];
  const selectedRemovableRows = rows.filter(row => row.removable && selectedRecords.includes(row.key));
  const removeSelectedLabel = t("files.removeSelected", { count: selectedRemovableRows.length });
  const removeSelectedRecords = () => {
    const actions = selectedRemovableRows.map(row => row.removable!);
    if (!actions.length) return;
    const keysToClear = new Set(selectedRemovableRows.map(row => row.key));
    Modal.confirm({
      title: t("files.remove"),
      content: t("files.removeSelectedConfirm", { count: actions.length }),
      okButtonProps: { danger: true },
      onOk: () => executeBatchRemove(actions, () => setSelectedRecords(previous => previous.filter(key => !keysToClear.has(key)))),
    });
  };
  const removeSelectedSources = () => {
    if (!selectedFiles.length) return;
    const { removable, inUse } = partitionSourcesForRemoval(selectedFiles, data?.jobs);
    if (!removable.length) {
      const name = inUse.length === 1 ? inUse[0].name : "";
      Modal.info({
        title: t("files.sourceInUseTitle"),
        content: t("files.errors.sourceInUse"),
        closable: true,
        okText: t("files.viewSourceRecords"),
        onOk: () => { setComposing(false); setDirection("outgoing"); setSearch(name); },
      });
      return;
    }
    Modal.confirm({
      title: t("files.remove"),
      content: inUse.length
        ? t("files.removeSourcesPartialConfirm", { count: removable.length, inUse: inUse.length })
        : t("files.removeSourcesConfirm", { count: removable.length }),
      okButtonProps: { danger: true },
      onOk: () => executeBatchRemove(removable.map(source => ({ action: "forget_source" as const, id: source.id }))),
    });
  };

  return <div ref={center} className={`files-center${compact ? " files-center-compact" : ""}`}>
    <Modal title={t("files.web.choose")} open={!!catalog} onCancel={() => setCatalog(null)} okText={t("files.choose")} confirmLoading={busy} okButtonProps={{ disabled: !serverSelection.length }} onOk={async () => { const previous=new Set(data?.sources.map(s=>s.id)||[]); const snapshot=await mutation.mutateAsync({action:"web_stage",names:serverSelection}).catch(()=>null); if(snapshot){setSelected(old=>[...new Set([...old,...snapshot.sources.filter(s=>!previous.has(s.id)).map(s=>s.id)])]);setCatalog(null);} }}>
      <Typography.Paragraph type="secondary">{catalog?.directory}</Typography.Paragraph>
      <Table size="small" rowKey="name" pagination={{pageSize:8}} dataSource={catalog?.files || []} rowSelection={{selectedRowKeys:serverSelection,onChange:keys=>setServerSelection(keys.map(String)),getCheckboxProps:row=>({disabled:serverSelection.length>=32&&!serverSelection.includes(row.name)})}} columns={[{title:t("files.name"),dataIndex:"name",render:(name:string)=><span style={{overflowWrap:"anywhere"}}>{name}</span>},{title:t("files.size"),dataIndex:"size",width:100,render:bytes}]} />
      <Typography.Text type="secondary">{t("files.web.directoryHint")}</Typography.Text>
    </Modal>
    <Modal title={t("files.web.save")} open={!!serverSave} onCancel={()=>setServerSave(null)} confirmLoading={busy} okButtonProps={{disabled:!serverSave?.name.trim()}} onOk={async()=>{if(serverSave && await mutation.mutateAsync({action:"web_save",id:serverSave.id,name:serverSave.name}).catch(()=>null)){setServerSave(null);message.success(t("files.web.saved"));}}}>
      <Typography.Paragraph>{t("files.web.saveHint")}</Typography.Paragraph>
      <Input aria-label={t("files.web.filename")} value={serverSave?.name||""} onChange={e=>setServerSave(old=>old?{...old,name:e.target.value}:null)} />
    </Modal>
    <div className="files-toolbar">
      {web
        ? <Space size={7}><Switch size="small" aria-label={t("files.receiving")} checked={data?.service?.receiving_requested ?? data?.receiving ?? false} disabled={(!data?.available && (!data?.service || !data.service.receiving_requested)) || busy} loading={busy} onChange={enabled => run("receiving", { enabled })} /><Typography.Text type="secondary">{t("files.receivingShort")}</Typography.Text></Space>
        : data
          ? <MeshReceptionLink kind="files" state={fileReceptionState(data, blockIncoming)} />
          : <Typography.Text type="secondary">{t("mesh.reception.files")} · {
            t(support.data === false || support.isError || query.isError ? "mesh.reception.unavailable" : "mesh.reception.waiting")
          }</Typography.Text>}
      <Button type="primary" icon={<MeshGlyph name="plus" />} disabled={!data?.available} onClick={() => setComposing(true)}>{t("files.send")}</Button>
    </div>
    {data?.service?.receiving_requested && !data.receiving && !data.unavailable_reason && <Alert type="info" message={t("files.service.waiting")} />}
    {data?.service?.error && !data.unavailable_reason && <Alert type="warning" message={t(data.service.managed ? "files.service.issue" : "files.receivingRestoreError")} />}
    {support.isPending && <Spin />}
    {support.data === false && <Alert type="info" message={t("files.unavailable")} />}
    {support.error && <Alert type="warning" message={t("files.bridgeUnavailable")} description={errorText(support.error.message)} action={<Button onClick={() => support.refetch()}>{t("files.retry")}</Button>} />}
    {query.isPending && support.data === true && <Spin />}
    {query.error && <Alert type="error" message={errorText(query.error.message)} action={<Button onClick={() => query.refetch()}>{t("files.retry")}</Button>} />}
    {data?.unavailable_reason && !data.identity?.needs_repair && <Alert type="warning" message={data.service?.managed ? t("files.service.offline") : errorText(data.unavailable_reason)} />}
    {mesh.error && !data?.unavailable_reason && <Alert type="warning" message={t("files.devicesError")} action={<Button onClick={() => mesh.refetch()}>{t("files.retry")}</Button>} />}
    {data?.identity?.needs_repair && <Alert type="warning" message={t("files.identityUnavailable")} action={!web && <Button onClick={() => maintain("reset")}>{t("files.identityReset")}</Button>} />}
    {data && <>
      <div className="list-toolbar">
        <Segmented aria-label={t("files.direction")} value={direction} onChange={value => setDirection(String(value))} options={[{ value: "all", label: t("files.filters.all") }, { value: "incoming", label: t("files.incoming"), icon: <MeshGlyph name="inbox" /> }, { value: "outgoing", label: t("files.outgoing"), icon: <MeshGlyph name="upload" /> }]} />
        <ListSearch placeholder={t("listSearch.files")} value={search} onChange={setSearch} />
      </div>
      <Table className="files-records" tableLayout="fixed" size="middle" rowKey="key" dataSource={[...rows].sort((a, b) => (b.created || 0) - (a.created || 0) || a.key.localeCompare(b.key))} rowSelection={{ columnWidth: 36, selectedRowKeys: selectedRecords, onChange: keys => setSelectedRecords(keys.map(String)), getCheckboxProps: row => ({ disabled: !row.removable || busy }) }} pagination={{ pageSize: 20, showSizeChanger: false }} locale={{ emptyText: t(search.trim() ? "listSearch.noMatches" : "files.emptyRecords") }} columns={[
        { title: t("files.fileAndDevice"), dataIndex: "file", key: "file", className: "files-record-file" },
        { title: t("files.transferProgress"), dataIndex: "progress", key: "progress", width: "35%", className: "files-record-progress" },
        {
          title: (
            <div className="files-record-actions-title">
              {selectedRemovableRows.length ? (
                <Tooltip title={removeSelectedLabel}>
                  <Button danger size="small" aria-label={removeSelectedLabel} icon={<MeshGlyph name="trash" />} disabled={busy} onClick={removeSelectedRecords}>
                    {t("files.remove")} ({selectedRemovableRows.length})
                  </Button>
                </Tooltip>
              ) : t("files.actions")}
            </div>
          ),
          dataIndex: "actions", key: "actions", width: 160, className: "files-record-actions", align: "right",
        },
      ]} />
    </>}

    <Drawer rootClassName="files-send-drawer" title={t("files.send")} open={composing} onClose={closeComposer} afterOpenChange={open => { if (!open && deviceKey) navigate("/mesh/files", { replace: true, state: null }); }} width={440} closeIcon={<MeshGlyph name="close" />} footer={<><div className="files-compose-footer"><Typography.Text type="secondary">{t("files.selectionTotal", { count: selectedFiles.length, size: bytes(selectedBytes) })}</Typography.Text><Button type="primary" icon={<MeshGlyph name="send" />} loading={busy} disabled={!data?.available || data.preparing || !selectedFiles.length || targetStatus !== "ready"} onClick={send}>{t("files.sendCount", { count: selectedFiles.length })}</Button></div><Typography.Text className="files-fine">{t("files.confirmHint")}</Typography.Text></>}>
      <Space direction="vertical" size="middle" style={{ width: "100%" }}>
        {!deviceKey && <div><Typography.Text className="files-field-label">{t("files.device")}</Typography.Text><Select aria-label={t("files.device")} style={{ width: "100%" }} value={peer || undefined} loading={mesh.isLoading} placeholder={t("files.device")} onChange={setPeer} notFoundContent={t("files.noDevices")} options={targets.map(p => ({ value: p.key, label: `${p.name || p.ip || p.key}${p.ip ? ` · ${p.ip}` : ""}${p.status === "ready" ? "" : ` · ${t(`files.targetStatus.${p.status}`)}`}` }))} /></div>}
        {(deviceKey || peer) && <div><Typography.Text className="files-field-label">{t("files.targetLabel")}</Typography.Text><div className="files-send-target"><span className="files-file-icon"><MeshGlyph name={deviceGlyph(targetDevice?.os)} /></span><div className="files-target-name"><Typography.Text strong>{targetLabel?.name || targetLabel?.ip || deviceKey || peer}</Typography.Text>{targetLabel?.ip && <Typography.Text className="files-secondary files-peer-ip">{targetLabel.ip}</Typography.Text>}</div><span className={`files-ready ${targetStatus === "ready" ? "" : "files-not-ready"}`}>{t(targetStatus === "ready" ? "files.peerReady" : `files.targetStatus.${targetStatus}`)}</span></div></div>}
        {(deviceKey || peer) && targetStatus !== "ready" && <Alert type="info" message={t(`files.targetStatus.${targetStatus}`)} description={t(targetStatus === "receivingOff" ? "files.enablePeerReception" : "files.preparePeer")} />}
        <div className="files-picker"><MeshGlyph name="upload" /><Typography.Text>{t("files.selectHint")}</Typography.Text><Button icon={<MeshGlyph name="plus" />} loading={busy || data?.preparing} disabled={!data?.available} onClick={chooseFiles}>{t("files.choose")}</Button><Typography.Text type="secondary">{t("files.maxBatch")}</Typography.Text></div>
        {data?.preparing && <Button onClick={() => run("cancel_preparing")}>{t("files.cancelPreparation")}</Button>}
        {data?.preparation_error && <Alert type="error" message={errorText(data.preparation_error)} />}
        {!!data?.sources.length && <div>
          {selectedFiles.length > 0 && <div className="files-source-toolbar">
            <Button size="small" type="text" danger icon={<MeshGlyph name="trash" />} disabled={busy || data.preparing} onClick={removeSelectedSources}>{t("files.removeSelected", { count: selectedFiles.length })}</Button>
          </div>}
          <Table<FileSource> className="files-source-table" tableLayout="fixed" size="middle" rowKey="id" pagination={false} dataSource={data.sources} rowSelection={{ columnWidth: 32, selectedRowKeys: selected, onChange: keys => setSelected(keys.map(String)) }} columns={[
            { title: t("files.name"), dataIndex: "name", render: (name, source) => <span className="files-source-file"><MeshGlyph name={fileGlyph(name)} /><span className="files-source-description"><span className="files-source-name">{name}</span><span className="files-source-size">{bytes(source.size)}</span></span></span> },
            { title: t("files.actions"), key: "actions", width: 48, align: "right", render: (_, source) => <Tooltip title={t("files.remove")}><Button type="text" aria-label={t("files.removeFile", { name: source.name })} icon={<MeshGlyph name="close" />} disabled={busy || data.preparing} onClick={() => remove("forget_source", source.id)} /></Tooltip> },
          ]} />
        </div>}

      </Space>
    </Drawer>

  </div>;
}
