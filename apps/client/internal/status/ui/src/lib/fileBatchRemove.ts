import type { FileJob, FileReceived, FileSnapshot, FileSource } from "../api/files";
import type { FileRecord } from "./fileRecords";

export type FileRemoveAction = { action: "forget_job" | "forget_receive" | "forget_source"; id: string };

export function removableRecordAction(row: FileRecord): FileRemoveAction | undefined {
  if (row.direction === "outgoing") {
    return ["paused", "sending"].includes(row.job.state)
      ? undefined
      : { action: "forget_job", id: row.job.id };
  }
  return ["completed", "cancelled", "failed"].includes(row.received.transfer.state)
    ? { action: "forget_receive", id: row.received.transfer.id }
    : undefined;
}

export function partitionSourcesForRemoval(
  sources: FileSource[],
  jobs: FileJob[] | undefined,
): { removable: FileSource[]; inUse: FileSource[] } {
  const referenced = new Set<string>();
  for (const job of jobs || []) {
    for (const id of job.sources || []) referenced.add(id);
  }
  const removable: FileSource[] = [];
  const inUse: FileSource[] = [];
  for (const source of sources) {
    if (referenced.has(source.id)) inUse.push(source);
    else removable.push(source);
  }
  return { removable, inUse };
}

export async function runBatchRemove(
  actions: FileRemoveAction[],
  dispatch: (action: Record<string, unknown>) => Promise<FileSnapshot>,
): Promise<{ snapshot?: FileSnapshot; removed: number; failed: number; firstError?: Error }> {
  let snapshot: FileSnapshot | undefined;
  let removed = 0;
  let failed = 0;
  let firstError: Error | undefined;
  for (const item of actions) {
    try {
      snapshot = await dispatch(item);
      removed += 1;
    } catch (err) {
      failed += 1;
      if (!firstError) firstError = err instanceof Error ? err : new Error(String(err));
    }
  }
  return { snapshot, removed, failed, firstError };
}

export type RemovableReceived = FileReceived;
