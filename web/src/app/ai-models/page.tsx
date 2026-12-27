"use client";

import { useEffect, useMemo, useState, type ReactNode } from "react";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { EmptyState } from "../../components/EmptyState";
import { Modal, ModalForm } from "../../components/Modal";
import { useAuth } from "../../lib/auth";
import { useApi } from "../../lib/useApi";
import {
  apiDelete,
  apiGet,
  apiPatch,
  apiPost,
  type AIProvider,
} from "../../lib/api";
import {
  buildAIModelPayload,
  emptyAIModelForm,
  formFromAIModel,
  formatCascadeReport,
  formatProviderGatewaySync,
  formatInUseMessage,
  formatMetadataResult,
  applyProviderMetadata,
  groupModelsByProvider,
  inUseConflict,
  isDuplicateModel,
  isPlatformAdmin,
  modelFieldMode,
  parseProviderModels,
  parseProviderModelMetadata,
  PRICING_RATE_KEYS,
  PRICING_RATE_LABELS,
  withForce,
  MAX_CONTEXT_WINDOW,
  type AIModel,
  type AIModelFormValues,
  type CascadeReport,
  type ModelUsageEntry,
  type ProviderModelGroup,
} from "../../lib/aimodels";
import { kindOptionsFor } from "../../lib/providerKinds";
import { formatMaskedApiKey } from "../../lib/providerKey";
import {
  buildModelTestPayload,
  buildProviderTestPayload,
  failureResult,
  formatTestResult,
  parseTestResult,
  testResultClass,
  TEST_TIMEOUT_MS,
  type TestResult,
} from "../../lib/providerTest";
import { DeleteResourceButton } from "../../components/DeleteResourceButton";
import { ModelLandscape } from "../../components/ModelLandscape";
import { ModelsCard, ProviderCard } from "../../components/AIModelTables";
import {
  AI_MODELS_USAGE_PATH,
  buildLandscape,
  buildModelGroups,
  modelsPageEmpty,
  providerColors,
  type AIModelWithUsage,
  type Landscape,
  type ModelGroup,
  type ProviderHealth,
} from "../../lib/modelLandscape";
import { asThinkingLevel, thinkingLevelLabel } from "../../lib/thinking";
import { useProviderHealth } from "../../lib/useProviderHealth";
import { Select } from "../../components/Select";

// S-180: shared one-line status shown next to the pre-save Test buttons.
type TestState = "idle" | "testing" | "done";

function TestStatus({ state, result }: { readonly state: TestState; readonly result: TestResult | null }) {
  if (state === "testing") {
    return <output className="test-result pending">Testing…</output>;
  }
  if (state === "done" && result) {
    return (
      <output className={testResultClass(result)}>
        {result.ok ? "✓ " : "✗ "}
        {formatTestResult(result)}
      </output>
    );
  }
  return null;
}

function errorMessage(err: unknown, fallback: string): string {
  return err instanceof Error ? err.message : fallback;
}

function duplicateModelMessage(err: unknown): string {
  const detail = err instanceof Error ? err.message : "";
  return `Duplicate model: ${detail}`;
}

export default function AIModelsPage() {
  const { user } = useAuth();
  const isAdmin = isPlatformAdmin(user?.role);
  return (
    <>
      <h1 className="page-title">AI models</h1>
      {!isAdmin ? (
        <p className="notice">You can view the models granted to you. Ask a platform admin to change your access.</p>
      ) : null}
      <ModelHierarchy key={isAdmin ? "admin" : "member"} isAdmin={isAdmin} />
    </>
  );
}

// S-401 — AI models (design canvas "Settings, AI providers
// and models"): the model landscape beside the provider cards (health
// and probe latency), then one Models card with a table per provider.
// Pricing stays on the models (ADR-0010 D8); providers hold credentials.
function ModelHierarchy({ isAdmin }: { readonly isAdmin: boolean }) {
  const { token } = useAuth();
  const providers = useApi<AIProvider[]>("/registry/ai-providers", 60000);
  const models = useApi<AIModelWithUsage[]>(isAdmin ? AI_MODELS_USAGE_PATH : "/models/me", 60000);
  const [editingProvider, setEditingProvider] = useState<AIProvider | null>(null);
  const [creatingProvider, setCreatingProvider] = useState(false);
  const [editingModel, setEditingModel] = useState<AIModel | null>(null);
  const [creatingModel, setCreatingModel] = useState(false);
  const [report, setReport] = useState("");
  const { health, recheck } = useProviderHealth(providers.data ?? undefined, isAdmin);

  const providerList = useMemo(() => providers.data ?? [], [providers.data]);
  const modelList = useMemo(() => models.data ?? [], [models.data]);
  const { groups, orphans } = groupModelsByProvider(providerList, modelList);
  const loading = providers.loading || models.loading;
  const landscape = useMemo(() => buildLandscape(providerList, modelList), [providerList, modelList]);
  const colors = useMemo(() => providerColors(providerList, modelList), [providerList, modelList]);
  const maxContext = Math.max(0, ...modelList.map((m) => m.context_window || 0));
  const modelGroups = buildModelGroups(groups, orphans, colors, isAdmin);

  async function deprecate(model: AIModel) {
    try {
      const rep = await apiPost<CascadeReport>(`/ai-models/${model.id}/deprecate`, token, {});
      setReport(formatCascadeReport(rep));
      models.refresh();
    } catch (err) {
      setReport(`Deprecate failed: ${errorMessage(err, "unknown error")}`);
    }
  }

  async function deprecateProvider(p: AIProvider) {
    await apiPost(`/registry/ai-providers/${p.id}/deprecate`, token, {});
    providers.refresh();
  }

  function modelActions(m: AIModel) {
    return (
      <ModelRowActions
        model={m}
        onEdit={() => setEditingModel(m)}
        onDeprecate={() => {
          deprecate(m);
        }}
        onDeleted={() => {
          models.refresh();
        }}
      />
    );
  }

  function providerActions(p: AIProvider) {
    return (
      <ProviderRowActions
        provider={p}
        checking={health[p.id]?.state === "checking"}
        onRecheck={() => recheck(p.id)}
        onEdit={() => setEditingProvider(p)}
        onDeprecate={() => {
          deprecateProvider(p);
        }}
        onDeleted={() => {
          providers.refresh();
        }}
      />
    );
  }

  const empty = modelsPageEmpty({
    models: modelList.length,
    providers: providerList.length,
    loading,
    errors: [providers.error, models.error],
    isAdmin,
  });
  // Admin-only controls: a member's page has no register buttons or row actions.
  const admin = isAdmin
    ? {
        providerActions,
        modelActions,
        registerProvider: () => setCreatingProvider(true),
        registerModel: () => setCreatingModel(true),
      }
    : undefined;

  return (
    <section className="ai-models">
      <ReportNotice report={report} onDismiss={() => setReport("")} />
      {providers.error ? <div className="notice error">{providers.error}</div> : null}
      {models.error ? <div className="notice error">{models.error}</div> : null}
      {empty ? (
        <ModelsEmpty onRegisterProvider={admin?.registerProvider} />
      ) : (
        <ModelsOverview
          landscape={landscape}
          providers={providerList}
          groups={groups}
          health={health}
          colors={colors}
          actions={admin?.providerActions}
          onRegister={admin?.registerProvider}
        />
      )}
      <ModelsSection
        count={modelList.length}
        groups={modelGroups}
        maxContext={maxContext}
        actions={admin?.modelActions}
        onRegister={admin?.registerModel}
      />
      {isAdmin && (creatingModel || editingModel) && (
        <AIModelModal
          model={editingModel}
          providers={providerList}
          onClose={() => {
            setCreatingModel(false);
            setEditingModel(null);
          }}
          onSaved={() => {
            setCreatingModel(false);
            setEditingModel(null);
            models.refresh();
          }}
        />
      )}
      {isAdmin && (creatingProvider || editingProvider) && (
        <ProviderModal
          provider={editingProvider}
          onClose={() => {
            setCreatingProvider(false);
            setEditingProvider(null);
          }}
          onSaved={(note) => {
            setCreatingProvider(false);
            setEditingProvider(null);
            providers.refresh();
            if (note) setReport(note);
          }}
        />
      )}
    </section>
  );
}

// ModelRowActions are an admin's buttons on a model row. Only an active
// model can be deprecated.
function ModelRowActions({ model, onEdit, onDeprecate, onDeleted }: {
  readonly model: AIModel;
  readonly onEdit: () => void;
  readonly onDeprecate: () => void;
  readonly onDeleted: () => void;
}) {
  return (
    <>
      <button type="button" className="btn btn-sm" onClick={onEdit}>
        Edit
      </button>
      {model.status === "active" ? (
        <button type="button" className="btn btn-sm btn-danger" onClick={onDeprecate}>
          Deprecate
        </button>
      ) : null}
      <DeleteAIModelButton model={model} onDeleted={onDeleted} />
    </>
  );
}

// ProviderRowActions are an admin's buttons on a provider card. Only an
// active provider can be rechecked or deprecated.
function ProviderRowActions({ provider, checking, onRecheck, onEdit, onDeprecate, onDeleted }: {
  readonly provider: AIProvider;
  readonly checking: boolean;
  readonly onRecheck: () => void;
  readonly onEdit: () => void;
  readonly onDeprecate: () => void;
  readonly onDeleted: () => void;
}) {
  const active = provider.status === "active";
  return (
    <>
      {active ? (
        <button type="button" className="btn btn-sm" onClick={onRecheck} disabled={checking}>
          Recheck
        </button>
      ) : null}
      <button type="button" className="btn btn-sm" onClick={onEdit}>
        Edit
      </button>
      {active ? (
        <button type="button" className="btn btn-sm btn-danger" onClick={onDeprecate}>
          Deprecate
        </button>
      ) : null}
      <DeleteResourceButton path={`/registry/ai-providers/${provider.id}`} name={provider.name} onDeleted={onDeleted} />
    </>
  );
}

// ReportNotice is the dismissable result of the last deprecate or save.
function ReportNotice({ report, onDismiss }: { readonly report: string; readonly onDismiss: () => void }) {
  if (!report) return null;
  return (
    <output className="notice page-notice" aria-live="polite">
      {report}
      <button type="button" className="btn btn-sm" onClick={onDismiss}>
        Dismiss
      </button>
    </output>
  );
}

// ModelsEmpty is the empty state: an admin is offered to register a
// provider (onRegisterProvider is set only for admins); a member is told
// to ask for access.
function ModelsEmpty({ onRegisterProvider }: { readonly onRegisterProvider?: () => void }) {
  if (!onRegisterProvider) {
    return <EmptyState title="No models granted" hint="Ask a platform admin for access to a model." />;
  }
  return (
    <EmptyState
      title="No AI models registered"
      hint="Register a provider, then add its models. Grant model access on the Users page."
      action={
        <button type="button" className="btn" onClick={onRegisterProvider}>
          + Register provider
        </button>
      }
    />
  );
}

// ModelsOverview is the top row: the model landscape beside the provider
// cards. actions and onRegister are set only for admins.
function ModelsOverview({
  landscape,
  providers,
  groups,
  health,
  colors,
  actions,
  onRegister,
}: {
  readonly landscape: Landscape;
  readonly providers: AIProvider[];
  readonly groups: ProviderModelGroup[];
  readonly health: Record<string, ProviderHealth>;
  readonly colors: Map<string, string>;
  readonly actions?: (p: AIProvider) => ReactNode;
  readonly onRegister?: () => void;
}) {
  return (
    <div className="ai-models-top">
      <section className="panel-card landscape-card" aria-labelledby="landscape-title">
        <div className="panel-card-head">
          <h2 id="landscape-title">Model landscape</h2>
          <span className="panel-card-sub">Hover or focus a dot for details.</span>
        </div>
        <div className="panel-card-body">
          <ModelLandscape landscape={landscape} />
        </div>
      </section>
      <section className="provider-cards" aria-labelledby="providers-title">
        <div className="provider-cards-head">
          <h2 id="providers-title">Providers</h2>
          {onRegister ? (
            <button type="button" className="btn btn-sm" onClick={onRegister}>
              + Register provider
            </button>
          ) : null}
        </div>
        {providers.map((p) => (
          <ProviderCard
            key={p.id}
            provider={p}
            models={(groups.find((g) => g.provider.id === p.id)?.models ?? []) as AIModelWithUsage[]}
            health={health[p.id]}
            color={colors.get(p.id)}
            actions={actions?.(p)}
          />
        ))}
      </section>
    </div>
  );
}

// ModelsSection is the Models card, one table per provider. actions and
// onRegister are set only for admins.
function ModelsSection({
  count,
  groups,
  maxContext,
  actions,
  onRegister,
}: {
  readonly count: number;
  readonly groups: ModelGroup[];
  readonly maxContext: number;
  readonly actions?: (m: AIModelWithUsage) => ReactNode;
  readonly onRegister?: () => void;
}) {
  return (
    <section className="models-section" aria-labelledby="models-title">
      <div className="section-head">
        <h2 id="models-title">
          Models <span className="section-count">{count}</span>
        </h2>
        {onRegister ? (
          <button type="button" className="btn btn-primary" onClick={onRegister}>
            + Register model
          </button>
        ) : null}
      </div>
      {groups.length > 0 ? <ModelsCard groups={groups} maxContext={maxContext} actions={actions} /> : null}
    </section>
  );
}

// DeleteAIModelButton mirrors DeleteResourceButton (S-103): plain delete
// first; on 409 in_use the shared ConfirmDialog lists affected users and
// agents (with slot) and the explicit second click retries with force.
function DeleteAIModelButton({ model, onDeleted }: { readonly model: AIModel; readonly onDeleted: () => void }) {
  const { token } = useAuth();
  const [usage, setUsage] = useState<ModelUsageEntry[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function attempt(force: boolean) {
    setBusy(true);
    setError("");
    try {
      await apiDelete(withForce(`/ai-models/${model.id}`, force), token);
      setUsage(null);
      onDeleted();
    } catch (err) {
      const conflict = inUseConflict(err);
      if (conflict) {
        setUsage(conflict);
      } else {
        setError(err instanceof Error ? err.message : "delete failed");
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <button type="button" className="btn btn-sm btn-danger" disabled={busy} onClick={() => {
        attempt(false);
      }}>
        Delete
      </button>
      {error ? (
        <span className="notice error" role="alert">
          {error}
        </span>
      ) : null}
      {usage !== null ? (
        <ConfirmDialog
          title={`Delete “${model.display_name || model.model_name}”?`}
          body={formatInUseMessage(usage)}
          confirmLabel="Delete and revoke"
          onConfirm={async () => {
            await attempt(true);
          }}
          onClose={() => setUsage(null)}
        />
      ) : null}
    </>
  );
}

function AIModelModal({
  model,
  providers,
  onClose,
  onSaved,
}: {
  readonly model: AIModel | null;
  readonly providers: AIProvider[];
  readonly onClose: () => void;
  readonly onSaved: () => void;
}) {
  const { token } = useAuth();
  const [values, setValues] = useState<AIModelFormValues>(() => (model ? formFromAIModel(model) : emptyAIModelForm()));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // S-125: live model list from the selected provider's model endpoint.
  const [providerModels, setProviderModels] = useState<string[]>([]);
  const [modelsLoading, setModelsLoading] = useState(false);
  const [modelsError, setModelsError] = useState("");
  // S-180: pre-save model round-trip test — "Reply exactly with PONG"
  // against the provider's stored credential. Works before the model is
  // registered; nothing is persisted by the test.
  const [testState, setTestState] = useState<TestState>("idle");
  const [testResult, setTestResult] = useState<TestResult | null>(null);
  // S-208: "Fetch from provider" metadata prefill (context window +
  // pricing). Empty fields only — never overwrites admin edits; missing
  // values surface as a "not available from provider" hint.
  const [metaState, setMetaState] = useState<"idle" | "loading" | "done">("idle");
  const [metaMessage, setMetaMessage] = useState("");

  function resetTest() {
    setTestState("idle");
    setTestResult(null);
    setMetaState("idle");
    setMetaMessage("");
  }

  async function fetchProviderMetadata() {
    const providerId = values.provider_id;
    const modelName = values.model_name.trim();
    if (providerId === "" || modelName === "") return;
    setMetaState("loading");
    setMetaMessage("");
    try {
      const body = await apiGet<unknown>(
        `/registry/ai-providers/${providerId}/model-metadata?model=${encodeURIComponent(modelName)}`,
        token,
      );
      const meta = parseProviderModelMetadata(body);
      let message = "";
      setValues((v) => {
        const result = applyProviderMetadata(v, meta);
        message = formatMetadataResult(result);
        return result.values;
      });
      setMetaMessage(message);
    } catch (err) {
      setMetaMessage(`Fetch failed: ${errorMessage(err, "provider metadata fetch failed")}`);
    } finally {
      setMetaState("done");
    }
  }

  async function runModelTest() {
    setTestState("testing");
    setTestResult(null);
    try {
      const payload = buildModelTestPayload(values.provider_id, values.model_name);
      const raw = await apiPost<unknown>("/ai-models/test", token, payload, { timeoutMs: TEST_TIMEOUT_MS });
      setTestResult(parseTestResult(raw));
    } catch (err) {
      setTestResult(failureResult(err, "model test request failed"));
    } finally {
      setTestState("done");
    }
  }

  // Re-query whenever the provider changes. The providerId guard drops
  // stale responses (fast provider switches must not clobber the new
  // provider's list). Clearing the provider resets the model name so a
  // name from another provider can't be submitted by accident.
  useEffect(() => {
    const providerId = values.provider_id;
    if (providerId === "") {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- reset-on-clear for the provider model list
      setProviderModels([]);
      setModelsError("");
      setModelsLoading(false);
      return;
    }
    let active = true;
    setModelsLoading(true);
    setModelsError("");
    setProviderModels([]);
    const loadProviderModels = async () => {
      try {
        const body = await apiGet<unknown>(`/registry/ai-providers/${providerId}/models`, token);
        if (!active) return;
        setProviderModels(parseProviderModels(body));
      } catch (err) {
        if (!active) return;
        setModelsError(err instanceof Error ? err.message : "model list fetch failed");
      } finally {
        if (active) setModelsLoading(false);
      }
    };
    // Fire-and-forget: the effect cannot await; staleness is guarded by `active`.
    loadProviderModels();
    return () => {
      active = false;
    };
  }, [values.provider_id, token]);

  // (Model name is cleared explicitly in the provider select's onChange —
  // never implicitly on list load, so an existing edit's value survives.)

  function setField<K extends keyof AIModelFormValues>(key: K, value: AIModelFormValues[K]) {
    setValues((v) => ({ ...v, [key]: value }));
  }

  // 0082: draft text for the thinking-levels list editor ("add" input).
  const [newThinkingLevel, setNewThinkingLevel] = useState("");

  function addThinkingLevel() {
    const level = asThinkingLevel(newThinkingLevel);
    if (!level) return;
    setValues((v) =>
      v.thinking_levels.includes(level)
        ? v
        : {
            ...v,
            thinking_levels: [...v.thinking_levels, level].slice(0, 8),
            // First entry added becomes the default unless one is set.
            default_thinking_level: v.default_thinking_level || level,
          },
    );
    setNewThinkingLevel("");
  }

  function removeThinkingLevel(level: string) {
    setValues((v) => {
      const next = v.thinking_levels.filter((l) => l !== level);
      return {
        ...v,
        thinking_levels: next,
        default_thinking_level:
          v.default_thinking_level === level ? (next[0] ?? "") : v.default_thinking_level,
      };
    });
  }

  function setRate(key: (typeof PRICING_RATE_KEYS)[number], raw: string) {
    setValues((v) => ({ ...v, pricing: { ...v.pricing, [key]: raw } }));
  }

  const mode = modelFieldMode(values.provider_id !== "", modelsLoading, modelsError);
  const modelListId = `provider-models-${values.provider_id || "none"}`;

  function modelNameControl() {
    if (mode === "none") {
      return <input value="" disabled placeholder="Select a provider first…" />;
    }
    if (mode === "loading") {
      return <input value="" disabled placeholder="Loading models from provider…" />;
    }
    if (mode === "fallback") {
      return (
        <>
          <input
            value={values.model_name}
            onChange={(e) => {
              setField("model_name", e.target.value);
              resetTest();
            }}
            placeholder="gpt-6-sol"
            autoFocus
          />
          <span className="field-hint">
            Couldn&rsquo;t load the provider&rsquo;s model list ({modelsError}) — type the model name manually.
          </span>
        </>
      );
    }
    return (
      <>
        <input
          value={values.model_name}
          onChange={(e) => {
            setField("model_name", e.target.value);
            resetTest();
          }}
          placeholder="Select a model, or type to filter…"
          autoFocus
          list={modelListId}
        />
        <datalist id={modelListId}>
          {providerModels.map((m) => (
            <option key={m} value={m} />
          ))}
        </datalist>
      </>
    );
  }

  return (
    <Modal title={model ? `Edit “${model.display_name || model.model_name}”` : "Register AI model"} onClose={onClose}>
      <ModalForm
        busy={busy}
        error={error}
        submitLabel={model ? "Save changes" : "Register"}
        submitDisabled={values.provider_id === "" || values.model_name.trim() === ""}
        onCancel={onClose}
        testArea={
          <>
            {/* S-180 follow-up: Test moved into the footer button row so
                it matches Cancel/Save instead of floating mid-form. */}
            <button
              type="button"
              className="btn"
              disabled={
                testState === "testing" || values.provider_id === "" || values.model_name.trim() === ""
              }
              onClick={() => {
                runModelTest();
              }}
            >
              {testState === "testing" ? "Testing…" : "Test model"}
            </button>
            <TestStatus state={testState} result={testResult} />
          </>
        }
        onSubmit={async () => {
          setBusy(true);
          setError("");
          try {
            const body = buildAIModelPayload(values, model ? "edit" : "create");
            if (model) {
              await apiPatch(`/ai-models/${model.id}`, token, body);
            } else {
              await apiPost("/ai-models", token, body);
            }
            onSaved();
          } catch (err) {
            // Field-named validation errors from the API (and the local
            // payload builder) surface verbatim — e.g.
            // "cached_input_per_1m in pricing must be numeric".
            const dup = isDuplicateModel(err);
            setError(dup ? duplicateModelMessage(err) : errorMessage(err, "save failed"));
            setBusy(false);
          }
        }}
      >
        <div className="field-row">
          <label className="field">
            <span>Provider (credential holder)</span>
            <Select
              value={values.provider_id}
              placeholder="Select provider…"
              onChange={(v) => {
                setField("provider_id", v);
                setField("model_name", "");
                resetTest();
              }}
              options={providers.map((p) => ({ value: p.id, label: p.name }))}
            />
          </label>
          <div className="field">
            <span>Model name</span>
            {modelNameControl()}
          </div>
        </div>
        <div className="field-row">
          <label className="field">
            <span>Display name (optional — defaults to model name)</span>
            <input
              value={values.display_name}
              onChange={(e) => setField("display_name", e.target.value)}
              placeholder="GPT-6 Sol"
            />
          </label>
          <div className="field">
            <span>Context window (tokens)</span>
            <input
              type="number"
              min={0}
              max={MAX_CONTEXT_WINDOW}
              value={values.context_window}
              onChange={(e) => setField("context_window", e.target.value)}
              placeholder="200000"
            />
            {/* S-208: prefill context window + pricing from the provider's
                model metadata. Empty fields only; never fabricated. */}
            <span className="field-actions">
              <button
                type="button"
                className="btn btn-sm"
                disabled={
                  metaState === "loading" || values.provider_id === "" || values.model_name.trim() === ""
                }
                onClick={() => {
                  void fetchProviderMetadata();
                }}
              >
                {metaState === "loading" ? "Fetching…" : "Fetch from provider"}
              </button>
              {metaState === "done" && metaMessage !== "" ? (
                <span className="field-hint">{metaMessage}</span>
              ) : null}
            </span>
          </div>
        </div>
        {/* S-208: checkbox rows use .field-checkbox so the full-width
            .field input treatment no longer stretches the boxes. */}
        <label className="field field-checkbox">
          <input
            type="checkbox"
            checked={values.supports_tools}
            onChange={(e) => setField("supports_tools", e.target.checked)}
          />
          <span>Supports tool calling</span>
        </label>
        <label className="field field-checkbox">
          <input
            type="checkbox"
            checked={values.supports_vision}
            onChange={(e) => setField("supports_vision", e.target.checked)}
          />
          <span>Supports vision (image input)</span>
        </label>
        {/* S-438/0082: thinking capability is declared here because
            providers expose no capability API, and the accepted values
            differ per model (GPT-6.1 Sol: low/medium/high/xhigh/max).
            The admin defines the list; the radio marks the model's
            default. Empty list = no thinking knob: reasoning_effort is
            never sent to this model (Albert incident guard). */}
        <fieldset className="field thinking-levels-field">
          <legend>Thinking levels (reasoning effort)</legend>
          {values.thinking_levels.length > 0 ? (
            <ul className="thinking-level-list">
              {values.thinking_levels.map((level) => (
                <li key={level} className="thinking-level-item">
                  <label className="thinking-level-default">
                    <input
                      type="radio"
                      name="model-default-thinking-level"
                      aria-label={`Default thinking level ${level}`}
                      checked={values.default_thinking_level === level}
                      onChange={() => setField("default_thinking_level", level)}
                    />
                    <span>{thinkingLevelLabel(level)}</span>
                  </label>
                  {values.default_thinking_level === level ? <span className="tag">Default</span> : null}
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    aria-label={`Remove ${level} thinking level`}
                    onClick={() => removeThinkingLevel(level)}
                  >
                    Remove
                  </button>
                </li>
              ))}
            </ul>
          ) : (
            <span className="field-hint">
              No thinking levels — reasoning_effort is never sent to this model.
            </span>
          )}
          <div className="thinking-level-add">
            <input
              type="text"
              value={newThinkingLevel}
              placeholder="e.g. xhigh"
              aria-label="New thinking level"
              onChange={(e) => setNewThinkingLevel(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  addThinkingLevel();
                }
              }}
            />
            <button
              type="button"
              className="btn btn-sm"
              onClick={addThinkingLevel}
              disabled={!asThinkingLevel(newThinkingLevel)}
            >
              Add
            </button>
          </div>
          <span className="field-hint">
            List the effort values this model accepts, in order (lowercase, max 8). Pick the
            radio of the level to use by default.
          </span>
        </fieldset>
        <div className="field-row">
          {PRICING_RATE_KEYS.map((key) => (
            <label key={key} className="field">
              <span>{PRICING_RATE_LABELS[key]} ($ per 1M tokens)</span>
              <input
                type="number"
                min={0}
                step="any"
                value={values.pricing[key]}
                onChange={(e) => setRate(key, e.target.value)}
                placeholder="0.00"
              />
            </label>
          ))}
        </div>
        <label className="field">
          <span>Long-context threshold (tokens, optional)</span>
          <input
            type="number"
            min={0}
            value={values.long_context_threshold_tokens}
            onChange={(e) => setField("long_context_threshold_tokens", e.target.value)}
            placeholder="272000"
          />
          <span className="field-hint">
            Top-level field: splits short vs long context pricing tiers (ADR-0010 D8). All four rates are required.
          </span>
        </label>
      </ModalForm>
    </Modal>
  );
}

function ProviderModal({
  provider,
  onClose,
  onSaved,
}: {
  readonly provider: AIProvider | null;
  readonly onClose: () => void;
  // note: the gateway outcome of an edit (S-430), shown after the save.
  readonly onSaved: (note?: string) => void;
}) {
  const { token } = useAuth();
  const [name, setName] = useState(provider?.name ?? "");
  const [kind, setKind] = useState(provider?.kind ?? "openai");
  const [baseUrl, setBaseUrl] = useState(provider?.base_url ?? "");
  // S-155: paste the key directly; the control-plane stores it as a
  // Kubernetes Secret. On edit, the current key shows masked and an
  // empty input means "keep unchanged".
  const [apiKey, setApiKey] = useState("");
  // WP8 (0014): default_model / models inputs removed from the provider
  // form — model configuration lives on the AI Models underneath.
  // S-128: no provider-level pricing — rates belong on the AI Models.
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // S-180: pre-save connection test — runs against the CURRENT form
  // values (base URL + pasted key); on edit, a blank key falls back to
  // the stored Secret server-side. Nothing is persisted by the test.
  const [testState, setTestState] = useState<TestState>("idle");
  const [testResult, setTestResult] = useState<TestResult | null>(null);

  function resetTest() {
    setTestState("idle");
    setTestResult(null);
  }

  async function runTest() {
    setTestState("testing");
    setTestResult(null);
    try {
      const payload = buildProviderTestPayload({ base_url: baseUrl, api_key: apiKey, providerId: provider?.id, kind });
      const raw = await apiPost<unknown>("/registry/ai-providers/test", token, payload, { timeoutMs: TEST_TIMEOUT_MS });
      setTestResult(parseTestResult(raw));
    } catch (err) {
      setTestResult(failureResult(err, "test request failed"));
    } finally {
      setTestState("done");
    }
  }

  return (
    <Modal title={provider ? `Edit provider “${provider.name}”` : "Register AI provider"} onClose={onClose}>
      <ModalForm
        busy={busy}
        error={error}
        submitLabel={provider ? "Save changes" : "Register"}
        submitDisabled={name.trim() === "" || baseUrl.trim() === "" || kind.trim() === ""}
        onCancel={onClose}
        testArea={
          <>
            {/* S-180 follow-up: Test moved into the footer button row so
                it matches Cancel/Save instead of floating mid-form. */}
            <button
              type="button"
              className="btn"
              disabled={testState === "testing" || (baseUrl.trim() === "" && !provider)}
              onClick={() => {
                runTest();
              }}
            >
              {testState === "testing" ? "Testing…" : "Test connection"}
            </button>
            <TestStatus state={testState} result={testResult} />
          </>
        }
        onSubmit={async () => {
          setBusy(true);
          setError("");
          try {
            const body: Record<string, string> = {
              name: name.trim(),
              kind: kind.trim(),
              base_url: baseUrl.trim(),
            };
            // Only send a key when one was typed; omitting keeps the
            // stored Secret (S-155).
            if (apiKey.trim() !== "") {
              body.api_key = apiKey.trim();
            }
            if (provider) {
              const saved = await apiPatch<unknown>(`/registry/ai-providers/${provider.id}`, token, body);
              onSaved(formatProviderGatewaySync(saved));
            } else {
              await apiPost("/registry/ai-providers", token, body);
              onSaved();
            }
          } catch (err) {
            setError(err instanceof Error ? err.message : "save failed");
            setBusy(false);
          }
        }}
      >
        <div className="field-row">
          <label className="field">
            <span>Name</span>
            <input value={name} onChange={(e) => setName(e.target.value)} placeholder="openai-prod" autoFocus />
          </label>
          <label className="field">
            <span>Kind</span>
            {/* S-132: dropdown of known API kinds instead of free text. */}
            <Select value={kind} onChange={setKind} options={kindOptionsFor(provider?.kind)} />
          </label>
        </div>
        <label className="field">
          <span>Base URL</span>
          <input
            value={baseUrl}
            onChange={(e) => {
              setBaseUrl(e.target.value);
              resetTest();
            }}
            placeholder="https://api.openai.com/v1"
          />
        </label>
        {/* S-180 follow-up: full-width API key field (was stuck in a
            two-column field-row, so it only took half the dialog). */}
        <label className="field">
          <span>API key</span>
          {/* S-155: paste-to-secret. type=password so the pasted key
              never renders in cleartext. S-187: the placeholder is just
              the masked key (fixed mask + last 5 chars from
              api_key_masked); the "keep current" semantics moved to the
              helper text below. */}
          <input
            type="password"
            value={apiKey}
            onChange={(e) => {
              setApiKey(e.target.value);
              resetTest();
            }}
            autoComplete="new-password"
            placeholder={
              provider?.has_api_key
                ? formatMaskedApiKey(provider.api_key_masked)
                : "Paste API key (kept by the platform)"
            }
          />
          <small className="field-hint">
            {provider?.has_api_key
              ? "Kept by the platform and never shown again. Leave blank to keep the current key."
              : "Kept by the platform and never shown again."}
          </small>
        </label>
      </ModalForm>
    </Modal>
  );
}
