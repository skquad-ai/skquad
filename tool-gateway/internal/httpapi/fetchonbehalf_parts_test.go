package httpapi

// The parts of handleFetchOnBehalf: the poll rate check and the choice of
// driver for the poll.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/tool-gateway/internal/auth"
	restdriver "github.com/skquad-ai/skquad/tool-gateway/internal/drivers/rest"
	webdriver "github.com/skquad-ai/skquad/tool-gateway/internal/drivers/web"
	"github.com/skquad-ai/skquad/tool-gateway/internal/policy"
)

func TestOnBehalfTarget(t *testing.T) {
	wait := waitGrantFor(10)
	rest := policy.Grant{ResourceID: "res-1", ResourceType: "rest"}
	principal := &auth.AgentPrincipal{AgentID: "agent-1", Snapshot: &policy.Snapshot{AgentID: "agent-1", Grants: []policy.Grant{wait, rest}}}

	grant, driver, payload := onBehalfTarget(principal, &wait, fetchOnBehalfRequest{URL: "https://example.com/s"})
	require.Same(t, &wait, grant, "without a resource the poll runs under the wait grant")
	require.Equal(t, "web", driver)
	require.Equal(t, webdriver.Request{URL: "https://example.com/s"}, payload)

	grant, driver, payload = onBehalfTarget(principal, &wait, fetchOnBehalfRequest{URL: "/status", ResourceID: "res-1"})
	require.NotNil(t, grant)
	require.Equal(t, "res-1", grant.ResourceID)
	require.Equal(t, "rest", driver)
	require.Equal(t, restdriver.Request{Method: http.MethodGet, Path: "/status"}, payload)

	grant, driver, _ = onBehalfTarget(principal, &wait, fetchOnBehalfRequest{URL: "/status", ResourceID: "res-2"})
	require.Nil(t, grant, "no grant to the named resource")
	require.Equal(t, "rest", driver)
}

func TestWaitPollAllowed(t *testing.T) {
	srv, _ := newWaitTestServer(t, newCPStub(t), nil)
	call := func(agent string, g policy.Grant) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c := srv.newCallAudit("wait", "wait_poll")
		ok := srv.waitPollAllowed(rec, c, agent, &g)
		require.Equal(t, rec.Code == http.StatusOK, ok, "refusals write a response, an allowed poll does not")
		return rec
	}

	require.Equal(t, http.StatusOK, call("agent-1", waitGrantFor(1)).Code)
	rec := call("agent-1", waitGrantFor(1))
	require.Equal(t, http.StatusTooManyRequests, rec.Code, "the second poll in the minute is over a rate of 1")
	require.Contains(t, rec.Body.String(), `"error":"rate_limited"`)
	require.Equal(t, http.StatusOK, call("agent-2", waitGrantFor(1)).Code, "the bucket is per agent")

	bad := waitGrantFor(1)
	bad.Config = json.RawMessage(`{"rate_per_min":"fast"}`)
	rec = call("agent-3", bad)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), "invalid_policy")
}
