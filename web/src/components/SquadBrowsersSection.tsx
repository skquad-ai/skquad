"use client";

import { useCallback, useEffect, useId, useRef, useState } from "react";
import { ApiError } from "../lib/api";
import {
  browsersLimitText,
  browsersText,
  parseBrowsersText,
  readSquadBrowsers,
  writeSquadBrowsers,
  type SquadBrowsersView,
} from "../lib/squadBrowsers";
import { UnitInput } from "./SettingsLayout";

// S-507: how many of the squad's agents may have a browser running at the
// same time, on the squad's Settings. The squad owner or a platform admin
// sets a number, or leaves the field empty for the platform default.
// Hidden when the control plane has no /browsers (older image, 404).

type Props = Readonly<{ squadId: string; token: string }>;

export function SquadBrowsersSection({ squadId, token }: Props) {
  const [view, setView] = useState<SquadBrowsersView | null>(null);
  const [loadError, setLoadError] = useState("");
  const [hidden, setHidden] = useState(false);
  const [draft, setDraft] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [note, setNote] = useState("");
  const seq = useRef(0);
  const inputId = useId();
  const hintId = useId();

  const reload = useCallback(async () => {
    const mine = ++seq.current;
    try {
      const v = await readSquadBrowsers(squadId, token);
      if (mine !== seq.current) return;
      setView(v);
      setLoadError("");
    } catch (err) {
      if (mine !== seq.current) return;
      setView(null);
      if (err instanceof ApiError && err.status === 404) {
        setHidden(true);
        return;
      }
      setLoadError(err instanceof Error && err.message ? err.message : "request failed");
    }
  }, [squadId, token]);

  useEffect(() => {
    // reload() settles its own errors; setState lands async.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    reload().catch(() => undefined);
  }, [reload]);

  if (hidden) return null;
  if (loadError) {
    return (
      <section data-testid="squad-browsers-section">
        <div className="notice error" role="alert">
          Could not load this squad&apos;s browser setting: {loadError}{" "}
          <button type="button" className="btn btn-sm" onClick={() => reload().catch(() => undefined)}>
            Retry
          </button>
        </div>
      </section>
    );
  }
  if (!view) return null;

  const text = draft ?? browsersText(view);
  const parsed = parseBrowsersText(text, view);
  const invalid = parsed === undefined;
  const dirty = draft !== null && !invalid && parsed !== view.max_at_once;

  async function save() {
    if (!view || saving || !dirty || parsed === undefined) return;
    setSaving(true);
    setSaveError("");
    setNote("");
    try {
      const saved = await writeSquadBrowsers(squadId, token, parsed);
      seq.current++;
      setView(saved);
      setDraft(null);
      setNote(
        saved.max_at_once === null
          ? `Saved. The squad uses the platform default (${browsersLimitText(saved.default)}).`
          : `Saved. Up to ${saved.max_at_once} of the squad's agents can have a browser running at once.`,
      );
    } catch (err) {
      setSaveError(err instanceof Error && err.message ? err.message : "save failed");
    } finally {
      setSaving(false);
    }
  }

  return (
    <section data-testid="squad-browsers-section" aria-busy={saving}>
      <p className="field-hint">
        Each agent with browser access runs its own browser while it works. This sets how many of the squad&apos;s
        agents can have one running at the same time. When all are in use, the next agent that needs a browser waits
        until one is free.
      </p>
      {view.active ? null : (
        <div className="notice" data-testid="squad-browsers-inactive">
          This platform does not run a browser for each agent, so this setting is saved but has no effect.
        </div>
      )}
      <div className="field">
        <label className="field-label" htmlFor={inputId}>
          Browsers at once
        </label>
        <UnitInput
          id={inputId}
          unit={null}
          value={text}
          placeholder={`Default (${browsersLimitText(view.default)})`}
          disabled={saving}
          invalid={invalid}
          onChange={(v) => {
            setNote("");
            setSaveError("");
            setDraft(v.replace(/[^\d]/g, ""));
          }}
        />
        <span className="field-hint" id={hintId}>
          From {view.min} to {view.max}. Leave it empty to use the platform default ({browsersLimitText(view.default)}).
          In force now: {browsersLimitText(view.effective)}.
        </span>
      </div>
      {invalid ? (
        <div className="notice error" role="alert">
          Enter a number from {view.min} to {view.max}, or leave the field empty.
        </div>
      ) : null}
      {saveError ? (
        <div className="notice error" role="alert">
          {saveError}
        </div>
      ) : null}
      <output className={note ? "notice" : undefined} aria-live="polite" data-testid="squad-browsers-note">
        {note}
      </output>
      <div className="exec-settings-actions">
        <button
          type="button"
          className="btn btn-primary"
          aria-disabled={dirty && !saving ? undefined : true}
          onClick={() => void save()}
        >
          {saving ? "Saving…" : "Save"}
        </button>
        {draft === null ? null : (
          <button
            type="button"
            className="btn btn-ghost"
            disabled={saving}
            onClick={() => {
              setDraft(null);
              setSaveError("");
            }}
          >
            Discard changes
          </button>
        )}
      </div>
    </section>
  );
}
