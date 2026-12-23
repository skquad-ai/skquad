package httpapi

// ADR-0033 step 2: wait_for polls through the tool gateway, and what the
// gateway's answers do to the wait.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

const waitGWToken = "wait-gw-internal-FAKE" // #nosec G101 -- fake test value

// waitGatewayStub answers the on-behalf route with status and body, and
// checks what the control plane sends.
func waitGatewayStub(t *testing.T, calls *atomic.Int32, status int, body any) *httptest.Server {
	t.Helper()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, "/internal/v1/web/fetch-on-behalf", r.URL.Path)
		require.Equal(t, waitGWToken, r.Header.Get(mcpInternalAuthHeader))
		require.Empty(t, r.Header.Get("Authorization"), "no agent or upstream credential is sent")
		var in map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		require.ElementsMatch(t, []string{"agent_id", "wait_id", "url"}, keysOfStrings(in), "exactly the route's fields")
		require.NotEmpty(t, in["agent_id"])
		require.NotEmpty(t, in["wait_id"])
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(gw.Close)
	return gw
}

func keysOfStrings(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func gatewayFetcherFor(gwURL string) waitFetcher {
	cfg := testConfig()
	cfg.ToolGatewayURL = gwURL
	cfg.GatewayInternalToken = waitGWToken
	cfg.WaitForViaGateway = true
	return NewWaitFetcher(cfg)
}

func TestWaitPollThroughGatewayMatches(t *testing.T) {
	var calls atomic.Int32
	gw := waitGatewayStub(t, &calls, http.StatusOK, map[string]any{
		"status": 200, "bodyB64": base64.StdEncoding.EncodeToString([]byte(`{"status":"success"}`)), "truncated": false,
	})
	store, _, agent := waitStoreSetup(t)
	ctx := context.Background()
	w, err := store.CreateWait(ctx, newTestWait(t, agent, map[string]any{"json_field": "status", "equals": "success"}))
	require.NoError(t, err)

	fired, err := TickWaitsOnce(ctx, store, time.Now().UTC(), gatewayFetcherFor(gw.URL))
	require.NoError(t, err)
	require.Equal(t, 1, fired)
	require.Equal(t, int32(1), calls.Load())
	stored, err := store.GetWait(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, domain.WaitStatusMatched, stored.LastCheckStatus)
}

func TestWaitPollRateLimitedIsSkippedNotFailed(t *testing.T) {
	var calls atomic.Int32
	gw := waitGatewayStub(t, &calls, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
	store, _, agent := waitStoreSetup(t)
	ctx := context.Background()
	now := time.Now().UTC()
	w, err := store.CreateWait(ctx, newTestWait(t, agent, map[string]any{"json_field": "status", "equals": "success"}))
	require.NoError(t, err)
	// One earlier failure: a skip must neither count nor clear it.
	require.NoError(t, store.FailWaitCheck(ctx, w.ID, now.Add(-time.Hour), maxWaitFailures, "x"))

	fired, err := TickWaitsOnce(ctx, store, now, gatewayFetcherFor(gw.URL))
	require.NoError(t, err)
	require.Zero(t, fired)
	stored, err := store.GetWait(ctx, w.ID)
	require.NoError(t, err)
	require.True(t, stored.Enabled)
	require.Equal(t, domain.WaitStatusSkipped, stored.LastCheckStatus)
	require.Equal(t, 1, stored.FailCount)
	require.WithinDuration(t, now.Add(600*time.Second), stored.NextCheckAt, time.Second)
	tasks, err := store.ListAgentTasks(ctx, agent.ID)
	require.NoError(t, err)
	require.Empty(t, tasks, "a skipped poll wakes no one")
}

func TestWaitPollSkippedPastDeadlineExpires(t *testing.T) {
	var calls atomic.Int32
	gw := waitGatewayStub(t, &calls, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
	store, _, agent := waitStoreSetup(t)
	ctx := context.Background()
	w := newTestWait(t, agent, map[string]any{"json_field": "status", "equals": "success"})
	now := time.Now().UTC()
	w.Deadline = now.Add(-time.Second)
	w, err := store.CreateWait(ctx, w)
	require.NoError(t, err)

	fired, err := TickWaitsOnce(ctx, store, now, gatewayFetcherFor(gw.URL))
	require.NoError(t, err)
	require.Equal(t, 1, fired)
	stored, err := store.GetWait(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, domain.WaitStatusExpired, stored.LastCheckStatus)
}

func TestWaitPollRefusedStopsAndWakes(t *testing.T) {
	for code, want := range map[string]string{
		"no_grant":              "no longer granted",
		"confirmation_required": "owner approval for each call",
	} {
		t.Run(code, func(t *testing.T) {
			var calls atomic.Int32
			gw := waitGatewayStub(t, &calls, http.StatusForbidden, map[string]string{"error": code})
			store, _, agent := waitStoreSetup(t)
			ctx := context.Background()
			w, err := store.CreateWait(ctx, newTestWait(t, agent, map[string]any{"json_field": "status", "equals": "success"}))
			require.NoError(t, err)

			fired, err := TickWaitsOnce(ctx, store, time.Now().UTC(), gatewayFetcherFor(gw.URL))
			require.NoError(t, err)
			require.Equal(t, 1, fired)
			stored, err := store.GetWait(ctx, w.ID)
			require.NoError(t, err)
			require.False(t, stored.Enabled)
			require.Equal(t, domain.WaitStatusFailed, stored.LastCheckStatus)
			require.Contains(t, stored.DisabledReason, want)
			tasks, err := store.ListAgentTasks(ctx, agent.ID)
			require.NoError(t, err)
			require.Len(t, tasks, 1)
			require.Contains(t, tasks[0].Title, "Wait stopped")
			require.Contains(t, tasks[0].Description, want)
		})
	}
}

func TestWaitPollOtherGatewayErrorsCountAsFailures(t *testing.T) {
	var calls atomic.Int32
	gw := waitGatewayStub(t, &calls, http.StatusForbidden, map[string]string{"error": "denied", "message": "ssrf_blocked"})
	store, _, agent := waitStoreSetup(t)
	ctx := context.Background()
	w, err := store.CreateWait(ctx, newTestWait(t, agent, map[string]any{"json_field": "status", "equals": "success"}))
	require.NoError(t, err)

	fired, err := TickWaitsOnce(ctx, store, time.Now().UTC(), gatewayFetcherFor(gw.URL))
	require.NoError(t, err)
	require.Zero(t, fired)
	stored, err := store.GetWait(ctx, w.ID)
	require.NoError(t, err)
	require.True(t, stored.Enabled)
	require.Equal(t, domain.WaitStatusFailed, stored.LastCheckStatus)
	require.Equal(t, 1, stored.FailCount)
}

func TestWaitFetcherChoosesThePath(t *testing.T) {
	var calls atomic.Int32
	gw := waitGatewayStub(t, &calls, http.StatusOK, map[string]any{"status": 200, "bodyB64": ""})
	// The wait URL is on loopback, which the control plane's own fetch
	// refuses, so a direct poll fails fast without the network.
	w := &domain.Wait{ID: "w1", AgentID: "a1", URL: "https://127.0.0.1:1/x"}

	// Off by default.
	require.False(t, testConfig().WaitForViaGateway)
	cfg := testConfig()
	cfg.ToolGatewayURL = gw.URL
	cfg.GatewayInternalToken = waitGWToken
	_, _, err := NewWaitFetcher(cfg)(context.Background(), w)
	require.Error(t, err)
	require.Zero(t, calls.Load())

	// On, but no internal token: stays in the control plane.
	cfg.WaitForViaGateway = true
	cfg.GatewayInternalToken = ""
	_, _, err = NewWaitFetcher(cfg)(context.Background(), w)
	require.Error(t, err)
	require.Zero(t, calls.Load())

	// A wait that still holds a bearer is polled the old way.
	cfg.GatewayInternalToken = waitGWToken
	withBearer := *w
	withBearer.Bearer = "tok"
	_, _, err = NewWaitFetcher(cfg)(context.Background(), &withBearer)
	require.Error(t, err)
	require.Zero(t, calls.Load())

	// Otherwise through the gateway.
	status, _, err := NewWaitFetcher(cfg)(context.Background(), w)
	require.NoError(t, err)
	require.Equal(t, 200, status)
	require.Equal(t, int32(1), calls.Load())
}
