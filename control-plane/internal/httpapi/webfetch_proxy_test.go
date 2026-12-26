package httpapi

// web_fetch's checks in the control plane: disabled-tool 403, credential
// requirement and request validation. The fetch itself (SSRF guard,
// size and redirect caps) is the tool gateway's and tested there.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

const pathWebFetch = "/api/v1/tools/web_fetch"

// enableWebFetch boots an agent and enables the tool with the given policy.
func enableWebFetch(t *testing.T, handler http.Handler, fw *fakeCRWriter, policy map[string]any) (string, string) {
	t.Helper()
	agentID, token := agentWithCredential(t, handler, fw, "wf-squad", "wf-agent")
	body := map[string]any{"enabled": true}
	if policy != nil {
		body["policy"] = policy
	}
	var view builtinToolAdminView
	doJSON(t, handler, http.MethodPatch, pathAdminTools+"/web_fetch", body, http.StatusOK, &view)
	// S-390: new agents do not hold web_fetch by default; grant it so these
	// tests exercise the fetch paths (TestWebFetchNotGrantedReturns403
	// covers the ungranted case).
	grantBuiltins(t, handler, agentID, "web_fetch")
	return agentID, token
}

func TestWebFetchDisabledReturns403(t *testing.T) {
	handler, fw := toolsHandler(t, nil)
	// Fresh store: web_fetch seeded disabled. Real agent credentials so the
	// request reaches the handler (unknown agents 404 at the middleware).
	agentID, token := agentWithCredential(t, handler, fw, "wf-off-squad", "wf-off-agent")
	var body map[string]map[string]string
	doAgentJSON(t, handler, agentID, token, http.MethodPost, pathWebFetch,
		map[string]any{"url": "https://example.com"}, http.StatusForbidden, &body)
	require.Equal(t, "tool_disabled", body["error"]["code"])
}

func TestWebFetchRequiresAgentCredential(t *testing.T) {
	handler, fw := toolsHandler(t, nil)
	_, _ = enableWebFetch(t, handler, fw, nil)
	rec := serve(handler, newAgentRequest("", "", http.MethodPost, pathWebFetch, map[string]any{"url": "https://example.com"}))
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestWebFetchValidation(t *testing.T) {
	handler, fw := toolsHandler(t, nil)
	agentID, token := enableWebFetch(t, handler, fw, nil)

	cases := []struct {
		name string
		body map[string]any
	}{
		{"missing url", map[string]any{}},
		{"empty url", map[string]any{"url": "   "}},
		{"ftp scheme", map[string]any{"url": "ftp://example.com/x"}},
		{"no host", map[string]any{"url": "http:///path"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serve(handler, newAgentRequest(agentID, token, http.MethodPost, pathWebFetch, tc.body))
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		})
	}
}
