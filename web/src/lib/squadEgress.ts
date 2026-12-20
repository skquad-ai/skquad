import { apiGet, apiPut } from "./api";

// ADR-0029: the public hosts a squad's agents may reach through the
// platform's proxy (GET/PUT /squads/{id}/egress; the owner writes, the
// owner or a platform admin reads). The control plane validates and
// warns; this module reads, writes and explains.

export type EgressGrant = {
  readonly cidr: string;
  readonly except?: readonly string[];
  readonly ports?: readonly number[];
  readonly description?: string;
};

export type EgressPreset = {
  readonly id: string;
  readonly label: string;
  readonly hosts: readonly string[];
};

export type SquadEgressView = {
  readonly hosts: readonly string[];
  // Direct network grants. The page shows them and sends them back
  // unchanged: the PUT takes the whole settings.
  readonly allow: readonly EgressGrant[];
  readonly warnings: readonly string[];
  readonly presets: readonly EgressPreset[];
  // Whether the platform runs agent internet access. When false the
  // hosts are stored but no agent reaches them yet.
  readonly active: boolean;
  readonly etag: string;
};

// The control plane's limit (domain.MaxEgressHosts).
export const MAX_EGRESS_HOSTS = 100;

function strings(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((s): s is string => typeof s === "string") : [];
}

function parseGrant(raw: unknown): EgressGrant | null {
  if (!raw || typeof raw !== "object") return null;
  const o = raw as Record<string, unknown>;
  if (typeof o.cidr !== "string") return null;
  const grant: { cidr: string; except?: string[]; ports?: number[]; description?: string } = { cidr: o.cidr };
  if (Array.isArray(o.except)) grant.except = strings(o.except);
  if (Array.isArray(o.ports)) grant.ports = o.ports.filter((p): p is number => typeof p === "number");
  // An empty description is no description (the API omits it).
  if (typeof o.description === "string" && o.description !== "") grant.description = o.description;
  return grant;
}

function parsePreset(raw: unknown): EgressPreset | null {
  if (!raw || typeof raw !== "object") return null;
  const o = raw as Record<string, unknown>;
  if (typeof o.id !== "string" || typeof o.label !== "string") return null;
  const hosts = strings(o.hosts);
  return hosts.length > 0 ? { id: o.id, label: o.label, hosts } : null;
}

export function parseSquadEgressView(raw: unknown): SquadEgressView {
  const o = raw && typeof raw === "object" ? (raw as Record<string, unknown>) : {};
  const list = (v: unknown) => (Array.isArray(v) ? v : []);
  return {
    hosts: strings(o.hosts),
    allow: list(o.allow)
      .map(parseGrant)
      .filter((g): g is EgressGrant => g !== null),
    warnings: strings(o.warnings),
    presets: list(o.presets)
      .map(parsePreset)
      .filter((p): p is EgressPreset => p !== null),
    active: o.active === true,
    etag: typeof o.etag === "string" ? o.etag : "",
  };
}

function egressPath(squadId: string): string {
  return `/squads/${encodeURIComponent(squadId)}/egress`;
}

export async function readSquadEgress(squadId: string, token: string): Promise<SquadEgressView> {
  return parseSquadEgressView(await apiGet<unknown>(egressPath(squadId), token));
}

export async function writeSquadEgress(
  squadId: string,
  token: string,
  etag: string,
  hosts: readonly string[],
  allow: readonly EgressGrant[],
): Promise<SquadEgressView> {
  const raw = await apiPut<unknown>(
    egressPath(squadId),
    token,
    { hosts, allow },
    { headers: { "If-Match": `"${etag}"` } },
  );
  return parseSquadEgressView(raw);
}

// One host per line (commas and spaces also split). Lower-cased, a
// trailing dot dropped and duplicates removed, as the control plane does;
// everything else is left for it to check.
export function hostsFromText(text: string): string[] {
  const out: string[] = [];
  for (const part of text.split(/[\s,]+/)) {
    const host = part.trim().toLowerCase().replace(/\.$/, "");
    if (host !== "" && !out.includes(host)) out.push(host);
  }
  return out;
}

export function hostsToText(hosts: readonly string[]): string {
  return hosts.join("\n");
}

// A preset is on when every one of its hosts is in the list.
export function presetOn(preset: EgressPreset, hosts: readonly string[]): boolean {
  return preset.hosts.every((h) => hosts.includes(h));
}

// Turning a preset on appends its missing hosts; off removes all of them.
export function togglePreset(preset: EgressPreset, hosts: readonly string[], on: boolean): string[] {
  if (on) return [...hosts, ...preset.hosts.filter((h) => !hosts.includes(h))];
  return hosts.filter((h) => !preset.hosts.includes(h));
}

// The control plane's warnings, in the UI's words where it knows them.
export function egressWarningText(w: string): string {
  const content = /^host "(.*)" serves or accepts arbitrary content \((.*)\):/.exec(w);
  if (content) {
    return `${content[1]} can serve or receive anything (${content[2]}). A token the agent gets can reach it directly, outside the platform's git and API grants, so the agent could send data there or fetch code from it.`;
  }
  const pub = /^allow\[\d+\]: (\S+) is a public range;/.exec(w);
  if (pub) {
    return `The direct grant ${pub[1]} is a public range. It still works for now, but public ranges stop working in a later release: add host names here instead.`;
  }
  return w;
}

function statusOf(err: unknown): number {
  const status = err && typeof err === "object" ? (err as { status?: unknown }).status : undefined;
  return typeof status === "number" ? status : 0;
}

export { statusOf as squadEgressStatus };

export function squadEgressErrorText(err: unknown): string {
  const msg = err instanceof Error && err.message ? err.message : "request failed";
  switch (statusOf(err)) {
    case 400:
      return `Not saved: ${msg}.`;
    case 403:
      return "Only the squad owner can change this squad's internet access.";
    case 412:
      return "Someone changed these settings while you were editing. The latest version was loaded and your edits were kept: check them and save again.";
    default:
      return `Not saved: ${msg}.`;
  }
}

// The note after a save. Changing the list between empty and not empty
// restarts the squad's agents once (their network settings change); with
// internet access off, nothing reaches the agents yet.
export function savedNote(before: readonly string[], after: readonly string[], active: boolean): string {
  if (!active) return "Saved. The hosts take effect when internet access is turned on for the platform.";
  if ((before.length === 0) !== (after.length === 0)) {
    return "Saved. The squad's agents restart once to pick up the change.";
  }
  return "Saved. The squad's agents can reach the new list within a minute.";
}
