-- 0092: ADR-0033 — the system resources behind web_search and the
-- wait_for polls, which move to the tool gateway.
--
-- 1. Resource types 'search' and 'wait'. Each has a type of its own so
--    that neither opens web_fetch: the gateway matches grants by type per
--    route, and /v1/web/fetch matches 'web'. Not grantable: the API's
--    registry and grant type lists leave them out, and the
--    agent_permissions resource_type check (0051) does not include them.
-- 2. The system-search and system-wait resources (fixed UUIDs, system
--    principal). No grant row is stored for them: the policy snapshot
--    derives an agent's grant from its web_search or wait_for built-in
--    grant and the platform flag of that tool.
--    endpoint_config is what the gateway driver reads:
--    - system-search: the per agent rate limit. Provider, timeout and
--      result cap come from the web_search built-in tool's policy.
--    - system-wait: the web driver's shape, with the size cap and
--      timeout the control plane's poller used (1 MiB, 10 s) and a per
--      agent rate limit well above 10 active waits polled every 10
--      minutes.
--
-- Idempotent: fixed UUIDs with ON CONFLICT DO NOTHING.

ALTER TABLE registry_resources DROP CONSTRAINT IF EXISTS registry_resources_type_check;
ALTER TABLE registry_resources ADD CONSTRAINT registry_resources_type_check CHECK (
    type IN ('skill','tool','api','rest','web','mcp','git','ssh','exec','search','wait','knowledge_base','project_workspace')
);

INSERT INTO registry_resources (
    id, type, name, description, endpoint, auth_ref, manifest, status,
    registered_by, endpoint_config, policy_ceiling, risk_tier, egress_class
)
VALUES
(
    '736b7175-6164-4000-8000-000000000004',
    'search',
    'system-search',
    'Web search through the tool gateway (ADR-0033). Follows the web_search built-in grant; not grantable.',
    '', '', '{}', 'active',
    '736b7175-6164-4000-8000-000000000001',
    '{"rate_per_min": 30}', '{}',
    'medium',
    'public'
),
(
    '736b7175-6164-4000-8000-000000000005',
    'wait',
    'system-wait',
    'wait_for polls through the tool gateway (ADR-0033). Follows the wait_for built-in grant; not grantable.',
    '', '', '{}', 'active',
    '736b7175-6164-4000-8000-000000000001',
    '{"deny_domains": [], "deny_cidrs": [], "max_bytes": 1048576, "timeout_seconds": 10, "rate_per_min": 10, "allow_private_network": false}', '{}',
    'medium',
    'public'
)
ON CONFLICT (id) DO NOTHING;
