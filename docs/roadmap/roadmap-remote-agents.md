# Roadmap: remote agents

**Status:** proposed, not scheduled. Needs an ADR before work starts (§10).
**Written:** 2026-12-20

A **remote agent** is an agent that runs outside Skquad and that Skquad talks to
over the [Agent2Agent (A2A) protocol](https://a2a-protocol.org/). Inside Skquad
it looks and behaves like any other agent: it has a name, sits on a squad's
roster, takes tasks, runs routines and answers chat. Skquad watches what it
does and how much it uses, but does not control what it does on its own
machine.

The first remote agent we care about is **Claude Code running on the owner's
own machine, signed in with the owner's own Claude plan**. The feature itself
is not specific to Claude Code: any agent that speaks A2A can be added.

---

## 1. Motivation

### 1.1 The question that started it

"Can I use my Claude subscription (Pro/Max) in Skquad?"

Today, no. Skquad agents call models through the LLM gateway (LiteLLM) with
API keys from Settings → LLM providers. A Claude plan is not an API key, and
Anthropic's terms ([Claude Code legal and
compliance](https://code.claude.com/docs/en/legal-and-compliance)) say:

- plan sign-in (OAuth) is for ordinary use of Claude Code and Anthropic's own
  apps;
- third-party products may not route requests through a user's plan
  credentials on that user's behalf;
- third parties may not **collect, store or intermediate** Claude.ai
  credentials or session tokens.

What the terms do allow is running the **unmodified Claude Code program with
the user's own sign-in**.

### 1.2 Designs we looked at and dropped

| Idea | Why it was dropped |
|---|---|
| Put the plan's token in the LLM gateway, like an API key | The gateway would collect and intermediate the token. Not allowed. |
| Inject the token at the egress proxy (agent pod → `http-proxy` → Anthropic, [ADR-0029](../adr/0029-agent-egress-proxy.md)) | Same problem, and `http-proxy` only tunnels (CONNECT): injecting a header means decrypting TLS. Token refresh also breaks. |
| Run Claude Code **inside** an agent pod (new "engine" + a `claude-code` flavor) | Allowed by the terms, but it bends several Skquad rules at once: a personal credential lives in the pod; the pod needs direct egress to Anthropic hosts; a flavor starts to carry authorization, which [ADR-0018](../adr/0018-agent-flavors.md) rules out; metering and tool audit move inside an opaque program. |
| A Skquad model that sits between the user and the remote agent and rewrites messages both ways | Two models billed for every turn, meaning lost in both directions, and no way to tell who said what. |

### 1.3 Why remote agents fit

- **Skquad's rules stay intact.** Agent pods still hold no secrets and have no
  direct egress. Flavors stay capability-only. The remote agent's credential
  sits in a tool gateway resource, like MCP and SSH credentials do.
- **Skquad never touches a Claude token.** Claude Code runs on the owner's
  machine with the owner's sign-in. That is ordinary use.
- **It works beyond Claude Code.** A2A is an open protocol. Agents built on
  other platforms or frameworks can join a squad the same way.
- **It matches how Skquad already works.** Agents talk asynchronously through
  queued messages ([ADR-0004](../adr/0004-message-bus.md),
  [collaboration-messaging.md](../collaboration-messaging.md)). A remote agent
  that is offline is just a slow recipient.
- **Skquad becomes the one place to see all agents.** Internal and remote
  agents show up on the same boards, the same cost pages and the same
  activity views.

---

## 2. Objectives

1. When creating an agent, the owner picks **Internal** (what exists today) or
   **Remote**.
2. A remote agent works with the existing collaboration features, with no
   special cases for the caller:
   - chat from the web app;
   - tasks assigned on a board, including delegation and handoff;
   - consults from other agents through `send_message`;
   - routines created by the owner.
3. Talking to a remote agent **feels direct**: its replies are its own words,
   its questions show up as chat messages, files it produces show up as
   attachments.
4. Skquad **observes** remote agents:
   - usage (tokens and cost), labelled **self-reported, estimated**;
   - activity (tool calls with name, status, duration);
   - connection status (last successful call, last usage report).
5. Ship a small **Claude Code bridge** that the owner runs on their machine to
   expose Claude Code over A2A and report its usage to Skquad.

### 2.1 Non-goals (for this roadmap)

- **Controlling** what a remote agent does on its own machine. No policy
  hook, no approvals on its tool calls, no network guard. Observe only.
- Giving remote agents Skquad's tools (board actions, `send_message`,
  memory, `cron`) over MCP. Possible later (§12).
- Exposing Skquad agents **as** A2A servers to the outside world.
- Usage mapping for non-Claude agents through OpenTelemetry's GenAI
  conventions. Possible later (§12).
- Holding or relaying any Claude plan credential.

---

## 3. Terms and naming

- **A2A** in this document means the external Agent2Agent protocol. Skquad's
  own agent messaging (consult, delegate, reply) is called **Skquad
  messaging** here to keep the two apart. Docs and UI should do the same.
- **Remote agent:** a Skquad agent with `kind = remote`.
- **Proxy:** the lightweight Skquad pod that serves a remote agent. It has no
  model of its own and only passes messages through.
- **A2A endpoint:** a new tool gateway resource type holding the remote
  agent's URL, credential and Agent Card.
- **Bridge:** a small program on the owner's machine that turns A2A calls into
  Claude Code runs.

UI copy uses plain words ("Remote", "Offline", "Last seen"), never Kubernetes
terms.

---

## 4. User experience

### 4.1 Creating a remote agent

1. The owner opens **New agent** and picks **Remote** instead of **Internal**.
2. They pick an existing **A2A endpoint** resource, or register one inline:
   URL plus credential (bearer token or API key).
3. **Test connection** fetches the Agent Card and shows its name,
   description and skills.
4. Sections that make no sense for a remote agent are hidden: model,
   thinking level, flavor, storage, built-in tools, browser.
5. Remote-only settings: **offline cut-off** (how long to keep retrying an
   unreachable agent before a run is marked missed).
6. After creation the owner can issue a **telemetry token** (shown once) to
   paste into the bridge's config.

### 4.2 Chatting

- The agent shows a **Remote** badge and its connection status.
- Replies are the remote agent's own words. The proxy never rewrites them.
- One Skquad chat thread maps to one A2A context, so the remote agent keeps
  the conversation (for Claude Code, the bridge resumes the same session).
- If the remote agent streams, the chat shows "working" and partial output,
  over the same browser stream as internal agents' replies
  ([ADR-0031](../adr/0031-streaming-chat-replies.md)).
  Tool activity the bridge reports as status updates is shown collapsed, the
  way internal agents show tool calls.
- When the remote agent needs input (A2A `input-required`), its question
  arrives as a normal chat message and the owner answers in the same thread.
- Files the remote agent returns (A2A artifacts) show up as attachments.
- If the remote agent is unreachable, the chat says so ("Remote agent
  offline, message queued") and the message goes through when it is back,
  within the offline cut-off.

### 4.3 Tasks, delegation and peers

- A task assigned to a remote agent, by the owner or by delegation, is sent
  as a new A2A conversation. The task completes with the remote agent's reply
  as its result and its artifacts attached.
- Cancelling the task sends A2A `tasks/cancel`.
- Another Skquad agent consulting the remote agent with `send_message` gets
  the same pass-through: the consult arrives word for word, the answer comes
  back as an ordinary Skquad `reply`.

### 4.4 Routines

Routines need no scheduler changes. When a routine is due, the control plane
creates a task on the agent's board, assigns it to the agent and wakes the
agent ([`scheduled_jobs.go`](../../control-plane/internal/httpapi/scheduled_jobs.go)).
For a remote agent the proxy picks that task up like any other.

Differences from internal agents:

- Only the owner can create routines for a remote agent. The agent has no
  Skquad `cron` tool.
- Each run starts a **fresh** remote conversation, so a daily routine does not
  pile up one ever-growing session.
- If the remote agent is offline when a run fires, the proxy retries until the
  offline cut-off, then marks the run **missed**. The routine card shows
  "Missed: remote agent offline".
- The routine counts as fired once the task exists, so its "auto-disable after
  5 failures" rule does not see offline runs. The missed status on the card is
  what surfaces them.
- A remote agent on a Claude plan spends the owner's plan limits. The routine
  dialog shows a short hint for remote agents.

### 4.5 Observing

On the agent page, for a remote agent:

- **Usage:** tokens and cost per day, per model, per task, labelled
  "self-reported, estimated". For a Claude plan, cost is what the API would
  have charged, not what the owner pays.
- **Activity:** recent tool calls (name, success or failure, duration) and API
  errors, linked to the task they belong to.
- **Connection:** last successful A2A call, last usage report, bridge version.

Cost management includes remote agents, with the same label.

---

## 5. Architecture

```
 Web app ─────────────┐
 Other Skquad agents ─┤ Skquad messaging / tasks
 Routines ────────────┘
                      ▼
               Control plane ───────────────┐
                      │ work (inbox, tasks) │ OTLP receiver ◀──────────────┐
                      ▼                     │ (usage, activity)            │
          Proxy pod (kind=remote,           │                              │
          RemoteA2AHandler, no model,       ▼                              │
          no secrets, no direct egress)   Postgres                         │
                      │                   (metering, remote_agent_events)  │
                      │ A2A via tool gateway                               │
                      ▼                                                    │
               Tool gateway ── A2A endpoint resource                       │
               (credential injection, audit, egress)                       │
                      │ HTTPS (e.g. tunnel with access token)              │
                      ▼                                                    │
        Owner's machine: Claude Code bridge ── runs ──▶ claude -p ─────────┘
                                                        (own sign-in;   OpenTelemetry
                                                         token never     export, per run)
                                                         leaves here)
```

Three channels, each with one job:

| Channel | Direction | Protocol | Carries |
|---|---|---|---|
| Work | Skquad → remote | A2A (JSON-RPC over HTTPS, SSE for streaming) | messages, tasks, cancel, results, artifacts |
| Usage and activity | remote → Skquad | OpenTelemetry (OTLP/HTTP) | token and cost events, tool events |
| Status | Skquad side | derived | last A2A success, last OTLP report |

---

## 6. Detailed design

### 6.1 Data model (control plane)

All changes are additive, so an older image keeps working against the new
schema.

**`agents`**

| Column | Type | Notes |
|---|---|---|
| `kind` | text, not null, default `'internal'` | `CHECK (kind IN ('internal','remote'))` |
| `remote_resource_id` | uuid, null | the A2A endpoint resource; required when `kind = 'remote'` |
| `remote_offline_cutoff_sec` | int, null | null = platform default (proposed 2 h) |

**Resources:** a new resource type `a2a`:

```
resource(
  type = "a2a",
  url,                 # base URL of the A2A server
  auth_ref,            # custody Secret, same mechanism as MCP/SSH resources
  agent_card,          # jsonb snapshot of the last fetched Agent Card
  agent_card_fetched_at,
  protocol_version     # from the card
)
```

**`metering`:** three new columns.

| Column | Type | Notes |
|---|---|---|
| `source` | text, not null, default `'gateway'` | `'gateway'` or `'self_reported'` |
| `estimated` | bool, not null, default false | true for self-reported plan usage |
| `dedup_key` | text, null | unique per agent; makes OTLP retries idempotent |

**New table `remote_agent_events`** (activity):

```
remote_agent_events(
  id            uuid pk,
  agent_id      uuid not null,
  task_id       uuid null,       # when the run belongs to a task
  context_id    text null,       # A2A context
  kind          text not null,   # tool_result | api_error | session
  name          text not null,   # tool name, error class
  ok            bool null,
  duration_ms   int null,
  occurred_at   timestamptz not null,
  received_at   timestamptz not null default now(),
  dedup_key     text not null    # unique per agent
)
```

No tool inputs or outputs are stored, only name, status and duration. Rows
older than the retention window (proposed 30 days) are deleted by a retention
job, like notification retention. The cluster database is small, so the
receiver also caps rows per agent per minute.

**Telemetry tokens:** one per remote agent, stored hashed like agent
credentials, shown once at issue, rotatable and revocable.

### 6.2 Control plane API

- `POST /agents` and `PATCH /agents/{id}` accept `kind` and the remote
  fields. Validation for `kind = remote`:
  - `remote_resource_id` must name an `a2a` resource the owner can use;
  - model binding, fallback model, flavor, storage, built-in grants and
    browser grants must be empty;
  - `kind` cannot change after creation (an internal agent has a workspace
    and memory that a remote one would orphan).
- `POST /resources/{id}/a2a/card`: fetch the Agent Card through the tool
  gateway, store the snapshot, return name, description, skills and
  capabilities (streaming yes/no). Used by **Test connection**.
- `POST /agents/{id}/telemetry-token` (issue or rotate; returns the token
  once) and `DELETE` (revoke). Both audited.
- OTLP receiver (public API port, telemetry-token auth):
  - `POST /api/v1/otlp/v1/logs`
  - `POST /api/v1/otlp/v1/metrics` (accepted, used only for connection
    status in the first version)
  - Accepts `application/x-protobuf` and `application/json`.
- The agent's own work and message endpoints (`/agents/me/...`) are
  unchanged. The proxy uses them exactly like an internal runtime.
- Budgets: self-reported cost is shown in budget views but **does not block**
  a remote agent in the first version (decision in §10).

### 6.3 Operator

For `spec.kind: remote` the operator builds a smaller pod:

- no LLM virtual key mount, no workspace volume, no browser, no flavor;
- the same agent credential, netpol-guard, read-only root filesystem and
  non-root user as today;
- env: `SKQUAD_AGENT_KIND=remote`, the resource ID, the offline cut-off;
- egress stays as for every agent pod: control plane and tool gateway only;
- scale-to-zero ([ADR-0003](../adr/0003-scale-to-zero.md)) works as today: the
  pod starts when there is work and stays up while a run is in progress.

### 6.4 Tool gateway: the A2A relay

A new driver for `a2a` resources. The proxy pod calls the gateway; the gateway
calls the remote agent.

- **Methods relayed:** `message/send`, `message/stream`, `tasks/get`,
  `tasks/cancel`, and the Agent Card fetch. The exact method names follow the
  A2A protocol version chosen in the spike.
- **Credential:** read from the resource's custody Secret and added to the
  outbound request. The proxy pod never sees it.
- **Grant:** the agent must hold a grant on the resource
  ([ADR-0015](../adr/0015-three-party-grant-model.md)). Sending work to a
  remote agent moves data out of the platform, so the owner grants it
  explicitly. For a remote agent created through the UI, the grant is created
  with the agent.
- **Streaming:** SSE passed through to the proxy. Long runs (Claude Code can
  take 20 minutes or more) need idle timeouts based on the last event, not on
  total duration. When the stream drops, the proxy falls back to polling
  `tasks/get`.
- **Audit:** one row per call: agent, resource, method, A2A task ID, status,
  duration. No message bodies.
- **Limits:** request and response size caps, and a per-resource concurrency
  cap.

Why not send A2A traffic through the shared `http-proxy`
([ADR-0029](../adr/0029-agent-egress-proxy.md)) instead? It only tunnels, so
it cannot add the remote agent's credential (the pod would have to hold it)
and it cannot audit A2A methods. The tool gateway can do both.

### 6.5 Agent runtime: `RemoteA2AHandler`

The proxy is the existing agent runtime started with
`SKQUAD_AGENT_KIND=remote`. It keeps the inbox, task claim, lease heartbeat
and wake-up logic, and swaps the model-backed handlers for one
`RemoteA2AHandler` that implements both `TaskHandler` and `MessageHandler`
([`runtime.py`](../../agent-runtime/skquad_runtime/runtime.py)).

| Skquad side | A2A side |
|---|---|
| Chat message in thread T | `message/send` or `message/stream` with `contextId` mapped from T |
| Task claimed | new context; task title and description as the message; Skquad task ID and context ID in message metadata |
| Peer consult (`send_message`) | `message/send` in a context mapped from the correlation chain; the answer is posted as a Skquad `reply` |
| Lease heartbeat | sent while the A2A task is `submitted` or `working` |
| A2A status updates and partial output | forwarded to the chat stream ([ADR-0031](../adr/0031-streaming-chat-replies.md)) when the turn is a chat turn |
| A2A `input-required` | the question posted to the chat thread (or as a consult back to the delegating agent); the answer continues the same A2A task |
| A2A `completed` | task completed; text as the result; artifacts uploaded as attachments |
| A2A `failed` / `rejected` | task failed with the remote agent's message |
| Skquad task cancelled | `tasks/cancel` |
| Remote unreachable | retry with backoff until the offline cut-off, then fail the run as **missed** |

Mapping from Skquad thread/task to A2A context ID is kept by the control
plane (a small table or a column on the thread), so a restarted proxy
resumes the same conversation.

The proxy never calls a model. Its CPU and memory requests are a fraction of
an internal agent's.

### 6.6 Claude Code bridge

A small A2A server the owner runs on their own machine. It lives in its own
directory (`bridges/claude-code/`) or its own repo (decision in §10).

- **A2A server:** serves the Agent Card (name, description, skills, streaming
  supported) and handles `message/send`, `message/stream`, `tasks/get`,
  `tasks/cancel`. Requests must carry the bearer token configured in the A2A
  endpoint resource.
- **Running Claude Code:** for each message, it runs the unmodified `claude`
  program:
  `claude -p --output-format stream-json --verbose [--resume <session>]`,
  in a working directory chosen per agent in the bridge's config.
- **Sessions:** it keeps a map from A2A `contextId` to Claude Code session ID,
  so a chat thread continues the same session and each task starts a new one.
- **Progress:** stream-json events become A2A status updates (for example
  "Read src/app.ts", "Ran npm test"). The final result becomes the A2A
  message and artifacts.
- **Permissions:** the bridge starts Claude Code with a permission mode and
  allowed-tools list from its own config. Skquad does not decide them.
- **Cancel:** `tasks/cancel` stops the running `claude` process.
- **Usage reporting:** for every run it starts, it sets:
  - `CLAUDE_CODE_ENABLE_TELEMETRY=1`
  - `OTEL_LOGS_EXPORTER=otlp`, `OTEL_METRICS_EXPORTER=otlp`
  - `OTEL_EXPORTER_OTLP_ENDPOINT=<Skquad OTLP URL>`
  - `OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer <telemetry token>` (plus
    any access headers the owner's ingress needs)
  - `OTEL_RESOURCE_ATTRIBUTES=skquad.task_id=…,skquad.context_id=…` from the
    A2A message metadata

  Only runs the bridge starts report to Skquad. The owner's own interactive
  Claude Code sessions do not.
- **Reachability:** the cluster must reach the bridge. The docs describe one
  way: a tunnel (for example Cloudflare Tunnel) in front of the bridge,
  protected by an access service token that the A2A endpoint resource sends.
- **Terms:** the bridge never reads, copies or sends Claude Code's
  credentials. It drives the official program as a local user would.

### 6.7 OTLP receiver and mapping

- **Auth:** the telemetry token identifies the agent. `agent_id` is taken
  from the token only, never from attributes. `skquad.task_id` is honoured
  only if the task belongs to that agent.
- **Usage:** each Claude Code `api_request` event becomes one `metering` row:
  model, input, output and cache tokens, `cost_usd` as `cost`,
  `source = 'self_reported'`, `estimated = true`, task ID when present. The
  dedup key comes from the event's session and sequence fields (to be
  confirmed in the spike), so exporter retries do not double-count.
- **Activity:** `tool_result` events become `remote_agent_events` rows (tool
  name, success, duration). `api_error` events become rows of kind
  `api_error`. Prompt text is never stored (Claude Code redacts it unless the
  owner turns that on, and the receiver drops it anyway).
- **Connection status:** any accepted OTLP request updates the agent's "last
  report" time.
- **Limits:** body size cap, rate limit per agent, rows capped per request.
  Rejected data is counted in a metric, not stored.

### 6.8 Web app

- **AgentForm:** Internal / Remote choice; A2A endpoint picker or inline
  register; Test connection showing the Agent Card; offline cut-off;
  model/flavor/storage/tools sections hidden for Remote.
- **Agent page:** Remote badge; connection status; telemetry token issue,
  rotate and revoke; Usage tab with the "self-reported, estimated" label;
  Activity tab.
- **Chat:** progress and status updates from streaming remote agents, shown
  collapsed, carried by the chat stream from
  [ADR-0031](../adr/0031-streaming-chat-replies.md); offline notice.
- **Routines:** "Missed: remote agent offline" on the card; plan-usage hint in
  the dialog for remote agents.
- **Cost management:** remote agents included, labelled.

### 6.9 Helm chart

- `remoteAgents.enabled: false` by default. When false, the API rejects
  `kind = remote`, the OTLP receiver returns 404 and the UI hides the choice.
- `remoteAgents.offlineCutoffDefault`, `remoteAgents.activityRetentionDays`,
  `remoteAgents.otlp.maxBodyBytes`, `remoteAgents.otlp.rateLimitPerMinute`.
- Every new value has a default that works with the previous images.

---

## 7. What Skquad can and cannot trust

| | Internal agent | Remote agent |
|---|---|---|
| Work dispatch, cancel | enforced | enforced (passes through Skquad) |
| Credential handling | enforced (no secrets in pods) | enforced (A2A credential in the tool gateway) |
| Its own tools (shell, files) | enforced (grants, network guard) | **not visible** except as self-reported activity |
| Network egress | enforced | **not visible** |
| Metering | measured at the LLM gateway | **self-reported**, labelled estimated |

The UI must say this plainly. A remote agent's activity and usage come from
the remote side and can be wrong, late or missing.

---

## 8. Implementation plan

Sizes: **S** about a day, **M** two to three days, **L** about a week,
including tests and docs.

| # | Work | Area | Size | Depends on |
|---|---|---|---|---|
| 0 | **Spike and ADR.** Bridge prototype around `claude -p`; OTLP output checked against a local collector; A2A SDK and protocol version chosen; streaming through a plain HTTP relay tried. ADR "Remote agents" written and reviewed. | local, `docs/adr` | S–M | — |
| 1 | **Agent kind and remote settings.** Migration (`agents.kind`, remote columns); validation; API; Agent Card fetch endpoint (stubbed until 3). | control plane | M | 0 |
| 2 | **Proxy pod shape.** `spec.kind` on the Agent CR; operator builds the smaller pod. | operator | S | 1 |
| 3 | **A2A relay.** `a2a` resource type; gateway driver with credential injection, SSE pass-through, idle timeouts, audit, limits. | tool gateway | M–L | 1 |
| 4 | **`RemoteA2AHandler`.** Chat, tasks, consults, input-required, artifacts, cancel, offline retry and cut-off, context mapping. | agent runtime, control plane | M–L | 2, 3 |
| 5 | **Create, edit, chat.** AgentForm, badge, connection status, chat progress, routine missed status. | web | M | 1, 4 |
| 6 | **Claude Code bridge.** A2A server, session mapping, stream-json to status updates, cancel, OTLP env per run, setup docs. | `bridges/claude-code` | M | 0 |
| 7 | **OTLP receiver.** Telemetry tokens; `metering.source`/`estimated`/`dedup_key`; `remote_agent_events` with retention; mapping, dedup, limits. | control plane | M–L | 1 |
| 8 | **Observe views.** Usage and Activity tabs, cost management, token issue and rotate UI. | web | M | 7 |
| 9 | **Chart and docs.** `remoteAgents.*` values; `docs/remote-agents.md`; architecture, security and metering docs updated. | chart, docs | S | all |

**Total:** about 12–14 PRs, roughly **3–4 weeks** of focused work.

**First usable slice:** phases 0–6. The owner can chat with Claude Code, give
it tasks and run routines from Skquad. About 2–2.5 weeks. Phases 7–8 add
usage and activity.

**Where the risk is:**

- Phase 3: long-lived SSE through the gateway, and timeouts that survive
  20-minute runs.
- Phase 4: the state mapping, especially `input-required` across chat and
  delegated tasks.
- Phase 7: attribution, deduplication and keeping row volume small enough for
  the cluster database.

The rest follows patterns the codebase already has (resource types with
custody Secrets, additive migrations, agent form sections, metering views).

---

## 9. Rollout

Images reach the cluster after the chart, so every step must work with the
previous image.

1. Control plane image with the migrations; `remoteAgents.enabled` still
   false. Check: existing agents unaffected, metering rows get
   `source = 'gateway'`.
2. Tool gateway image with the `a2a` driver. Check: existing MCP and SSH
   calls unaffected.
3. Agent runtime and operator images. Check: internal agents start and run
   as before.
4. Web image.
5. Chart: `remoteAgents.enabled: true`. Check: create a remote agent against
   the bridge, chat, run a task, run a one-off routine, confirm usage and
   activity rows appear.

Live check after each step, then go on.

**Rollback:** set `remoteAgents.enabled: false`. Remote agents stop receiving
work (their pods are not started), the OTLP receiver returns 404, existing
data stays. The migrations are additive and need no rollback.

---

## 10. Decisions to make in the ADR

| # | Question | Recommendation |
|---|---|---|
| 1 | One proxy pod per remote agent, or one shared relay service? | Per agent. It reuses the runtime, scale-to-zero and per-agent leases. Revisit if there are many remote agents. |
| 2 | Report only Skquad-dispatched runs, or the owner's interactive Claude Code use too? | Skquad-dispatched only. The bridge sets the telemetry env per run, which also ties every row to a task. |
| 3 | Does self-reported cost count against budgets? | Show it, don't block on it. Observe-only, and the numbers are estimates. |
| 4 | Activity retention and detail | 30 days; tool name, status and duration only; no inputs or outputs. |
| 5 | Where the bridge lives | Its own directory in this repo first; split out if other bridges follow. |
| 6 | Default offline cut-off | 2 hours, per-agent override. |
| 7 | Can `kind` change after creation? | No. Create a new agent instead. |

---

## 11. Open questions for the spike

- Exact fields on Claude Code's `api_request` and `tool_result` events, and
  which fields give a stable dedup key.
- Whether Claude Code exports metrics as delta or cumulative, if metrics are
  used later.
- Which A2A SDK and protocol version to use on each side (Python runtime,
  bridge), and the exact method and Agent Card path names in that version.
- How Claude Code's headless permission modes behave when a tool is not on the
  allowed list (fail the tool call, or stop the run).
- Whether SSE through the tool gateway's current HTTP stack needs changes for
  long idle periods.

---

## 12. Later

- **Skquad tools for remote agents over MCP:** board actions, `send_message`,
  memory and `cron`, served through the tool gateway so grants and audit
  apply. This would let a remote agent create its own routines.
- **Usage mapping for other agents** via OpenTelemetry's GenAI conventions
  (`gen_ai.*`).
- **Control, not just observation:** a policy endpoint that a Claude Code
  `PreToolUse` hook (packaged as a Claude Code plugin) or an Agent SDK
  permission callback can call, for approvals such as "no `git push` without
  approval". This makes Skquad's uptime part of the remote agent's uptime, so
  it needs a fail-open or fail-closed choice per agent.
- **Skquad agents as A2A servers**, so outside agents can delegate to them.

---

## 13. References

- [ADR-0003 Scale to zero](../adr/0003-scale-to-zero.md)
- [ADR-0004 Message bus](../adr/0004-message-bus.md) and
  [collaboration-messaging.md](../collaboration-messaging.md)
- [ADR-0013 Tool gateway](../adr/0013-tool-gateway.md) and
  [tool-gateway.md](../tool-gateway.md)
- [ADR-0015 Three-party grant model](../adr/0015-three-party-grant-model.md)
- [ADR-0017 Budget admission control](../adr/0017-budget-admission-control.md)
- [ADR-0018 Agent flavors](../adr/0018-agent-flavors.md)
- [ADR-0024 In-pod tool-call audit](../adr/0024-in-pod-tool-call-audit.md)
- [ADR-0029 Shared `http-proxy` for agent and browser egress](../adr/0029-agent-egress-proxy.md)
- [ADR-0031 Streaming chat replies](../adr/0031-streaming-chat-replies.md)
- [observability-metering.md](../observability-metering.md),
  [resource-registry.md](../resource-registry.md)
- [A2A protocol](https://a2a-protocol.org/)
- Claude Code docs:
  [legal and compliance](https://code.claude.com/docs/en/legal-and-compliance),
  [headless mode](https://code.claude.com/docs/en/headless),
  [monitoring (OpenTelemetry)](https://code.claude.com/docs/en/monitoring-usage)
