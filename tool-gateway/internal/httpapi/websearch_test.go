package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/shared/search"
	"github.com/skquad-ai/skquad/tool-gateway/internal/audit"
	"github.com/skquad-ai/skquad/tool-gateway/internal/auth"
	"github.com/skquad-ai/skquad/tool-gateway/internal/boundary"
	"github.com/skquad-ai/skquad/tool-gateway/internal/drivers"
	searchdriver "github.com/skquad-ai/skquad/tool-gateway/internal/drivers/search"
	webdriver "github.com/skquad-ai/skquad/tool-gateway/internal/drivers/web"
	"github.com/skquad-ai/skquad/tool-gateway/internal/policy"
)

// setGrants gives the agent a snapshot with exactly these grants.
func (st *cpStub) setGrants(agent, credHash string, grants ...policy.Grant) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.snapshots[agent] = policy.Snapshot{AgentID: agent, CredentialHash: credHash, Grants: grants}
}

type stubProvider struct {
	results []search.Result
	err     error
}

func (p stubProvider) Search(context.Context, string, int) ([]search.Result, error) {
	return p.results, p.err
}

var (
	searchGrant = policy.Grant{ResourceID: "system-search", ResourceType: "search", Config: json.RawMessage(`{"provider":"duckduckgo"}`)}
	webGrant    = policy.Grant{ResourceID: "system-web", ResourceType: "web", Config: json.RawMessage(`{}`)}
)

func newSearchTestServer(t *testing.T, st *cpStub, provider search.Provider) (*Server, *bytes.Buffer) {
	t.Helper()
	pc := policy.NewClient(st.srv.URL, time.Hour, 2*time.Second)
	auditBuf := &bytes.Buffer{}
	enabled := &atomic.Bool{}
	enabled.Store(true)
	srv := New(Deps{
		Policy:       pc,
		PolicyClient: pc,
		Boundary:     boundary.StaticVerifier{},
		Audit:        audit.NewStdoutEmitter(auditBuf),
		Enabled:      enabled,
		Drivers: map[string]drivers.Driver{
			"search": searchdriver.NewWithProviders(map[string]search.Provider{"duckduckgo": provider}),
			"web":    webdriver.New(),
		},
	})
	return srv, auditBuf
}

func doAgentPost(h http.Handler, path, agentID, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("X-Skquad-Agent-ID", agentID)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWebSearchRouteHappyPath(t *testing.T) {
	st := newCPStub(t)
	st.setGrants("agent-1", auth.HashCredential(testToken), searchGrant)
	want := []search.Result{{Title: "T", URL: "https://r.example", Snippet: "S"}}
	srv, auditBuf := newSearchTestServer(t, st, stubProvider{results: want})

	rec := doAgentPost(srv, "/v1/web/search", "agent-1", testToken, `{"query":"private words","maxResults":2}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		Results []search.Result `json:"results"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Equal(t, want, out.Results)

	ev := lastAuditEvent(t, auditBuf)
	require.Equal(t, audit.DecisionAllow, ev.Decision)
	require.Equal(t, "system-search", ev.Resource)
	require.Equal(t, "search", ev.Operation)
	require.Equal(t, "agent-1", ev.AgentID)
	require.Contains(t, ev.Detail, `"query_sha256"`)
	require.Contains(t, ev.Detail, `"result_count":1`)
	require.NotContains(t, auditBuf.String(), "private words", "the gateway audit never holds the query text")
}

func TestWebSearchAndWebFetchGrantsStayApart(t *testing.T) {
	st := newCPStub(t)
	st.setGrants("search-only", auth.HashCredential(testToken), searchGrant)
	st.setGrants("web-only", auth.HashCredential(testToken), webGrant)
	srv, auditBuf := newSearchTestServer(t, st, stubProvider{})

	rec := doAgentPost(srv, "/v1/web/fetch", "search-only", testToken, `{"url":"https://example.com"}`)
	require.Equal(t, http.StatusForbidden, rec.Code, "a search grant never opens web_fetch")
	require.Equal(t, "no_web_grant", lastAuditEvent(t, auditBuf).Detail)

	rec = doAgentPost(srv, "/v1/web/search", "web-only", testToken, `{"query":"q"}`)
	require.Equal(t, http.StatusForbidden, rec.Code, "a web grant never opens web_search")
	ev := lastAuditEvent(t, auditBuf)
	require.Equal(t, "no_search_grant", ev.Detail)
	require.Equal(t, "search:none", ev.Resource)
}

func TestWebSearchProviderFailureKeepsQueryOutOfAudit(t *testing.T) {
	st := newCPStub(t)
	st.setGrants("agent-1", auth.HashCredential(testToken), searchGrant)
	// A provider error that carries the request URL, as net/http's do.
	leaky := &url.Error{Op: "Get", URL: "https://html.duckduckgo.com/html/?q=private+words", Err: errors.New("timeout")}
	srv, auditBuf := newSearchTestServer(t, st, stubProvider{err: leaky})

	rec := doAgentPost(srv, "/v1/web/search", "agent-1", testToken, `{"query":"private words"}`)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Contains(t, rec.Body.String(), "search_provider_error")
	require.Equal(t, "search_failed", lastAuditEvent(t, auditBuf).Detail)
	require.NotContains(t, auditBuf.String(), "private", "no query text in the audit, even on failure")
	require.NotContains(t, rec.Body.String(), "private")
}

func TestWebSearchProviderUnavailableAndBadRequest(t *testing.T) {
	st := newCPStub(t)
	st.setGrants("agent-1", auth.HashCredential(testToken),
		policy.Grant{ResourceID: "system-search", ResourceType: "search", Config: json.RawMessage(`{"provider":"brave"}`)})
	srv, auditBuf := newSearchTestServer(t, st, stubProvider{})

	rec := doAgentPost(srv, "/v1/web/search", "agent-1", testToken, `{"query":"q"}`)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Contains(t, rec.Body.String(), "search_provider_unavailable")
	require.Equal(t, "provider_unavailable", lastAuditEvent(t, auditBuf).Detail)

	rec = doAgentPost(srv, "/v1/web/search", "agent-1", testToken, `{"query":""}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestWebSearchNeedsAgentCredential(t *testing.T) {
	st := newCPStub(t)
	st.setGrants("agent-1", auth.HashCredential(testToken), searchGrant)
	srv, _ := newSearchTestServer(t, st, stubProvider{})
	rec := doAgentPost(srv, "/v1/web/search", "agent-1", "wrong-token", `{"query":"q"}`)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}
