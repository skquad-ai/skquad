package httpapi

// ADR-0033 step 2: web_search through the tool gateway keeps the
// runtime contract, and the control plane's own path keeps the query
// out of its logs.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
	"github.com/skquad-ai/skquad/control-plane/internal/storage"
	"github.com/skquad-ai/skquad/shared/search"
)

// searchViaGatewayHandler is a control plane with web_search on and
// granted, forwarding to gw. The local provider must never be called.
func searchViaGatewayHandler(t *testing.T, gwURL string, viaGateway bool) (http.Handler, string, string, *stubSearchProvider) {
	t.Helper()
	cfg := testConfig()
	cfg.ToolGatewayURL = gwURL
	cfg.WebSearchViaGateway = viaGateway
	fw := &fakeCRWriter{}
	local := &stubSearchProvider{results: []search.Result{{Title: "local", URL: "https://local", Snippet: "s"}}}
	handler := newServer(cfg, storage.NewMemoryStore(), serverDeps{crWriter: fw, searchProviders: map[string]search.Provider{"duckduckgo": local}})
	agentID, token := agentWithCredential(t, handler, fw, "Search GW Squad", "Search Agent")
	grantBuiltins(t, handler, agentID, domain.BuiltinToolWebSearch)
	doJSON(t, handler, http.MethodPatch, pathAdminTools+"/web_search", map[string]any{"enabled": true}, http.StatusOK, &builtinToolAdminView{})
	return handler, agentID, token, local
}

func searchGatewayStub(t *testing.T, calls *atomic.Int32, status int, body any) *httptest.Server {
	t.Helper()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, "/v1/web/search", r.URL.Path)
		require.NotEmpty(t, r.Header.Get("X-Skquad-Agent-ID"), "the agent id must pass through")
		require.NotEmpty(t, r.Header.Get("Authorization"), "the agent credential must pass through")
		var in map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		require.Equal(t, "languages", in["query"])
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(gw.Close)
	return gw
}

func TestWebSearchViaGatewayKeepsTheContract(t *testing.T) {
	var calls atomic.Int32
	gw := searchGatewayStub(t, &calls, http.StatusOK, map[string]any{
		"results": []search.Result{{Title: "Go", URL: "https://go.dev", Snippet: "lang"}},
	})
	handler, agentID, token, local := searchViaGatewayHandler(t, gw.URL, true)

	var resp map[string][]search.Result
	doAgentJSON(t, handler, agentID, token, http.MethodPost, pathWebSearch, map[string]any{"query": "languages"}, http.StatusOK, &resp)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, []search.Result{{Title: "Go", URL: "https://go.dev", Snippet: "lang"}}, resp["results"])
	require.Empty(t, local.lastQuery, "the control plane's own provider must not run")
}

func TestWebSearchViaGatewayIsOffByDefault(t *testing.T) {
	require.False(t, testConfig().WebSearchViaGateway)
	var calls atomic.Int32
	gw := searchGatewayStub(t, &calls, http.StatusOK, map[string]any{"results": []any{}})
	handler, agentID, token, local := searchViaGatewayHandler(t, gw.URL, false)
	var resp map[string][]search.Result
	doAgentJSON(t, handler, agentID, token, http.MethodPost, pathWebSearch, map[string]any{"query": "languages"}, http.StatusOK, &resp)
	require.Zero(t, calls.Load())
	require.Equal(t, "languages", local.lastQuery)
}

func TestWebSearchViaGatewayMapsRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		status   int
		body     map[string]string
		wantCode int
		wantErr  string
	}{
		"rate limited":         {http.StatusForbidden, map[string]string{"error": "denied", "message": "rate_limited"}, http.StatusTooManyRequests, "rate_limited"},
		"no grant":             {http.StatusForbidden, map[string]string{"error": "no_grant"}, http.StatusForbidden, "tool_not_granted"},
		"query too long":       {http.StatusBadRequest, map[string]string{"error": "bad_request"}, http.StatusBadRequest, "bad_request"},
		"provider unavailable": {http.StatusBadGateway, map[string]string{"error": "search_provider_unavailable"}, http.StatusBadGateway, "search_provider_unavailable"},
		"provider failed":      {http.StatusBadGateway, map[string]string{"error": "search_provider_error"}, http.StatusBadGateway, "search_provider_error"},
		"gateway error":        {http.StatusServiceUnavailable, map[string]string{"error": "gateway_disabled"}, http.StatusBadGateway, "search_provider_error"},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			gw := searchGatewayStub(t, &calls, tc.status, tc.body)
			handler, agentID, token, _ := searchViaGatewayHandler(t, gw.URL, true)
			var body map[string]map[string]string
			doAgentJSON(t, handler, agentID, token, http.MethodPost, pathWebSearch, map[string]any{"query": "languages"}, tc.wantCode, &body)
			require.Equal(t, tc.wantErr, body["error"]["code"])
		})
	}
}

func TestSearchErrorCauseDropsTheURL(t *testing.T) {
	err := &url.Error{Op: "Get", URL: "https://api.search.example/?q=very+private+question", Err: errors.New("context deadline exceeded")}
	got := searchErrorCause(err).Error()
	require.NotContains(t, got, "private")
	require.Contains(t, got, "context deadline exceeded")
}

func TestWebSearchQueryLimitIsTheSameOnBothPaths(t *testing.T) {
	long := strings.Repeat("a", maxSearchQueryBytes+1)
	for _, via := range []bool{false, true} {
		var calls atomic.Int32
		gw := searchGatewayStub(t, &calls, http.StatusOK, map[string]any{"results": []any{}})
		handler, agentID, token, local := searchViaGatewayHandler(t, gw.URL, via)
		var body map[string]map[string]string
		doAgentJSON(t, handler, agentID, token, http.MethodPost, pathWebSearch, map[string]any{"query": long}, http.StatusBadRequest, &body)
		require.Equal(t, "bad_request", body["error"]["code"])
		require.Zero(t, calls.Load())
		require.Empty(t, local.lastQuery)
	}
}
