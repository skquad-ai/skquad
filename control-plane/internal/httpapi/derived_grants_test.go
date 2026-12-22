package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
	"github.com/skquad-ai/skquad/control-plane/internal/storage"
)

// newDerivedGrantsEnv is a grants env with the 0092 resources seeded.
func newDerivedGrantsEnv(t *testing.T) grantsEnv {
	t.Helper()
	e := newGrantsEnv(t, nil)
	require.NoError(t, e.store.SeedSystemSearchWait(context.Background()))
	return e
}

func setToolFlag(t *testing.T, handler http.Handler, tool string, on bool) {
	t.Helper()
	doJSON(t, handler, http.MethodPatch, pathAdminTools+"/"+tool, map[string]any{"enabled": on}, http.StatusOK, &builtinToolAdminView{})
}

// snapGrantsByID returns the agent's policy snapshot grants by resource id.
func snapGrantsByID(t *testing.T, handler http.Handler, agentID string) map[string]policyGrant {
	t.Helper()
	rec := doRawNoAuth(t, handler, http.MethodGet, "/internal/v1/policy?agent="+agentID, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var snap policySnapshot
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &snap))
	out := map[string]policyGrant{}
	for _, g := range snap.Grants {
		out[g.ResourceID] = g
	}
	return out
}

func TestPolicySnapshotDerivesSearchAndWaitGrants(t *testing.T) {
	t.Parallel()
	e := newDerivedGrantsEnv(t)
	agentID, _ := agentWithCredential(t, e.handler, e.fw, "Derived Squad", "Derived Agent")
	setToolFlag(t, e.handler, domain.BuiltinToolWebSearch, true)
	setToolFlag(t, e.handler, domain.BuiltinToolWaitFor, true)
	grantBuiltins(t, e.handler, agentID, domain.BuiltinToolWebSearch)

	grants := snapGrantsByID(t, e.handler, agentID)

	search, ok := grants[storage.SystemSearchResourceID]
	require.True(t, ok, "web_search grant derives system-search")
	require.Equal(t, string(domain.ResSearch), search.ResourceType)
	var searchCfg map[string]any
	require.NoError(t, json.Unmarshal(search.Config, &searchCfg))
	require.Equal(t, map[string]any{
		"rate_per_min":    float64(30),
		"provider":        "duckduckgo",
		"timeout_seconds": float64(defaultSearchTimeoutSeconds),
		"max_results":     float64(defaultSearchMaxResults),
	}, searchCfg)

	wait, ok := grants[storage.SystemWaitResourceID]
	require.True(t, ok, "wait_for (a default grant) derives system-wait")
	require.Equal(t, string(domain.ResWait), wait.ResourceType)
	require.JSONEq(t, storage.SystemWaitConfig, string(wait.Config))

	// Neither is a `web` grant: the gateway's web_fetch route matches type web.
	for _, g := range grants {
		if g.ResourceType == string(domain.ResWeb) {
			require.NotEqual(t, storage.SystemSearchResourceID, g.ResourceID)
			require.NotEqual(t, storage.SystemWaitResourceID, g.ResourceID)
		}
	}

	// No grant rows are stored for them.
	perms, err := e.store.ListAgentPermissions(context.Background(), agentID)
	require.NoError(t, err)
	for _, p := range perms {
		require.NotContains(t, []string{storage.SystemSearchResourceID, storage.SystemWaitResourceID}, p.ResourceID)
	}
}

func TestPolicySnapshotDerivedGrantsFollowFlagAndGrant(t *testing.T) {
	t.Parallel()
	e := newDerivedGrantsEnv(t)
	agentID, _ := agentWithCredential(t, e.handler, e.fw, "Follow Squad", "Follow Agent")
	setToolFlag(t, e.handler, domain.BuiltinToolWebSearch, true)
	setToolFlag(t, e.handler, domain.BuiltinToolWaitFor, true)

	// Not granted web_search: no system-search, whatever the flag says.
	require.NotContains(t, snapGrantsByID(t, e.handler, agentID), storage.SystemSearchResourceID)

	grantBuiltins(t, e.handler, agentID, domain.BuiltinToolWebSearch)
	require.Contains(t, snapGrantsByID(t, e.handler, agentID), storage.SystemSearchResourceID)

	// Platform flag off: the grant leaves the snapshot, and is back when on.
	setToolFlag(t, e.handler, domain.BuiltinToolWebSearch, false)
	require.NotContains(t, snapGrantsByID(t, e.handler, agentID), storage.SystemSearchResourceID)
	setToolFlag(t, e.handler, domain.BuiltinToolWebSearch, true)
	require.Contains(t, snapGrantsByID(t, e.handler, agentID), storage.SystemSearchResourceID)

	// Revoking wait_for removes system-wait at once.
	require.Contains(t, snapGrantsByID(t, e.handler, agentID), storage.SystemWaitResourceID)
	revokeBuiltins(t, e.handler, agentID, domain.BuiltinToolWaitFor)
	require.NotContains(t, snapGrantsByID(t, e.handler, agentID), storage.SystemWaitResourceID)
}

func TestPolicySnapshotDerivedGrantsNeedTheResource(t *testing.T) {
	t.Parallel()
	// Without migration 0092's rows (an older store) nothing is derived.
	e := newGrantsEnv(t, nil)
	agentID, _ := agentWithCredential(t, e.handler, e.fw, "No Seed Squad", "No Seed Agent")
	setToolFlag(t, e.handler, domain.BuiltinToolWebSearch, true)
	setToolFlag(t, e.handler, domain.BuiltinToolWaitFor, true)
	grantBuiltins(t, e.handler, agentID, domain.BuiltinToolWebSearch)

	grants := snapGrantsByID(t, e.handler, agentID)
	require.NotContains(t, grants, storage.SystemSearchResourceID)
	require.NotContains(t, grants, storage.SystemWaitResourceID)
}

func TestGrantRequestForSystemSearchAndWaitRefused(t *testing.T) {
	t.Parallel()
	e := newDerivedGrantsEnv(t)
	agentID, _ := agentWithCredential(t, e.handler, e.fw, "GR Derived Squad", "GR Derived Agent")
	for _, id := range []string{storage.SystemSearchResourceID, storage.SystemWaitResourceID} {
		var body map[string]map[string]string
		doJSON(t, e.handler, http.MethodPost, "/api/v1/grant-requests", map[string]any{
			"resource_id": id, "agent_id": agentID,
		}, http.StatusConflict, &body)
		require.Equal(t, "system_resource_follows_builtin", body["error"]["code"], id)
	}
}

func TestSeedSystemSearchWaitIdempotent(t *testing.T) {
	t.Parallel()
	store := storage.NewMemoryStore()
	ctx := context.Background()
	require.NoError(t, store.SeedSystemSearchWait(ctx))
	require.NoError(t, store.SeedSystemSearchWait(ctx))
	for id, typ := range map[string]domain.ResourceType{
		storage.SystemSearchResourceID: domain.ResSearch,
		storage.SystemWaitResourceID:   domain.ResWait,
	} {
		res, err := store.GetResourceByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, typ, res.Type)
		require.Equal(t, domain.ResourceActive, res.Status)
	}
}
