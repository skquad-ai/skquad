package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/tool-gateway/internal/audit"
	"github.com/skquad-ai/skquad/tool-gateway/internal/boundary"
	"github.com/skquad-ai/skquad/tool-gateway/internal/drivers"
	restdriver "github.com/skquad-ai/skquad/tool-gateway/internal/drivers/rest"
	webdriver "github.com/skquad-ai/skquad/tool-gateway/internal/drivers/web"
	"github.com/skquad-ai/skquad/tool-gateway/internal/policy"
)

const (
	onBehalfPath  = "/internal/v1/web/fetch-on-behalf"
	onBehalfToken = "internal-token-FAKE-wait" // #nosec G101 -- fake test value
)

// waitGrantFor is the derived system-wait grant. The test upstream is on
// loopback, so ceiling and constraints allow private addresses; the
// control plane's derived grant never does.
func waitGrantFor(rate int) policy.Grant {
	cfg, _ := json.Marshal(map[string]any{"max_bytes": 1 << 20, "timeout_seconds": 5, "rate_per_min": rate})
	return policy.Grant{
		ResourceID: "system-wait", ResourceType: "wait", Config: cfg,
		Ceiling:     json.RawMessage(`{"allow_private_network":true}`),
		Constraints: json.RawMessage(`{"allow_private_network":true}`),
	}
}

// stubRest records the request it is given and answers as the rest
// driver does.
type stubRest struct {
	calls atomic.Int32
	last  *drivers.Request
	err   error
}

func (d *stubRest) Name() string { return "rest" }

func (d *stubRest) Handle(_ context.Context, req *drivers.Request) (*drivers.Response, error) {
	d.calls.Add(1)
	d.last = req
	if d.err != nil {
		return nil, d.err
	}
	return &drivers.Response{StatusCode: http.StatusOK, Body: &restdriver.Response{
		Status: http.StatusOK, BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"state":"done"}`)),
	}}, nil
}

func newWaitTestServer(t *testing.T, st *cpStub, rest drivers.Driver) (*Server, *bytes.Buffer) {
	t.Helper()
	pc := policy.NewClient(st.srv.URL, time.Hour, 2*time.Second)
	auditBuf := &bytes.Buffer{}
	enabled := &atomic.Bool{}
	enabled.Store(true)
	drv := map[string]drivers.Driver{"web": webdriver.New()}
	if rest != nil {
		drv["rest"] = rest
	}
	return New(Deps{
		Policy: pc, PolicyClient: pc,
		Boundary:      boundary.StaticVerifier{},
		Audit:         audit.NewStdoutEmitter(auditBuf),
		Enabled:       enabled,
		InternalToken: onBehalfToken,
		Drivers:       drv,
	}), auditBuf
}

func postOnBehalf(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, onBehalfPath, strings.NewReader(body))
	if token != "" {
		req.Header.Set(InternalTokenHeader, token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func onBehalfBody(agent, wait, url, resource string) string {
	m := map[string]string{"agent_id": agent, "wait_id": wait, "url": url}
	if resource != "" {
		m["resource_id"] = resource
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func lastAudit(t *testing.T, buf *bytes.Buffer) audit.Event {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var ev audit.Event
	require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &ev))
	return ev
}

func TestFetchOnBehalfPollsAsTheAgent(t *testing.T) {
	var gotAuth atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization") + "|" + r.Header.Get(InternalTokenHeader))
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status":"pending"}`))
	}))
	t.Cleanup(up.Close)
	st := newCPStub(t)
	st.setGrants("agent-1", "", waitGrantFor(10))
	srv, auditBuf := newWaitTestServer(t, st, nil)

	rec := postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", up.URL+"/secret-path?q=1", ""))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out fetchOnBehalfResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Equal(t, http.StatusNotFound, out.Status, "any upstream status is data for the wait's condition")
	body, err := base64.StdEncoding.DecodeString(out.BodyB64)
	require.NoError(t, err)
	require.JSONEq(t, `{"status":"pending"}`, string(body))
	require.Equal(t, "|", gotAuth.Load(), "the upstream must get no credential")

	ev := lastAudit(t, auditBuf)
	require.Equal(t, audit.DecisionAllow, ev.Decision)
	require.Equal(t, "agent-1", ev.AgentID)
	require.Equal(t, ViaCPOnBehalf, ev.Via)
	require.Equal(t, "wait-1", ev.WaitID)
	require.Equal(t, "system-wait", ev.Resource)
	require.NotContains(t, auditBuf.String(), "secret-path", "the poll target stays out of the audit")
	var detail struct {
		URLHost string `json:"url_host"`
		Status  int    `json:"status"`
		Bytes   int    `json:"bytes"`
	}
	require.NoError(t, json.Unmarshal([]byte(ev.Detail), &detail))
	require.Equal(t, "127.0.0.1", detail.URLHost)
	require.Equal(t, http.StatusNotFound, detail.Status)
	require.Positive(t, detail.Bytes)
}

func TestFetchOnBehalfNeedsTheInternalToken(t *testing.T) {
	st := newCPStub(t)
	st.setGrants("agent-1", "", waitGrantFor(10))
	srv, _ := newWaitTestServer(t, st, nil)
	body := onBehalfBody("agent-1", "wait-1", "https://example.com/", "")

	require.Equal(t, http.StatusUnauthorized, postOnBehalf(srv, "", body).Code)
	require.Equal(t, http.StatusUnauthorized, postOnBehalf(srv, "wrong", body).Code)

	// An agent's own credential is not the internal token.
	req := httptest.NewRequest(http.MethodPost, onBehalfPath, strings.NewReader(body))
	req.Header.Set("X-Skquad-Agent-ID", "agent-1")
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	srv.deps.InternalToken = ""
	require.Equal(t, http.StatusServiceUnavailable, postOnBehalf(srv, onBehalfToken, body).Code)
}

func TestFetchOnBehalfAcceptsOnlyItsFields(t *testing.T) {
	st := newCPStub(t)
	st.setGrants("agent-1", "", waitGrantFor(10))
	srv, _ := newWaitTestServer(t, st, nil)
	for name, body := range map[string]string{
		"extra header field": `{"agent_id":"agent-1","wait_id":"w","url":"https://example.com/","headers":{"Authorization":"Bearer x"}}`,
		"extra method field": `{"agent_id":"agent-1","wait_id":"w","url":"https://example.com/","method":"POST"}`,
		"no wait id":         `{"agent_id":"agent-1","url":"https://example.com/"}`,
		"no url":             `{"agent_id":"agent-1","wait_id":"w"}`,
		"bad agent id":       `{"agent_id":"../x","wait_id":"w","url":"https://example.com/"}`,
		"bad resource id":    `{"agent_id":"agent-1","wait_id":"w","url":"/x","resource_id":"a/b"}`,
		"trailing data":      `{"agent_id":"agent-1","wait_id":"w","url":"https://example.com/"} {}`,
		"not json":           `nope`,
	} {
		rec := postOnBehalf(srv, onBehalfToken, body)
		require.Equal(t, http.StatusBadRequest, rec.Code, name)
	}
}

func TestFetchOnBehalfNeedsAWaitGrant(t *testing.T) {
	st := newCPStub(t)
	// web_fetch's grant does not open wait polls.
	st.setGrants("agent-1", "", webGrant)
	srv, auditBuf := newWaitTestServer(t, st, nil)
	rec := postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", "https://example.com/", ""))
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), `"error":"no_grant"`)
	ev := lastAudit(t, auditBuf)
	require.Equal(t, "no_wait_grant", ev.Detail)
	require.Equal(t, ViaCPOnBehalf, ev.Via)
	require.Equal(t, "wait-1", ev.WaitID)
}

func TestFetchOnBehalfRateLimitIsASkip(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(up.Close)
	st := newCPStub(t)
	rest := &stubRest{}
	st.setGrants("agent-1", "", waitGrantFor(1), policy.Grant{ResourceID: "res-1", ResourceType: "rest"})
	srv, auditBuf := newWaitTestServer(t, st, rest)

	require.Equal(t, http.StatusOK, postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", up.URL, "")).Code)
	// The bucket is per agent across both drivers: a poll of another
	// wait through an API resource is over the rate too.
	rec := postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-2", "/status", "res-1"))
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.Contains(t, rec.Body.String(), `"error":"rate_limited"`)
	require.Zero(t, rest.calls.Load())
	ev := lastAudit(t, auditBuf)
	require.Equal(t, "rate_limited", ev.Detail)
	require.Equal(t, "wait-2", ev.WaitID, "a skipped poll is visible in the audit")
}

func TestFetchOnBehalfThroughAnAPIResource(t *testing.T) {
	st := newCPStub(t)
	restGrant := policy.Grant{ResourceID: "res-1", ResourceType: "rest", Config: json.RawMessage(`{"base_url":"https://api.example.com"}`)}
	st.setGrants("agent-1", "", waitGrantFor(10), restGrant)
	rest := &stubRest{}
	srv, auditBuf := newWaitTestServer(t, st, rest)

	rec := postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", "/repos/o/r/commits/abc/check-runs", "res-1"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out fetchOnBehalfResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Equal(t, http.StatusOK, out.Status)

	require.Equal(t, int32(1), rest.calls.Load())
	require.Equal(t, "res-1", rest.last.Resource)
	require.Equal(t, "rest", rest.last.Grant.ResourceType, "the rest driver runs on the API resource's grant")
	var sent restdriver.Request
	require.NoError(t, json.Unmarshal(rest.last.Payload, &sent))
	require.Equal(t, restdriver.Request{Method: http.MethodGet, Path: "/repos/o/r/commits/abc/check-runs"}, sent,
		"only a GET of the path, with no headers or body")

	ev := lastAudit(t, auditBuf)
	require.Equal(t, "rest:res-1", ev.Resource)
	require.NotContains(t, ev.Detail, "check-runs", "an API resource's path stays out of the audit")
	require.Equal(t, ViaCPOnBehalf, ev.Via)
}

func TestFetchOnBehalfAPIResourceRefusals(t *testing.T) {
	st := newCPStub(t)
	gated := policy.Grant{ResourceID: "res-gated", ResourceType: "rest", Ceiling: json.RawMessage(`{"require_confirmation": true}`)}
	st.setGrants("agent-1", "", waitGrantFor(0), gated)
	rest := &stubRest{}
	srv, _ := newWaitTestServer(t, st, rest)

	// No grant to the named resource: the wait is to be disabled.
	rec := postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", "/x", "res-other"))
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), `"error":"no_grant"`)

	// A resource that needs owner approval per call cannot be polled.
	rec = postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", "/x", "res-gated"))
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), `"error":"confirmation_required"`)
	require.Zero(t, rest.calls.Load())

	// The resource's own rate limit is a skip too.
	st.setGrants("agent-1", "", waitGrantFor(0), policy.Grant{ResourceID: "res-1", ResourceType: "rest"})
	srv, _ = newWaitTestServer(t, st, &stubRest{err: drivers.Denied("rate_limited")})
	rec = postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", "/x", "res-1"))
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
}

func TestFetchOnBehalfFailuresKeepTheTargetOutOfTheAudit(t *testing.T) {
	st := newCPStub(t)
	derived := waitGrantFor(0)
	derived.Ceiling, derived.Constraints = nil, nil // as the control plane derives it
	st.setGrants("agent-1", "", derived)
	srv, _ := newWaitTestServer(t, st, nil)

	// Private addresses are refused for waits.
	rec := postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", "http://127.0.0.1:9/hidden-a", ""))
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), "ssrf_blocked")

	// An unreachable upstream is a failure of this poll.
	st.setGrants("agent-1", "", waitGrantFor(0))
	srv, auditBuf := newWaitTestServer(t, st, nil)
	rec = postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", "http://127.0.0.1:9/hidden-b", ""))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Contains(t, rec.Body.String(), `"error":"fetch_failed"`)
	require.Equal(t, "fetch_failed", lastAudit(t, auditBuf).Detail)
	require.NotContains(t, auditBuf.String(), "hidden-b")
}

func TestFetchOnBehalfRateIsTheTightestLayer(t *testing.T) {
	st := newCPStub(t)
	wait := waitGrantFor(10)
	wait.Ceiling = json.RawMessage(`{"allow_private_network":true,"rate_per_min":1}`)
	st.setGrants("agent-1", "", wait, policy.Grant{ResourceID: "res-1", ResourceType: "rest"})
	rest := &stubRest{}
	srv, _ := newWaitTestServer(t, st, rest)

	// Both polls go through the API resource, so only the handler's
	// bucket can refuse the second: it must use the ceiling's rate.
	require.Equal(t, http.StatusOK, postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-1", "/a", "res-1")).Code)
	rec := postOnBehalf(srv, onBehalfToken, onBehalfBody("agent-1", "wait-2", "/b", "res-1"))
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.Equal(t, int32(1), rest.calls.Load())
}
