import assert from "node:assert/strict";
import { test } from "node:test";
import type { FileSnapshot } from "../api/files.ts";
import { mergeFileSnapshot } from "./fileSnapshot.ts";

const base = (extra: Partial<FileSnapshot> = {}): FileSnapshot => ({
  available: true,
  preparing: false,
  receiving: true,
  peers: [],
  sources: [],
  jobs: [],
  received: [],
  ...extra,
});

test("preserves desktop remote capability flags when a mutation snapshot omits them", () => {
  const previous = base({ rdp_supported: true, ssh_supported: true });
  const mutationReply = base({ sources: [] });
  const merged = mergeFileSnapshot(previous, mutationReply);
  assert.equal(merged.rdp_supported, true);
  assert.equal(merged.ssh_supported, true);
});

test("accepts explicit capability updates including false", () => {
  const previous = base({ rdp_supported: true, ssh_supported: true });
  const next = base({ rdp_supported: false, ssh_supported: false });
  const merged = mergeFileSnapshot(previous, next);
  assert.equal(merged.rdp_supported, false);
  assert.equal(merged.ssh_supported, false);
});

test("returns next directly when no previous snapshot exists", () => {
  const next = base();
  assert.deepEqual(mergeFileSnapshot(undefined, next), next);
});
