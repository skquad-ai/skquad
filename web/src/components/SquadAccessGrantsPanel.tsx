"use client";

// S-350: direct squad access-grants panel. Third grant surface — direct
// grants of squad-level permissions (talk / add_task / ping) to a user or
// agent, as opposed to grant REQUESTS (two-step approval) and STANDING
// grants (tool-call pre-authorization). Backend: POST/GET
// /squads/{id}/access-grants and DELETE /access-grants/{id}
// (control-plane/internal/httpapi/server.go createGrant/listGrants/
// deleteGrant). All three are strictly squad-OWNER only — loadOwnedSquad
// and ensureSquadAccess(ownerOnly=true) reject even platform admins —
// so this panel is gated on ownership, not canManage.
//
// The backend grant carries no expiry and no tool scope (domain.
// AccessGrant: grantee_type/grantee_id/permissions/granted_by/created_at)
// — the UI renders exactly those fields; grants live until revoked.
// Laid out as a settings card (table + collapsed create form at the foot),
// like the other sections of squad Settings.

import { useCallback, useState } from "react";
import { ConfirmDialog } from "./ConfirmDialog";
import { useAuth } from "../lib/auth";
import { useApi } from "../lib/useApi";
import { createSquadAccessGrant, revokeAccessGrant } from "../lib/grantsApi";
import {
  ACCESS_GRANT_PERMISSIONS,
  parseAccessGrantPermissions,
  type AccessGrant,
  type AccessGrantPermission,
} from "../lib/grantsWorkflow";
import type { Agent } from "../lib/api";
import { Select } from "./Select";

// Plain words for the backend's permission tokens.
const PERMISSION_TEXT: Record<AccessGrantPermission, { label: string; hint: string }> = {
  talk: { label: "Talk", hint: "Send messages to the squad's agents." },
  add_task: { label: "Add tasks", hint: "Put new tasks on the squad's board." },
  ping: { label: "Ping", hint: "Ping the squad's agents." },
};

function permissionList(raw: string): string {
  const perms = parseAccessGrantPermissions(raw);
  return perms.length ? perms.map((p) => PERMISSION_TEXT[p].label).join(", ") : "none";
}

function errMessage(err: unknown, fallback: string): string {
  return err instanceof Error ? err.message : fallback;
}

export function SquadAccessGrantsPanel({
  squadId,
  agents,
}: {
  readonly squadId: string;
  readonly agents: readonly Agent[];
}) {
  const { token, mode } = useAuth();
  // Mirror useApi's auth posture: OIDC mode sends no bearer, token mode does.
  const apiToken = mode === "oidc" ? "" : token;
  const list = useApi<AccessGrant[]>(`/squads/${squadId}/access-grants`);
  const [pendingRevoke, setPendingRevoke] = useState<AccessGrant | null>(null);
  const [error, setError] = useState("");

  const doRevoke = useCallback(async () => {
    if (!pendingRevoke) return;
    try {
      await revokeAccessGrant(apiToken, pendingRevoke.id);
      setError("");
      list.refresh();
    } catch (err) {
      setError(errMessage(err, "revoke failed"));
    } finally {
      setPendingRevoke(null);
    }
  }, [pendingRevoke, apiToken, list]);

  const grants = Array.isArray(list.data) ? list.data : [];

  // Resolve an agent grantee id to its squad-visible name; unknown ids
  // (e.g. an agent from another squad, or a deleted agent) fall back to
  // the raw id — same posture as StandingGrantsPanel showing agent_id.
  const nameFor = (g: AccessGrant): string => {
    if (g.grantee_type === "agent") {
      const agent = agents.find((a) => a.id === g.grantee_id);
      if (agent) return agent.name;
    }
    return g.grantee_id;
  };

  return (
    <div className="settings-card access-grants-card">
      {list.error || error ? (
        <div className="settings-card-notices">
          {list.error ? <div className="notice error">{list.error}</div> : null}
          {error ? (
            <div className="notice error" role="alert">
              {error}
            </div>
          ) : null}
        </div>
      ) : null}
      {grants.length === 0 && !list.loading ? (
        <p className="settings-empty">No access grants yet. A grant stays in effect until you revoke it.</p>
      ) : (
        <table className="settings-table" aria-label="Access grants">
          <thead>
            <tr>
              <th scope="col">Grantee</th>
              <th scope="col">Type</th>
              <th scope="col">Permissions</th>
              <th scope="col">Granted</th>
              <th scope="col" aria-label="Actions" />
            </tr>
          </thead>
          <tbody>
            {grants.map((g) => (
              <tr key={g.id} className="access-grant-row">
                <td title={g.grantee_id}>
                  <span className="settings-table-name">{nameFor(g)}</span>
                </td>
                <td className="entity-meta">{g.grantee_type === "user" ? "User" : "Agent"}</td>
                <td>
                  <span className="access-grant-perms">
                    {parseAccessGrantPermissions(g.permissions).map((p) => (
                      <span key={p} className="chip chip-idle">
                        {PERMISSION_TEXT[p].label}
                      </span>
                    ))}
                  </span>
                </td>
                <td className="entity-meta">{g.created_at ? g.created_at.slice(0, 10) : "—"}</td>
                <td className="access-grant-actions">
                  <button type="button" className="btn btn-sm btn-ghost" onClick={() => setPendingRevoke(g)}>
                    Revoke
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <AccessGrantCreateForm squadId={squadId} agents={agents} onCreated={list.refresh} />
      {pendingRevoke ? (
        <ConfirmDialog
          title="Revoke access grant"
          body={`Stop ${pendingRevoke.grantee_type} “${nameFor(pendingRevoke)}” from using this squad? Its permissions (${permissionList(pendingRevoke.permissions)}) are removed immediately.`}
          confirmLabel="Revoke"
          onConfirm={doRevoke}
          onClose={() => setPendingRevoke(null)}
        />
      ) : null}
    </div>
  );
}

// AccessGrantCreateForm is the card's footer: a "New access grant" button
// that opens the form in place (fields, permission switches, Cancel /
// Create), styled like the other settings cards. Grantee type drives the picker: agents
// come from the squad list the settings page already fetches; users are
// typed by id (no owner-visible user-list endpoint exists).
function AccessGrantCreateForm({
  squadId,
  agents,
  onCreated,
}: {
  readonly squadId: string;
  readonly agents: readonly Agent[];
  readonly onCreated: () => void;
}) {
  const { token, mode } = useAuth();
  const apiToken = mode === "oidc" ? "" : token;
  const [open, setOpen] = useState(false);
  const [granteeType, setGranteeType] = useState<"agent" | "user">("agent");
  const [agentId, setAgentId] = useState("");
  const [userId, setUserId] = useState("");
  const [perms, setPerms] = useState<Record<string, boolean>>({ talk: true });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");

  const granteeId = granteeType === "agent" ? agentId : userId.trim();
  const selectedPerms = ACCESS_GRANT_PERMISSIONS.filter((p) => perms[p]);

  const togglePerm = (p: string, on: boolean) => {
    setPerms((prev) => ({ ...prev, [p]: on }));
    setDone("");
  };

  const submit = async () => {
    if (busy) return;
    if (!granteeId) {
      setError(granteeType === "agent" ? "Pick an agent." : "Enter the user id.");
      return;
    }
    if (selectedPerms.length === 0) {
      setError("Pick at least one permission.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const grant = await createSquadAccessGrant(apiToken, squadId, {
        grantee_type: granteeType,
        grantee_id: granteeId,
        permissions: selectedPerms.join(","),
      });
      setDone(`Access granted (${permissionList(grant.permissions)}).`);
      setAgentId("");
      setUserId("");
      setOpen(false);
      onCreated();
    } catch (err) {
      setError(errMessage(err, "grant creation failed"));
    } finally {
      setBusy(false);
    }
  };

  const close = () => {
    setOpen(false);
    setError("");
  };

  if (!open) {
    return (
      <div className="access-grant-footer">
        {done ? <output className="notice success">{done}</output> : null}
        <button
          type="button"
          className="btn btn-sm"
          aria-expanded={false}
          onClick={() => {
            setOpen(true);
            setDone("");
          }}
        >
          New access grant
        </button>
      </div>
    );
  }

  return (
    <div className="access-grant-form">
      <div className="settings-grid cols-2">
        <div className="field">
          <span>Grantee type</span>
          <Select
            value={granteeType}
            onChange={(v) => setGranteeType(v === "user" ? "user" : "agent")}
            aria-label="Grantee type"
            options={[
              { value: "agent", label: "Agent" },
              { value: "user", label: "User" },
            ]}
          />
        </div>
        {granteeType === "agent" ? (
          <div className="field">
            <span>Agent</span>
            <Select
              value={agentId}
              onChange={setAgentId}
              aria-label="Grantee agent"
              options={[{ value: "", label: "Choose an agent" }, ...agents.map((a) => ({ value: a.id, label: a.name }))]}
            />
            {agents.length === 0 ? <span className="field-hint">No agents in this squad yet.</span> : null}
          </div>
        ) : (
          <label className="field">
            <span>User id</span>
            <input
              value={userId}
              onChange={(e) => setUserId(e.target.value)}
              placeholder="The user's id"
              aria-label="Grantee user id"
            />
          </label>
        )}
      </div>
      <fieldset className="access-grant-perm-set">
        <legend className="sr-only">Permissions</legend>
        {ACCESS_GRANT_PERMISSIONS.map((p) => (
          <div key={p} className="settings-row">
            <div className="settings-row-text">
              <label htmlFor={`access-grant-perm-${p}`} className="settings-row-title">
                {PERMISSION_TEXT[p].label}
              </label>
              <span className="settings-row-hint">{PERMISSION_TEXT[p].hint}</span>
            </div>
            <input
              id={`access-grant-perm-${p}`}
              type="checkbox"
              role="switch"
              className="switch-input"
              checked={!!perms[p]}
              onChange={(e) => togglePerm(p, e.target.checked)}
            />
          </div>
        ))}
      </fieldset>
      <div className="access-grant-footer">
        {error ? (
          <div className="notice error" role="alert">
            {error}
          </div>
        ) : null}
        <button type="button" className="btn btn-sm btn-ghost" onClick={close}>
          Cancel
        </button>
        <button type="button" className="btn btn-sm btn-primary" disabled={busy} onClick={submit}>
          {busy ? "Granting…" : "Create access grant"}
        </button>
      </div>
    </div>
  );
}
