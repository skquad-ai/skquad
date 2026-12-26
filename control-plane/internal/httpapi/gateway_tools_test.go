package httpapi

// ADR-0033 D5: web_fetch, web_search and wait_for run only through the
// tool gateway; without one they are unavailable everywhere they show.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/config"
	"github.com/skquad-ai/skquad/control-plane/internal/domain"
	"github.com/skquad-ai/skquad/control-plane/internal/storage"
	"github.com/skquad-ai/skquad/shared/search"
)

// fakeToolGateway answers the gateway's /v1/web/search with the given
// providers' "duckduckgo" entry, as the gateway's search driver would
// (no provider → 502 search_provider_unavailable; a provider error → 502
// search_provider_error). Other paths answer 502.
func fakeToolGateway(t *testing.T, providers map[string]search.Provider) string {
	t.Helper()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/web/search" {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "upstream_error"})
			return
		}
		var in struct {
			Query      string `json:"query"`
			MaxResults int    `json:"maxResults"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		provider, ok := providers["duckduckgo"]
		if !ok {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "search_provider_unavailable"})
			return
		}
		results, err := provider.Search(r.Context(), in.Query, in.MaxResults)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "search_provider_error"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	}))
	t.Cleanup(gw.Close)
	return gw.URL
}

func gatewaylessConfig() *config.Config {
	cfg := testConfig()
	cfg.ToolGatewayURL = ""
	return cfg
}

func TestGatewayToolReady(t *testing.T) {
	full := testConfig()
	full.ToolGatewayURL = "http://tool-gateway.invalid"
	noToken := testConfig()
	noToken.ToolGatewayURL = "http://tool-gateway.invalid"
	noToken.GatewayInternalToken = ""

	for _, tool := range gatewayOnlyTools {
		require.True(t, gatewayToolReady(full, tool), tool)
		require.False(t, gatewayToolReady(gatewaylessConfig(), tool), tool)
		require.False(t, gatewayToolReady(nil, tool), tool)
	}
	require.True(t, gatewayToolReady(noToken, domain.BuiltinToolWebFetch))
	require.True(t, gatewayToolReady(noToken, domain.BuiltinToolWebSearch))
	require.False(t, gatewayToolReady(noToken, domain.BuiltinToolWaitFor), "the polls need the internal token")
	require.True(t, gatewayToolReady(gatewaylessConfig(), domain.BuiltinToolExec), "other tools do not need the gateway")

	require.Empty(t, unavailableGatewayTools(full))
	require.Equal(t, []string{domain.BuiltinToolWaitFor}, unavailableGatewayTools(noToken))
	require.Equal(t, gatewayOnlyTools, unavailableGatewayTools(gatewaylessConfig()))
}

// Without a gateway the three tools are off in the agent's tool list
// (so the runtime does not offer them) and their endpoints answer 503.
func TestGatewaylessToolsAreUnavailable(t *testing.T) {
	fw := &fakeCRWriter{}
	handler := newServer(gatewaylessConfig(), storage.NewMemoryStore(), serverDeps{crWriter: fw})
	agentID, token := agentWithCredential(t, handler, fw, "No GW Squad", "No GW Agent")
	for _, tool := range gatewayOnlyTools {
		doJSON(t, handler, http.MethodPatch, pathAdminTools+"/"+tool, map[string]any{"enabled": true}, http.StatusOK, &builtinToolAdminView{})
	}
	grantBuiltins(t, handler, agentID, gatewayOnlyTools...)

	var mine struct {
		Tools []builtinToolAgentView `json:"tools"`
	}
	doAgentJSON(t, handler, agentID, token, http.MethodGet, pathMyTools, nil, http.StatusOK, &mine)
	enabled := map[string]bool{}
	for _, v := range mine.Tools {
		enabled[v.Name] = v.Enabled
	}
	for _, tool := range gatewayOnlyTools {
		require.False(t, enabled[tool], "%s must be off without a gateway", tool)
	}
	require.True(t, enabled[domain.BuiltinToolRead], "other tools are unaffected")

	for path, body := range map[string]map[string]any{
		pathWebFetch:  {"url": "https://example.com"},
		pathWebSearch: {"query": "q"},
		pathWaits:     waitBody(nil),
	} {
		var out map[string]map[string]string
		doAgentJSON(t, handler, agentID, token, http.MethodPost, path, body, http.StatusServiceUnavailable, &out)
		require.Equal(t, "tool_unavailable", out["error"]["code"], path)
	}
}

func TestDashboardHealthNamesToolsWithoutGateway(t *testing.T) {
	handler := newServer(gatewaylessConfig(), storage.NewMemoryStore(), serverDeps{})
	var payload DashboardHealthPayload
	doJSON(t, handler, http.MethodGet, "/api/v1/dashboard/health", nil, http.StatusOK, &payload)
	require.Equal(t, []DashboardCondition{{ID: conditionToolsNeedGateway, Status: "degraded", Tools: gatewayOnlyTools}}, payload.Conditions)

	cfg := testConfig()
	cfg.ToolGatewayURL = "http://tool-gateway.invalid"
	handler = newServer(cfg, storage.NewMemoryStore(), serverDeps{})
	payload = DashboardHealthPayload{}
	doJSON(t, handler, http.MethodGet, "/api/v1/dashboard/health", nil, http.StatusOK, &payload)
	require.NotNil(t, payload.Conditions)
	require.Empty(t, payload.Conditions)
}
