# ADR-0033: Built-in tools that reach the internet run in the tool gateway

- **Status:** Proposed.
- **Date:** 2026-12-23
- **Builds on:** [ADR-0013](0013-tool-gateway.md) (tool gateway),
  [ADR-0029](0029-agent-egress-proxy.md) (rule 1: the control plane's own
  traffic may go out directly; traffic an agent steers takes a governed
  path), [ADR-0012](0012-builtin-platform-tools.md) (built-in tools).

## Context

Built-in tools run in one of three places, by what they touch:

| Where | Tools | Why there |
|---|---|---|
| Agent pod | `exec`, `process`, `read`, `write`, `edit`, `apply_patch` | The agent's own workspace; no network. |
| Control plane | messaging, `memory_search`, `cron`, `sessions_*`, `board.*` | Platform data. The control plane owns it, checks the grant and writes the audit row in the same transaction. |
| Tool gateway | `browser`, MCP, API resources, git, SSH, `web_fetch` | The outside world. The gateway checks a grant per call, holds the credentials, audits, rate-limits and meters. |

Two built-in tools reach the internet but run in the control plane:

- **`web_search`.** The control plane sends the agent's query to DuckDuckGo,
  Brave or Perplexity with the provider API keys it holds. It checks the
  platform flag and the agent's built-in grant, but the call has no
  per-call audit, rate limit or usage record.
- **`wait_for`.** The control plane's poller fetches the agent's URL every
  10 minutes or more, until a condition matches or the deadline passes. It
  refuses non-public addresses, but the poll has no grant check, audit or
  rate limit at the time it runs.

`web_fetch` moved to the gateway earlier. The control plane forwards it,
but it keeps a direct fetch path for an install without a gateway.

`wait_for` also accepts an optional `bearer` token from the agent. The
tool's description tells the model to use it for private APIs. The control
plane stores the token in plain text and sends it as `Authorization` on
every poll. An agent that holds and stores a credential breaks the rule
that credentials live in the gateway or a protocol service, never with the
agent.

ADR-0029 rule 1 says traffic an agent steers, by choosing where it goes or
what it carries, takes a governed path. Both tools are agent-steered: the
agent picks the `wait_for` URL and writes the `web_search` query.

## Decision

### D1. Every built-in tool that reaches the internet runs in the gateway

`web_search`, `wait_for` polls and `web_fetch` go through the tool gateway.
The control plane makes no outbound call that an agent steers. Its own
calls (admin model list, metadata and test calls, OIDC discovery for user
sign-in) still go out directly (ADR-0029 rule 1).

### D2. `web_search` is a gateway driver

- A `search` driver serves `POST /v1/web/search` with the agent's
  credentials, through the usual pipeline: kill switch, boundary fence,
  authentication, grant lookup, confirmation gate, driver, audit, usage.
- The grant is of the resource type `search`, on a system resource,
  `system-search`, which follows the agent's `web_search` built-in grant,
  as `system-web` follows `web_fetch`. It has its own type for the same
  reason as `wait` (D3): a `web` grant would also open `web_fetch`.
  Provider, timeout and result cap come from the resource's configuration
  in the policy snapshot.
- The Brave and Perplexity API keys live in a gateway Secret. The control
  plane no longer holds them.
- The control plane's `POST /api/v1/tools/web_search` forwards to the
  gateway with the agent's credential headers, so the runtime is unchanged.
- **Audit.** The gateway audit line records the provider, the query's
  length and its SHA-256, the result count, bytes and latency. It does not
  record the query text. The text already exists once, in the tool-event
  record of the `web_search` call; the gateway audit is the metadata layer,
  and a second copy in another log store, with weaker access controls,
  would only add a place for it to leak. The hash is a commitment, not
  privacy: a short query can be recovered by hashing guesses. Do not add
  the text to the gateway audit later on the grounds that the hash already
  reveals it.

### D3. `wait_for` polls through the gateway; the waits stay in the control plane

- The schedule, the stored state and the wake path are platform data and
  stay in the control plane. Only the outbound GET moves.
- The gateway serves `POST /internal/v1/web/fetch-on-behalf` behind the
  control plane's internal token, as it serves `/internal/mcp/enumerate`.
  The gateway has one listener, which agents reach for their own calls;
  they never hold the internal token, so they cannot call this route. The
  body is exactly `{agent_id, wait_id, url,
  resource_id?}`. Nothing else is accepted: no headers, no method, no body
  are passed through, so the route cannot carry a credential the control
  plane chose.
- The gateway loads that agent's policy snapshot and needs a live grant of
  the resource type `wait`, on the system resource `system-wait`, which
  follows the agent's `wait_for` built-in grant. Grants are matched by
  type per route, as for every other gateway route: the agent-facing
  `POST /v1/web/fetch` matches only `web` grants and this route only `wait`
  grants. So an agent granted `wait_for` alone cannot use `web_fetch`, and
  no handler has to special-case a resource id. The grant type and the
  driver need not match: a `wait` grant is served by the web driver, or by
  the rest driver when the wait names an API resource.
- With `resource_id`, the wait names an API resource the agent holds a
  grant to. The gateway runs the GET through the rest driver, which adds
  that resource's credential and applies its policy. The agent never sees
  the credential.
- The poll runs the web driver's checks: the shared `netguard` floor
  (public addresses only, dial-time IP pinning), deny lists, size cap,
  timeout and rate limit. The control plane's own address guard for waits
  is removed, so the check lives in one place.
- The rate limit counts per agent on its `system-wait` grant, the web
  driver's usual per agent and resource bucket, across all of that agent's
  waits. With `resource_id`, the API resource's own per agent limit applies
  as well. An agent has at most 10 active waits by default, each polled no
  more often than every 10 minutes, so a normal agent stays well under it.
- **Audit.** Each poll is audited as the agent's call with
  `via=cp-on-behalf` and the `wait_id`. A poll runs on a schedule, not when
  the agent acted, and the audit has to say so: without the marker the log
  shows agent activity that did not happen at that time.
- **Outcomes.** The grant is checked on every poll, so revoking `wait_for`
  stops the wait. The control plane records three kinds of refusal:
  - connection or HTTP failure: counts toward the five failures in a row
    that disable the wait, as before;
  - rate limited by the gateway: the poll is skipped and retried at the
    next interval, and does not count as a failure;
  - grant revoked or resource gone: the wait is disabled at once with its
    own reason.

### D4. Agents no longer pass credentials to `wait_for`

- The `bearer` argument is removed from the tool and the API. A private
  API is reached through `resource_id` (D3).
- Existing waits that carry a bearer are disabled with the reason
  `bearer_retired`. Each agent is woken once with a note that says why: the
  platform no longer stores credentials in waits, and the wait can be
  created again with a granted API resource.
- The stored tokens are removed in this order: the code stops accepting and
  writing `bearer` (release N); after that release is rolled out
  everywhere, the column is cleared (release N); the column is dropped
  (release N+1). It is never cleared before the rollout, because an older
  pod would write it again.
- Chat messages and task subagent threads written before tool-call logs
  kept only their allowed fields may hold `wait_for` arguments, bearer
  included. They are cleaned in the same change.
- On the reference deployment on 2026-12-23, `waits` was empty and no chat
  message from before that change carried a `wait_for` bearer. The disable,
  wake and clear steps still handle stored data, because other installs
  may have it.
- The runtime's tool description changes in the same release as the
  control plane, never before: a runtime that offers `bearer` to a control
  plane that refuses it fails every such call, and a control plane that
  ignores it silently teaches the model a habit that does nothing.

### D5. Without a tool gateway the three tools are unavailable

The control plane's direct `web_fetch` path and its
`SKQUAD_WEBFETCH_VIA_GATEWAY` setting are removed. An install with
`toolGateway.enabled: false` stays supported, for quick tests in
development. There, `web_fetch`, `web_search` and `wait_for` are shown as
unavailable, and the platform health surface
([ADR-0026](0026-platform-health-surface.md)) shows a degraded condition
that names them. The chart still renders.

### D6. Rollout respects chart/image skew

1. The gateway image with the `search` driver and the on-behalf route ships
   first.
2. The control plane forwards `web_search` and the `wait_for` polls behind
   `SKQUAD_WEBSEARCH_VIA_GATEWAY` and `SKQUAD_WAITFOR_VIA_GATEWAY`, both off
   by default. The chart turns them on after the gateway rollout is
   verified. Polls re-check the grant each time, so the switch needs no
   state migration.
3. The `bearer` removal (D4): control plane, runtime and migration together.
4. The direct paths, the three settings and the control plane's provider
   keys are removed.

## Consequences

- Every built-in tool that reaches the internet gets the same per-call
  grant check, audit, rate limit and usage record as the other gateway
  tools.
- A check that the control plane's outbound HTTP clients are only the
  listed ones (admin model calls, sign-in, in-cluster services) can enforce
  this ADR in CI.
- The control plane can make the gateway fetch as any agent through the
  on-behalf route. That adds no authority: the control plane already grants
  and revokes every agent's access, and the gateway still applies that
  agent's grants to each call. The argument holds only while the route's
  body stays closed and the `via=cp-on-behalf` marker stays mandatory.
- `web_search` and `wait_for` add a network hop. Both are slow already
  (provider calls, polls 10 minutes apart), so the cost does not show.
- An agent whose waits used `bearer` must re-create them with an API
  resource, which a squad owner has to register and grant.
- An install without a gateway loses these three tools.

## Alternatives considered

- **Leave them in the control plane, with their own audit and rate
  limits.** It duplicates what the gateway already does, and the control
  plane keeps outbound clients that agents steer, which ADR-0029 rule 1
  rules out.
- **Move the whole `wait_for` feature into the gateway.** The gateway keeps
  no state of its own. Waits need storage, a scheduler and the wake path,
  which are control-plane concerns.
- **Let `wait_for` polls use the agent's `web_fetch` grant.** An agent
  granted only `wait_for` would lose it, or `wait_for` would have to imply
  `web_fetch`. A separate grant keeps the two apart.
- **A `web` resource for waits that the fetch route refuses by id.** It
  works, but it puts policy in handlers as string checks. The next route
  that matches any `web` grant would accept wait grants again. A type of
  its own makes the separation structural.
- **Keep `bearer`, encrypted at rest.** The agent would still hold and pass
  the credential, and it would be readable in its context and transcript.
  API resources already solve this.
- **Audit the query text.** See D2: it is already stored once, in a place
  with the right access controls.
