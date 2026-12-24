-- ADR-0033 D3/D4: a wait can name an API resource the agent holds a
-- rest grant to; its url is then a path under the resource's base_url,
-- and the tool gateway adds the resource's credential. Waits no longer
-- carry a bearer: the control plane stops writing the column in this
-- release and clears it on the waits it retires; a later release drops
-- it.
ALTER TABLE waits ADD COLUMN IF NOT EXISTS resource_id TEXT NOT NULL DEFAULT '';

-- Chat replies and task subagent threads stored before tool-call logs
-- kept only their allowed fields can hold wait_for arguments, bearer
-- included: as an object in a reply's tool_calls log, or as a JSON string
-- in a subagent thread's calls. Remove the bearer from the objects and
-- replace a string that mentions one. Only rows that may hold one are
-- rewritten; the helper function lives only for this migration.
CREATE FUNCTION skquad_0093_strip_wait_bearer(j jsonb) RETURNS jsonb
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    res jsonb;
    k text;
    v jsonb;
BEGIN
    IF jsonb_typeof(j) = 'array' THEN
        SELECT coalesce(jsonb_agg(skquad_0093_strip_wait_bearer(e) ORDER BY ord), '[]'::jsonb)
          INTO res
          FROM jsonb_array_elements(j) WITH ORDINALITY AS t(e, ord);
        RETURN res;
    END IF;
    IF jsonb_typeof(j) <> 'object' THEN
        RETURN j;
    END IF;
    res := '{}'::jsonb;
    FOR k, v IN SELECT key, value FROM jsonb_each(j) LOOP
        res := res || jsonb_build_object(k, skquad_0093_strip_wait_bearer(v));
    END LOOP;
    IF res->>'name' = 'wait_for' AND res ? 'arguments' THEN
        IF jsonb_typeof(res->'arguments') = 'object' THEN
            res := jsonb_set(res, '{arguments}', (res->'arguments') - 'bearer');
        ELSIF jsonb_typeof(res->'arguments') = 'string'
              AND position('bearer' IN lower(res->>'arguments')) > 0 THEN
            res := jsonb_set(res, '{arguments}', to_jsonb('[removed]'::text));
        END IF;
    END IF;
    RETURN res;
END
$$;

UPDATE messages
SET payload = skquad_0093_strip_wait_bearer(payload)
WHERE payload::text LIKE '%wait\_for%'
  AND lower(payload::text) LIKE '%bearer%';

UPDATE task_executions
SET subagent_thread = skquad_0093_strip_wait_bearer(subagent_thread)
WHERE subagent_thread::text LIKE '%wait\_for%'
  AND lower(subagent_thread::text) LIKE '%bearer%';

DROP FUNCTION skquad_0093_strip_wait_bearer(jsonb);
