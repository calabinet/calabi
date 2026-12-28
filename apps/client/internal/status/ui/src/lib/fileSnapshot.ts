import type { FileSnapshot } from "../api/files";

// Desktop shell versions that only inject rdp_supported / ssh_supported on
// action="snapshot" omit those fields on mutation responses (forget_job,
// forget_receive, forget_source, receiving, etc.). Preserve the cached desktop
// capability flags whenever a mutation snapshot leaves them undefined so the
// Remote tab does not disappear until the next 1s poll.
export function mergeFileSnapshot(previous: FileSnapshot | undefined, next: FileSnapshot): FileSnapshot {
  if (!previous) return next;
  return {
    ...next,
    ...(next.rdp_supported === undefined && previous.rdp_supported !== undefined ? { rdp_supported: previous.rdp_supported } : {}),
    ...(next.ssh_supported === undefined && previous.ssh_supported !== undefined ? { ssh_supported: previous.ssh_supported } : {}),
    ...(next.rdp_targets === undefined && previous.rdp_targets !== undefined ? { rdp_targets: previous.rdp_targets } : {}),
    ...(next.rdp_delegated_targets === undefined && previous.rdp_delegated_targets !== undefined ? { rdp_delegated_targets: previous.rdp_delegated_targets } : {}),
    ...(next.mac_targets === undefined && previous.mac_targets !== undefined ? { mac_targets: previous.mac_targets } : {}),
    ...(next.win_native_targets === undefined && previous.win_native_targets !== undefined ? { win_native_targets: previous.win_native_targets } : {}),
    ...(next.ssh_targets === undefined && previous.ssh_targets !== undefined ? { ssh_targets: previous.ssh_targets } : {}),
  };
}
