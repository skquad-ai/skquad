"use client";

import { useState } from "react";
import { AdminPage } from "../../components/AdminPage";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { EmptyState } from "../../components/EmptyState";
import { Modal } from "../../components/Modal";
import { useAuth } from "../../lib/auth";
import { useApi } from "../../lib/useApi";
import { apiPatch, apiPut, ApiError } from "../../lib/api";
import {
  formatInUseMessage,
  grantedModelIds,
  grantDiff,
  inUseConflict,
  PLATFORM_ADMIN_ROLE,
  withForce,
  type AdminUser,
  type AIModel,
  type ModelUsageEntry,
} from "../../lib/aimodels";

export default function UsersPage() {
  return (
    <AdminPage title="Users">
      <UserList />
    </AdminPage>
  );
}

// WP6 (S-111) — Platform role management + per-user AI model
// grants (ADR-0010 D3).
// Removals from the grant set are guarded server-side (409 in_use); the
// force retry is always an explicit second click so running agents are
// never silently orphaned (D9).
// Role changes are app-managed (PATCH /users/{id}/role): the last
// platform admin cannot be demoted (409 last_admin) and every change is
// audited server-side.
function UserList() {
  const { user: me } = useAuth();
  const users = useApi<AdminUser[]>("/users", 60000);
  const [selected, setSelected] = useState<AdminUser | null>(null);
  const [savedNote, setSavedNote] = useState("");
  const items = users.data || [];

  return (
    <section>
      {users.error ? <div className="notice error">Could not load users: {users.error}</div> : null}
      {savedNote ? (
        <output className="notice" aria-live="polite">
          {savedNote}
        </output>
      ) : null}
      {items.length === 0 && !users.loading ? (
        <EmptyState title="No users found" hint="People appear here after they first sign in." />
      ) : (
        <div className="entity-list">
          {items.map((u) => (
            <div key={u.id} className="entity-row user-row">
              <div className="entity-main">
                <span className="entity-title">
                  {u.name || u.email}
                  {me?.id === u.id ? <span className="entity-meta"> (you)</span> : null}
                  <span className={`tag${u.role === PLATFORM_ADMIN_ROLE ? " tag-accent" : ""}`}>{roleLabel(u.role)}</span>
                </span>
                <span className="entity-meta">{u.email}</span>
              </div>
              <div className="entity-side user-row-actions">
                <RoleControl
                  user={u}
                  isSelf={me?.id === u.id}
                  onChanged={() => {
                    users.refresh();
                  }}
                />
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => {
                    setSavedNote("");
                    setSelected(u);
                  }}
                >
                  Manage models
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
      {selected ? (
        <GrantDialog
          key={selected.id}
          user={selected}
          onClose={() => setSelected(null)}
          onSaved={() => {
            setSavedNote(`Model access saved for ${selected.name || selected.email}.`);
            setSelected(null);
          }}
        />
      ) : null}
    </section>
  );
}

// S-475: the platform role in words, not its code.
function roleLabel(role: string | undefined): string {
  if (role === PLATFORM_ADMIN_ROLE) return "Platform admin";
  if (role === "user" || !role) return "Member";
  return role;
}

// RoleControl promotes/demotes a user's Layer-1 platform role.
// Every change goes through an explicit confirm dialog; the server's
// 409 last_admin guard is surfaced as a plain-language message.
function RoleControl({
  user,
  isSelf,
  onChanged,
}: {
  readonly user: AdminUser;
  readonly isSelf: boolean;
  readonly onChanged: () => void;
}) {
  const { token } = useAuth();
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const isAdminUser = user.role === PLATFORM_ADMIN_ROLE;
  const targetRole = isAdminUser ? "user" : PLATFORM_ADMIN_ROLE;

  async function apply() {
    setBusy(true);
    setError("");
    try {
      await apiPatch(`/users/${user.id}/role`, token, { role: targetRole });
      setConfirming(false);
      onChanged();
    } catch (err) {
      setConfirming(false);
      if (err instanceof ApiError && err.status === 409) {
        setError("Last platform admin — demoting this account would lock everyone out.");
      } else {
        setError(err instanceof Error ? err.message : "role change failed");
      }
    } finally {
      setBusy(false);
    }
  }

  const label = isAdminUser ? "Demote" : "Make admin";
  let confirmBody: string;
  if (isSelf) {
    confirmBody = "You are changing your OWN role. You will lose access to this admin surface immediately.";
  } else if (isAdminUser) {
    confirmBody = `Remove platform admin from ${user.name || user.email}? They keep their squads, agents and model grants.`;
  } else {
    confirmBody = `Give ${user.name || user.email} full platform admin (user management, model grants, registry writes)?`;
  }

  return (
    <>
      <button
        type="button"
        className={`btn btn-sm${isAdminUser ? " btn-danger" : ""}`}
        disabled={busy}
        onClick={() => setConfirming(true)}
      >
        {label}
      </button>
      {error ? (
        <span className="notice error" role="alert">
          {error}
        </span>
      ) : null}
      {confirming ? (
        <ConfirmDialog
          title={`${label} ${user.name || user.email}?`}
          body={confirmBody}
          confirmLabel={label}
          onConfirm={async () => {
            await apply();
          }}
          onClose={() => setConfirming(false)}
        />
      ) : null}
    </>
  );
}

// S-475: model access is a dialog with a compact checklist; the footer
// counts what will change, and Save closes it.
function GrantDialog({
  user,
  onClose,
  onSaved,
}: {
  readonly user: AdminUser;
  readonly onClose: () => void;
  readonly onSaved: () => void;
}) {
  const { token } = useAuth();
  const allModels = useApi<AIModel[]>("/ai-models?status=active", 60000);
  // PUT replaces every grant. A cached answer from a previous dialog could silently revoke newer grants.
  const granted = useApi<AIModel[]>(`/users/${user.id}/models`, 0, { requireFresh: true });
  const [desired, setDesired] = useState<string[] | null>(null);
  const [usage, setUsage] = useState<ModelUsageEntry[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const who = user.name || user.email;

  const ready = !granted.loading && !granted.error && Array.isArray(granted.data);
  const currentIds = Array.isArray(granted.data) ? grantedModelIds(granted.data) : [];
  const effective = desired ?? currentIds;
  const diff = desired === null ? { added: [], removed: [] } : grantDiff(currentIds, desired);
  const dirty = diff.added.length + diff.removed.length > 0;
  const canSave = ready && dirty && !busy;

  function toggle(modelId: string) {
    setDesired((d) => {
      const base = d ?? currentIds;
      return base.includes(modelId) ? base.filter((id) => id !== modelId) : [...base, modelId];
    });
  }

  async function save(force: boolean) {
    if (!canSave) return;
    setBusy(true);
    setError("");
    try {
      await apiPut(withForce(`/users/${user.id}/models`, force), token, { model_ids: effective });
      setUsage(null);
      onSaved();
    } catch (err) {
      const conflict = inUseConflict(err);
      if (conflict && !force) {
        setUsage(conflict);
      } else {
        setError(err instanceof Error ? err.message : "save failed");
      }
    } finally {
      setBusy(false);
    }
  }

  const models = allModels.data || [];
  const footer = (
    <>
      <span className="entity-meta grant-summary">
        {granted.loading && "Loading grants…"}
        {ready &&
          (dirty
            ? `${diff.added.length} adding · ${diff.removed.length} removing`
            : `${effective.length} of ${models.length} granted`)}
      </span>
      <button type="button" className="btn" onClick={onClose}>
        Cancel
      </button>
      <button
        type="button"
        className="btn btn-primary"
        disabled={!canSave}
        onClick={() => {
          save(false);
        }}
      >
        Save grants
      </button>
    </>
  );

  return (
    <Modal title={`Models for ${who}`} onClose={onClose} footer={footer}>
      <p className="modal-intro">{who} can choose these models for the agents in their squads.</p>
      {!ready && !granted.loading ? (
        <div className="notice error" role="alert">
          <span>{granted.error || "Could not load model grants."}</span>{" "}
          <button type="button" className="btn btn-sm" onClick={granted.refresh}>
            Retry
          </button>
        </div>
      ) : null}
      {allModels.error ? <div className="notice error">{allModels.error}</div> : null}
      {error ? (
        <div className="notice error" role="alert">
          {error}
        </div>
      ) : null}
      {models.length === 0 && !allModels.loading && !allModels.error ? (
        <EmptyState title="No active AI models" hint="Register models under AI Models first." />
      ) : (
        <ul className="grant-list">
          {models.map((m) => (
            <li key={m.id}>
              <label className="grant-row">
                <input
                  type="checkbox"
                  checked={effective.includes(m.id)}
                  onChange={() => toggle(m.id)}
                  disabled={!ready || busy}
                />
                <span className="grant-name">{m.display_name || m.model_name}</span>
                <span className="grant-id">{m.model_name}</span>
                <span className="grant-caps">
                  {m.supports_tools ? <span className="tag">tools</span> : null}
                  {m.supports_vision ? <span className="tag">vision</span> : null}
                </span>
              </label>
            </li>
          ))}
        </ul>
      )}
      {usage !== null ? (
        <ConfirmDialog
          title={`Remove grants for ${who}?`}
          body={formatInUseMessage(usage)}
          confirmLabel="Revoke and converge keys"
          onConfirm={async () => {
            await save(true);
          }}
          onClose={() => setUsage(null)}
        />
      ) : null}
    </Modal>
  );
}
