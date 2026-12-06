// Node addresses occupy 100.64.0.0/11; aliases occupy 100.96.0.0/11.
// WireGuard can return allowed prefixes in any order, including target /32s.
export function peerAddresses(allowed: string[] = []): { overlay: string; routes: string[]; exits: string[] } {
  const overlayPrefix = allowed.find((cidr) => {
    const match = /^(100)\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\/32$/.exec(cidr);
    return !!match && Number(match[2]) >= 64 && Number(match[2]) <= 95 &&
      Number(match[3]) <= 255 && Number(match[4]) <= 255;
  });
  return {
    overlay: overlayPrefix?.replace(/\/32$/, "") || "",
    routes: [...new Set(allowed.filter((cidr) => cidr !== overlayPrefix && cidr !== "0.0.0.0/0" && cidr !== "::/0"))],
    exits: [...new Set(allowed.filter((cidr) => cidr === "0.0.0.0/0" || cidr === "::/0"))],
  };
}

export interface PeerSubnetAlias {
  alias: string;
  real: string;
}

export interface PeerSubnetRow {
  key: string;
  prefix?: string;
  alias?: string;
  kind: "subnet" | "exit";
}

function isAliasPoolCidr(cidr: string): boolean {
  const match = /^(100)\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\/(\d{1,2})$/.exec(cidr);
  return !!match && Number(match[2]) >= 96 && Number(match[2]) <= 127 &&
    Number(match[3]) <= 255 && Number(match[4]) <= 255 && Number(match[5]) <= 32;
}

export function peerSubnetRows(allowed: string[] = [], aliases: PeerSubnetAlias[] = []): PeerSubnetRow[] {
  const { routes, exits } = peerAddresses(allowed);
  const routeSet = new Set(routes);
  const activeAliases = aliases.filter((a) => a.alias && a.real && routeSet.has(a.alias));
  const matchedAliases = new Set(activeAliases.map((a) => a.alias));
  const aliasByReal = new Map<string, string>();
  for (const a of activeAliases) {
    if (!aliasByReal.has(a.real)) aliasByReal.set(a.real, a.alias);
  }
  const shownReals = new Set<string>();
  const rows: PeerSubnetRow[] = [];
  for (const cidr of routes) {
    if (matchedAliases.has(cidr)) continue;
    if (isAliasPoolCidr(cidr)) {
      rows.push({ key: `alias:${cidr}`, alias: cidr, kind: "subnet" });
      continue;
    }
    const alias = aliasByReal.get(cidr);
    if (alias) shownReals.add(cidr);
    rows.push({ key: cidr, prefix: cidr, ...(alias ? { alias } : {}), kind: "subnet" });
  }
  for (const a of activeAliases) {
    if (shownReals.has(a.real)) continue;
    shownReals.add(a.real);
    rows.push({ key: a.real, prefix: a.real, alias: a.alias, kind: "subnet" });
  }
  for (const exit of exits) {
    rows.push({ key: exit, prefix: exit, kind: "exit" });
  }
  return rows;
}
