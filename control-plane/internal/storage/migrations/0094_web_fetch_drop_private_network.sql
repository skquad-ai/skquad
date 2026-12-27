-- ADR-0033: the tool gateway runs web_fetch, and whether it may reach a
-- private address is set on the web resource's grant
-- (allow_private_network). The built-in web_fetch policy no longer has an
-- allowPrivateNetwork key and the admin API rejects it, so remove it from
-- the stored policy: a client that sends the stored policy back unchanged
-- must not be refused. Nothing reads the key, so removing it changes no
-- behaviour.
UPDATE builtin_tools_config
   SET policy = policy - 'allowPrivateNetwork'
 WHERE name = 'web_fetch'
   AND policy ? 'allowPrivateNetwork';
