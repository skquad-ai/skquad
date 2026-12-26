package httpapi

// ADR-0033 step 3: waits on an API resource instead of a stored bearer,
// bearer waits retired, and the wake when repeated failures stop a wait.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/config"
	"github.com/skquad-ai/skquad/control-plane/internal/domain"
	"github.com/skquad-ai/skquad/control-plane/internal/storage"
)

func waitGatewayConfig() *config.Config {
	cfg := testConfig()
	cfg.ToolGatewayURL = "http://tool-gateway.invalid"
	cfg.GatewayInternalToken = waitGWToken
	return cfg
}

func waitAPISetupWith(t *testing.T, cfg *config.Config) (http.Handler, *storage.MemoryStore, domain.Agent, string) {
	t.Helper()
	crWriter := &fakeCRWriter{}
	store := storage.NewMemoryStore()
	handler := NewWithCRWriter(cfg, store, crWriter)
	var squad domain.Squad
	doJSON(t, handler, http.MethodPost, pathSquads, map[string]any{"name": "wait-resource"}, http.StatusCreated, &squad)
	var agent domain.Agent
	doJSON(t, handler, http.MethodPost, pathSquadsPrefix+squad.ID+pathAgents, map[string]any{"name": "waiter"}, http.StatusCreated, &agent)
	var identity domain.AgentIdentity
	doJSON(t, handler, http.MethodPost, pathAgentsPrefix+agent.ID+pathIdentity, nil, http.StatusCreated, &identity)
	credential := crWriter.credentialTokens[identity.CredentialRef]
	require.NotEmpty(t, credential)
	return handler, store, agent, credential
}

// seedRestResource stores an active API resource and, when grant is set,
// grants it to the agent.
func seedRestResource(t *testing.T, store *storage.MemoryStore, agentID, ceiling string, grant bool) string {
	t.Helper()
	ctx := context.Background()
	res, err := store.CreateResource(ctx, &domain.RegistryResource{
		Type: domain.ResRest, Name: "ci-api", Status: domain.ResourceActive, RegisteredBy: "test",
		Manifest: json.RawMessage(`{}`), EndpointConfig: json.RawMessage(`{"base_url":"https://ci.example"}`),
		PolicyCeiling: json.RawMessage(ceiling),
	})
	require.NoError(t, err)
	if grant {
		require.NoError(t, store.GrantAgentPermission(ctx, &domain.AgentPermission{
			AgentID: agentID, ResourceType: domain.ResRest, ResourceID: res.ID, GrantedBy: "test",
		}))
	}
	return res.ID
}

func TestWaitAPIResourceWait(t *testing.T) {
	handler, store, agent, credential := waitAPISetupWith(t, waitGatewayConfig())
	resID := seedRestResource(t, store, agent.ID, `{"methods":["GET"]}`, true)

	var created domain.Wait
	body := waitBody(map[string]any{"url": "/repos/acme/app/actions/runs/7", "resource_id": " " + resID + " "})
	doAgentJSON(t, handler, agent.ID, credential, http.MethodPost, pathWaits, body, http.StatusCreated, &created)
	require.Equal(t, resID, created.ResourceID)
	require.Equal(t, "/repos/acme/app/actions/runs/7", created.URL)

	stored, err := store.GetWait(context.Background(), created.ID)
	require.NoError(t, err)
	require.Equal(t, resID, stored.ResourceID)
	require.Empty(t, stored.Bearer)
}

func TestWaitAPIResourceWaitRefusals(t *testing.T) {
	cases := []struct {
		name    string
		gateway bool
		ceiling string
		grant   bool
		url     string
		code    string
	}{
		{"no gateway", false, `{}`, true, "/x", "tool_unavailable"},
		{"not granted", true, `{}`, false, "/x", "resource_not_granted"},
		{"approval per call", true, `{"require_confirmation":true}`, true, "/x", "resource_needs_approval"},
		{"approval per call on rest_call", true, `{"per_tool":{"rest_call":{"require_confirmation":true}}}`, true, "/x", "resource_needs_approval"},
		{"absolute url", true, `{}`, true, "https://ci.example/x", "invalid_url"},
		{"scheme-relative path", true, `{}`, true, "//evil.example/x", "invalid_url"},
		{"no path", true, `{}`, true, "", "invalid_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := gatewaylessConfig()
			if tc.gateway {
				cfg = waitGatewayConfig()
			}
			handler, store, agent, credential := waitAPISetupWith(t, cfg)
			resID := seedRestResource(t, store, agent.ID, tc.ceiling, tc.grant)
			rec := doAgentRequest(t, handler, agent.ID, credential, http.MethodPost, pathWaits,
				waitBody(map[string]any{"url": tc.url, "resource_id": resID}))
			want := http.StatusBadRequest
			if !tc.gateway {
				want = http.StatusServiceUnavailable
			}
			require.Equal(t, want, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), `"`+tc.code+`"`)
			listed, err := store.ListWaits(context.Background(), agent.ID)
			require.NoError(t, err)
			require.Empty(t, listed)
		})
	}
}

// A grant on a resource that is not an API resource does not make a wait.
func TestWaitAPIResourceWaitNeedsARestResource(t *testing.T) {
	handler, store, agent, credential := waitAPISetupWith(t, waitGatewayConfig())
	ctx := context.Background()
	res, err := store.CreateResource(ctx, &domain.RegistryResource{
		Type: domain.ResMCP, Name: "tools", Status: domain.ResourceActive, RegisteredBy: "test",
		Manifest: json.RawMessage(`{}`), EndpointConfig: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	require.NoError(t, store.GrantAgentPermission(ctx, &domain.AgentPermission{
		AgentID: agent.ID, ResourceType: domain.ResMCP, ResourceID: res.ID, GrantedBy: "test",
	}))
	rec := doAgentRequest(t, handler, agent.ID, credential, http.MethodPost, pathWaits,
		waitBody(map[string]any{"url": "/x", "resource_id": res.ID}))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "resource_not_granted")
}

// A wait stored with a bearer before the bearer was retired is stopped on
// its next check without a fetch: the bearer is cleared and the agent woken.
func TestWaitTickRetiresBearerWait(t *testing.T) {
	store, _, agent := waitStoreSetup(t)
	ctx := context.Background()
	w := newTestWait(t, agent, map[string]any{"json_field": "status", "equals": "success"})
	w.Bearer = "ghp_old_secret"
	w, err := store.CreateWait(ctx, w)
	require.NoError(t, err)

	var fetches atomic.Int32
	fetch := func(context.Context, *domain.Wait) (int, []byte, error) {
		fetches.Add(1)
		return 200, []byte(`{"status":"success"}`), nil
	}
	fired, err := TickWaitsOnce(ctx, store, time.Now().UTC(), fetch)
	require.NoError(t, err)
	require.Equal(t, 1, fired)
	require.Zero(t, fetches.Load(), "a bearer wait is never polled")

	stored, err := store.GetWait(ctx, w.ID)
	require.NoError(t, err)
	require.Empty(t, stored.Bearer)
	require.False(t, stored.Enabled)
	require.Equal(t, bearerRetiredReason, stored.DisabledReason)

	tasks, err := store.ListAgentTasks(ctx, agent.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Contains(t, tasks[0].Description, "resource_id")
	require.NotContains(t, tasks[0].Description, "ghp_old_secret")
}

func TestWaitGatewayFetchSendsResourceID(t *testing.T) {
	var got atomic.Value
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		got.Store(in)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": 200, "bodyB64": base64.StdEncoding.EncodeToString([]byte(`{}`))})
	}))
	t.Cleanup(gw.Close)

	w := &domain.Wait{ID: "w1", AgentID: "a1", URL: "/repos/acme/app", ResourceID: "res-1"}
	status, _, err := gatewayFetcherFor(gw.URL)(context.Background(), w)
	require.NoError(t, err)
	require.Equal(t, 200, status)
	in, _ := got.Load().(map[string]string)
	require.Equal(t, map[string]string{"agent_id": "a1", "wait_id": "w1", "url": "/repos/acme/app", "resource_id": "res-1"}, in)

	// A plain URL wait sends no resource_id.
	w = &domain.Wait{ID: "w2", AgentID: "a1", URL: "https://ci.example/x"}
	_, _, err = gatewayFetcherFor(gw.URL)(context.Background(), w)
	require.NoError(t, err)
	in, _ = got.Load().(map[string]string)
	_, has := in["resource_id"]
	require.False(t, has)
}

// Without a gateway, a stored wait is stopped on its next check and the
// agent is woken: nothing can poll it.
func TestWaitTickWithoutGatewayStopsTheWait(t *testing.T) {
	store, _, agent := waitStoreSetup(t)
	ctx := context.Background()
	w, err := store.CreateWait(ctx, newTestWait(t, agent, map[string]any{"contains": "x"}))
	require.NoError(t, err)

	fired, err := TickWaitsOnce(ctx, store, time.Now().UTC(), NewWaitFetcher(gatewaylessConfig()))
	require.NoError(t, err)
	require.Equal(t, 1, fired)
	stored, err := store.GetWait(ctx, w.ID)
	require.NoError(t, err)
	require.False(t, stored.Enabled)
	require.Contains(t, stored.DisabledReason, "tool gateway")
	tasks, err := store.ListAgentTasks(ctx, agent.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Contains(t, tasks[0].Description, "tool gateway")
}

// finishFailingStore fails FinishWaitCheck, to show that a bearer wait
// that cannot be stopped keeps its bearer and is retired on a later check.
type finishFailingStore struct {
	*storage.MemoryStore
}

func (s finishFailingStore) FinishWaitCheck(context.Context, string, storage.WaitCheckOutcome) error {
	return errors.New("store down")
}

func TestWaitRetireKeepsBearerUntilStopped(t *testing.T) {
	mem, _, agent := waitStoreSetup(t)
	ctx := context.Background()
	w := newTestWait(t, agent, map[string]any{"contains": "x"})
	w.Bearer = "ghp_old_secret"
	w, err := mem.CreateWait(ctx, w)
	require.NoError(t, err)

	fired, err := TickWaitsOnce(ctx, finishFailingStore{mem}, time.Now().UTC(), staticFetcher(200, "x"))
	require.NoError(t, err)
	require.Zero(t, fired)
	stored, err := mem.GetWait(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, "ghp_old_secret", stored.Bearer, "not cleared while the wait is still live")
}
