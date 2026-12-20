"use client";

import { useCallback, useEffect, useId, useRef, useState } from "react";
import {
  MAX_EGRESS_HOSTS,
  egressWarningText,
  hostsFromText,
  hostsToText,
  presetOn,
  readSquadEgress,
  savedNote,
  squadEgressErrorText,
  squadEgressStatus,
  togglePreset,
  writeSquadEgress,
  type EgressPreset,
  type SquadEgressView,
} from "../lib/squadEgress";

// ADR-0029: the public hosts a squad's agents may reach, on the squad's
// Settings. The owner edits a host list (with presets for package
// registries); a platform admin sees it read-only. The control plane
// validates and warns; warnings show under the list after it loads or
// saves.
//
// Edits are a draft over the last version read: Save sends the whole
// settings with that version (If-Match), direct network grants unchanged.
// If someone else saved first (412), the latest version is loaded and the
// draft kept. Hidden when the control plane has no /egress (older image,
// 404).

type Props = Readonly<{
  squadId: string;
  token: string;
  // A platform admin who does not own the squad: the list, no changes.
  readOnly?: boolean;
}>;

export function SquadHostsSection({ squadId, token, readOnly = false }: Props) {
  const [view, setView] = useState<SquadEgressView | null>(null);
  const [loadError, setLoadError] = useState("");
  const [loadStatus, setLoadStatus] = useState(0);
  const [draft, setDraft] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [note, setNote] = useState("");
  const seq = useRef(0);
  const listId = useId();
  const listHintId = useId();

  const reload = useCallback(async () => {
    const mine = ++seq.current;
    try {
      const v = await readSquadEgress(squadId, token);
      if (mine !== seq.current) return;
      setView(v);
      setLoadError("");
      setLoadStatus(0);
    } catch (err) {
      if (mine !== seq.current) return;
      setView(null);
      setLoadError(err instanceof Error && err.message ? err.message : "request failed");
      setLoadStatus(squadEgressStatus(err));
    }
  }, [squadId, token]);

  useEffect(() => {
    // reload() settles its own errors; setState lands async.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    reload().catch(() => undefined);
  }, [reload]);

  if (loadStatus === 404) return null;
  if (loadError) {
    return <HostsLoadError status={loadStatus} message={loadError} onRetry={() => reload().catch(() => undefined)} />;
  }
  if (!view) return null;

  const text = draft ?? hostsToText(view.hosts);
  const hosts = hostsFromText(text);
  const dirty = draft !== null && hostsToText(hosts) !== hostsToText(view.hosts);
  const tooMany = hosts.length > MAX_EGRESS_HOSTS;
  const locked = saving || readOnly;

  function edit(nextText: string) {
    setNote("");
    setSaveError("");
    setDraft(nextText);
  }

  async function save() {
    if (!view || saving || !dirty || tooMany) return;
    setSaving(true);
    setSaveError("");
    setNote("");
    try {
      const saved = await writeSquadEgress(squadId, token, view.etag, hosts, view.allow);
      seq.current++;
      setView(saved);
      setDraft(null);
      setNote(savedNote(view.hosts, saved.hosts, saved.active));
    } catch (err) {
      setSaveError(squadEgressErrorText(err));
      if (squadEgressStatus(err) === 412) await reload();
    } finally {
      setSaving(false);
    }
  }

  return (
    <section data-testid="squad-hosts-section" aria-busy={saving}>
      <p className="field-hint">
        Programs an agent runs in its workspace (package managers, git, curl) have no internet access of their own. They
        can reach the hosts listed here through the platform&apos;s proxy. Every agent in the squad gets the same list.
        The web fetch and browser tools are set up separately.
      </p>
      {view.active ? null : (
        <div className="notice" data-testid="squad-hosts-inactive">
          Internet access for agents is off on this platform, so this list is saved but not in force yet. It takes
          effect when internet access is turned on for the platform.
        </div>
      )}
      {view.presets.length > 0 ? (
        <PresetChecks presets={view.presets} hosts={hosts} disabled={locked} onChange={edit} />
      ) : null}
      <div className="field">
        <label className="field-label" htmlFor={listId}>
          Allowed hosts
        </label>
        <textarea
          id={listId}
          aria-describedby={listHintId}
          className="mono"
          value={text}
          readOnly={locked}
          spellCheck={false}
          placeholder={"registry.npmjs.org\n*.example.com"}
          onChange={(e) => edit(e.target.value)}
        />
        <span className="field-hint" id={listHintId}>
          One host name per line, without https://, a port or a path. <span className="mono">*.example.com</span>{" "}
          allows every subdomain of example.com, but not example.com itself. {hosts.length} of {MAX_EGRESS_HOSTS}.
        </span>
      </div>
      {tooMany ? (
        <div className="notice error" role="alert">
          At most {MAX_EGRESS_HOSTS} hosts.
        </div>
      ) : null}
      {view.warnings.length > 0 && !dirty ? (
        <div className="notice warn exec-settings-warnings" data-testid="squad-hosts-warnings">
          <ul>
            {view.warnings.map((w) => (
              <li key={w}>{egressWarningText(w)}</li>
            ))}
          </ul>
        </div>
      ) : null}
      {view.allow.length > 0 ? <DirectGrants view={view} /> : null}
      {saveError ? (
        <div className="notice error" role="alert">
          {saveError}
        </div>
      ) : null}
      <output className={note ? "notice" : undefined} aria-live="polite" data-testid="squad-hosts-note">
        {note}
      </output>
      {readOnly ? <p className="field-hint">Only the squad owner can change this list.</p> : null}
      <HostsActions
        hidden={readOnly}
        canSave={dirty && !saving && !tooMany}
        saving={saving}
        hasDraft={draft !== null}
        onSave={() => void save()}
        onDiscard={() => {
          setDraft(null);
          setSaveError("");
        }}
      />
    </section>
  );
}

// The load failure: a 403 says only the owner can see the list; anything
// else shows the error with a Retry.
function HostsLoadError({ status, message, onRetry }: Readonly<{ status: number; message: string; onRetry: () => void }>) {
  const forbidden = status === 403;
  return (
    <section data-testid="squad-hosts-section">
      <div className="notice error" role="alert">
        {forbidden
          ? "Only the squad owner can see this squad's internet access."
          : `Could not load this squad's internet access: ${message}`}{" "}
        {forbidden ? null : (
          <button type="button" className="btn btn-sm" onClick={onRetry}>
            Retry
          </button>
        )}
      </div>
    </section>
  );
}

// One checkbox per package-registry preset; toggling one adds or removes
// its hosts and hands the new list text to onChange.
function PresetChecks({
  presets,
  hosts,
  disabled,
  onChange,
}: Readonly<{ presets: readonly EgressPreset[]; hosts: string[]; disabled: boolean; onChange: (text: string) => void }>) {
  return (
    <fieldset className="field">
      <legend>Package registries</legend>
      <div className="field-checks">
        {presets.map((p) => (
          <label key={p.id} className="field-checkbox" title={p.hosts.join(", ")}>
            <input
              type="checkbox"
              checked={presetOn(p, hosts)}
              disabled={disabled}
              onChange={(e) => onChange(hostsToText(togglePreset(p, hosts, e.target.checked)))}
            />
            {p.label}
          </label>
        ))}
      </div>
      <span className="field-hint">Each adds the registry&apos;s hosts to the list below.</span>
    </fieldset>
  );
}

// Save, and Discard while there is a draft. Save stays focusable when it
// cannot save (aria-disabled); save() ignores the click then.
function HostsActions({
  hidden,
  canSave,
  saving,
  hasDraft,
  onSave,
  onDiscard,
}: Readonly<{
  hidden: boolean;
  canSave: boolean;
  saving: boolean;
  hasDraft: boolean;
  onSave: () => void;
  onDiscard: () => void;
}>) {
  return (
    <div className="exec-settings-actions" hidden={hidden}>
      <button type="button" className="btn btn-primary" aria-disabled={canSave ? undefined : true} onClick={onSave}>
        {saving ? "Saving…" : "Save"}
      </button>
      {hasDraft ? (
        <button type="button" className="btn btn-ghost" disabled={saving} onClick={onDiscard}>
          Discard changes
        </button>
      ) : null}
    </div>
  );
}

// The squad's direct network grants (address ranges its agents reach
// without the proxy). Shown for reference; saving the host list keeps them.
function DirectGrants({ view }: Readonly<{ view: SquadEgressView }>) {
  return (
    <div className="field" data-testid="squad-direct-grants">
      <span className="field-label">Direct network grants</span>
      <table className="settings-table" aria-label="Direct network grants">
        <thead>
          <tr>
            <th scope="col">Range</th>
            <th scope="col">Ports</th>
            <th scope="col">Description</th>
          </tr>
        </thead>
        <tbody>
          {view.allow.map((g, i) => (
            <tr key={`${g.cidr}-${i}`}>
              <td className="mono">{g.cidr}</td>
              <td className="mono">{g.ports && g.ports.length > 0 ? g.ports.join(", ") : "all"}</td>
              <td>{g.description ?? "—"}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <span className="field-hint">Private address ranges the squad&apos;s agents reach directly. Saving the host list keeps them.</span>
    </div>
  );
}
