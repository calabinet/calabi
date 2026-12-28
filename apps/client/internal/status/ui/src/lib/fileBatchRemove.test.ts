import assert from "node:assert/strict";
import { test } from "node:test";
import type { FileJob, FileReceived, FileSnapshot, FileSource } from "../api/files.ts";
import { partitionSourcesForRemoval, removableRecordAction, runBatchRemove } from "./fileBatchRemove.ts";

const makeJob = (id: string, state: string, sources?: string[]): FileJob => ({
  id,
  peer_ip: "100.64.0.2",
  state,
  sources,
  progress: {
    index: 0,
    count: 1,
    transfer: { id: `t-${id}`, batch: "", batch_count: 1, name: `${id}.bin`, state, size: 10, offset: 0 },
  },
});

const makeReceived = (id: string, state: string): FileReceived => ({
  ip: "100.64.0.3",
  device_key: "k1",
  transfer: { id, batch: "", batch_count: 1, name: `${id}.bin`, state, size: 10, offset: 0 },
});

const makeSource = (id: string): FileSource => ({ id, name: `${id}.txt`, size: 42 });

const makeSnapshot = (sources: FileSource[]): FileSnapshot => ({
  available: true,
  preparing: false,
  receiving: true,
  peers: [],
  sources,
  jobs: [],
  received: [],
});

test("removableRecordAction allows terminal jobs and received transfers only", () => {
  assert.equal(removableRecordAction({ key: "j/1", direction: "outgoing", job: makeJob("1", "sending") }), undefined);
  assert.equal(removableRecordAction({ key: "j/2", direction: "outgoing", job: makeJob("2", "paused") }), undefined);
  assert.deepEqual(
    removableRecordAction({ key: "j/3", direction: "outgoing", job: makeJob("3", "completed") }),
    { action: "forget_job", id: "3" },
  );
  assert.deepEqual(
    removableRecordAction({ key: "j/4", direction: "outgoing", job: makeJob("4", "cancelled") }),
    { action: "forget_job", id: "4" },
  );
  assert.equal(removableRecordAction({ key: "r/1", direction: "incoming", received: makeReceived("1", "receiving") }), undefined);
  assert.equal(removableRecordAction({ key: "r/2", direction: "incoming", received: makeReceived("2", "paused") }), undefined);
  assert.deepEqual(
    removableRecordAction({ key: "r/3", direction: "incoming", received: makeReceived("3", "completed") }),
    { action: "forget_receive", id: "3" },
  );
  assert.deepEqual(
    removableRecordAction({ key: "r/4", direction: "incoming", received: makeReceived("4", "failed") }),
    { action: "forget_receive", id: "4" },
  );
});

test("partitionSourcesForRemoval separates referenced sources from removable ones", () => {
  const sources = [makeSource("s1"), makeSource("s2"), makeSource("s3")];
  const jobs = [makeJob("j1", "completed", ["s2"])];
  const { removable, inUse } = partitionSourcesForRemoval(sources, jobs);
  assert.deepEqual(removable.map(s => s.id), ["s1", "s3"]);
  assert.deepEqual(inUse.map(s => s.id), ["s2"]);
});

test("runBatchRemove executes sequentially, keeps latest snapshot, and reports partial failures", async () => {
  const calls: string[] = [];
  const result = await runBatchRemove(
    [
      { action: "forget_job", id: "j1" },
      { action: "forget_receive", id: "r1" },
      { action: "forget_source", id: "s1" },
    ],
    async action => {
      calls.push(`${action.action}:${action.id}`);
      if (action.id === "r1") throw new Error("stale");
      return makeSnapshot(action.id === "s1" ? [] : [makeSource("s1")]);
    },
  );
  assert.deepEqual(calls, ["forget_job:j1", "forget_receive:r1", "forget_source:s1"]);
  assert.equal(result.removed, 2);
  assert.equal(result.failed, 1);
  assert.equal(result.firstError?.message, "stale");
  assert.deepEqual(result.snapshot?.sources, []);
});
