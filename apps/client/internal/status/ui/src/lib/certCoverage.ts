// certCoverage.ts — shared certificate-coverage helpers for the local daemon UI.
//
// Mirrors apps/bff-console/internal/handlers/inherited_cert.go so the desktop
// client SPA agrees with bff-console on whether an org's live certificates
// cover a given hostname (exact match or single-label wildcard).

export interface CertSummary {
  id: number;
  name?: string;
  subject?: string;
  sans?: string[];
  not_after?: string;
  revoked_at?: string;
}

export interface CertIssueTask {
  task_id: string;
  status: "pending" | "issuing" | "ready" | "failed" | string;
  last_error?: string;
  cert?: CertSummary;
}

/** Exact match or single-label wildcard (RFC 6125 subset matching domain inheritance). */
export function sanCovers(san: string, host: string): boolean {
  const s = (san || "").trim().toLowerCase();
  const h = (host || "").trim().toLowerCase();
  if (!s || !h) return false;
  if (s === h) return true;
  if (!s.startsWith("*.")) return false;
  const suffix = s.slice(2);
  const dot = h.indexOf(".");
  return dot > 0 && h.slice(dot + 1) === suffix;
}

/** Whether a certificate is currently usable (not revoked and not expired). */
export function isLiveCert(c: CertSummary, nowMs = Date.now()): boolean {
  if (c.revoked_at) return false;
  if (c.not_after) {
    const exp = Date.parse(c.not_after);
    if (!Number.isNaN(exp) && exp <= nowMs) return false;
  }
  return true;
}

/** Returns the first live certificate covering `host`, if any. */
export function findCoveringCert(certs: CertSummary[], host?: string): CertSummary | undefined {
  const h = (host || "").trim().toLowerCase();
  if (!h) return undefined;
  const now = Date.now();
  return certs.find((c) => {
    if (!isLiveCert(c, now)) return false;
    const names = c.sans && c.sans.length > 0 ? c.sans : c.subject ? [c.subject] : [];
    return names.some((n) => sanCovers(n, h));
  });
}

/**
 * Reports whether `host` belongs to one of the org's verified custom domains
 * (exact match or single-label child). Names outside this set on http/https
 * tunnels are platform subdomains covered by the platform wildcard certificate.
 */
export function isOrgCustomDomain(host: string | undefined, verifiedDomains: string[]): boolean {
  const h = (host || "").trim().toLowerCase();
  if (!h || verifiedDomains.length === 0) return false;
  for (const raw of verifiedDomains) {
    const d = raw.trim().toLowerCase();
    if (!d) continue;
    if (h === d) return true;
    const dot = h.indexOf(".");
    if (dot > 0 && h.slice(dot + 1) === d) return true;
  }
  return false;
}
