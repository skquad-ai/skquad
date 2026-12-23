// Fetch on behalf of an agent's wait (ADR-0033 D3).
//
//	POST /internal/v1/web/fetch-on-behalf
//
// The control plane keeps the waits, their schedule and the wake path;
// only the outbound GET of each poll runs here, as the agent's call.
//
// Request, exactly these fields (anything else is refused, so the route
// can never carry a header, method, body or credential the control
// plane chose):
//
//	{
//	  "agent_id": "…",      // whose policy snapshot and grants apply
//	  "wait_id": "…",       // recorded in the audit
//	  "url": "…",           // absolute http(s) URL; with resource_id, a
//	                        // path under the resource's base_url
//	  "resource_id": "…"    // optional: an API resource the agent holds
//	                        // a rest grant to; its credential is added
//	}
//
// Response 200, for any upstream answer (the wait's condition decides
// what a status means):
//
//	{"status": 200, "bodyB64": "…", "truncated": false}
//
// Refusals, by what the control plane does with the wait:
//
//	403 no_grant               no wait grant (wait_for revoked or off), or
//	                           no grant to resource_id: disable the wait
//	403 confirmation_required  the resource needs owner approval per call,
//	                           which a scheduled poll cannot get: disable
//	429 rate_limited           skip this poll, retry at the next interval
//	                           (not a failure)
//	anything else              a failure: counts toward the failures in a
//	                           row that disable the wait
//
// Auth: the trusted-internal token, as /internal/mcp/enumerate. Agents
// never hold it. Every poll is audited as the agent's call with
// via=cp-on-behalf and the wait id, because the agent did not act at
// that time.
package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/skquad-ai/skquad/tool-gateway/internal/audit"
	"github.com/skquad-ai/skquad/tool-gateway/internal/auth"
	"github.com/skquad-ai/skquad/tool-gateway/internal/drivers"
	restdriver "github.com/skquad-ai/skquad/tool-gateway/internal/drivers/rest"
	webdriver "github.com/skquad-ai/skquad/tool-gateway/internal/drivers/web"
	"github.com/skquad-ai/skquad/tool-gateway/internal/policy"
	"github.com/skquad-ai/skquad/tool-gateway/internal/ratelimit"
)

// ViaCPOnBehalf marks the audit of a poll the control plane scheduled.
const ViaCPOnBehalf = "cp-on-behalf"

// maxOnBehalfIDLen bounds agent and wait ids (the control plane's are
// UUIDs).
const maxOnBehalfIDLen = 128

type fetchOnBehalfRequest struct {
	AgentID    string `json:"agent_id"`
	WaitID     string `json:"wait_id"`
	URL        string `json:"url"`
	ResourceID string `json:"resource_id,omitempty"`
}

type fetchOnBehalfResponse struct {
	Status    int    `json:"status"`
	BodyB64   string `json:"bodyB64"`
	Truncated bool   `json:"truncated"`
}

// validOnBehalfID accepts one short token with no separators or
// control characters.
func validOnBehalfID(id string) bool {
	if id == "" || len(id) > maxOnBehalfIDLen {
		return false
	}
	for _, r := range id {
		ok := r == '-' || r == '_' || r == '.' || r == ':' ||
			(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !ok {
			return false
		}
	}
	return true
}

func decodeFetchOnBehalf(body []byte) (fetchOnBehalfRequest, bool) {
	var in fetchOnBehalfRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() {
		return in, false
	}
	in.AgentID = strings.TrimSpace(in.AgentID)
	in.WaitID = strings.TrimSpace(in.WaitID)
	in.URL = strings.TrimSpace(in.URL)
	in.ResourceID = strings.TrimSpace(in.ResourceID)
	if !validOnBehalfID(in.AgentID) || !validOnBehalfID(in.WaitID) || in.URL == "" {
		return in, false
	}
	if in.ResourceID != "" && !validResourceID(in.ResourceID) {
		return in, false
	}
	return in, true
}

func (s *Server) handleFetchOnBehalf(w http.ResponseWriter, r *http.Request) {
	c := s.newCallAudit("wait", "wait_poll")
	c.via = ViaCPOnBehalf
	if !s.gatewayOpen(w, r, c.emit) {
		return
	}
	if !s.internalCaller(w, r, c.emit) {
		return
	}
	body, ok := s.readCappedBody(w, r, c.emit)
	if !ok {
		return
	}
	in, ok := decodeFetchOnBehalf(body)
	if !ok {
		c.emit(audit.DecisionDeny, http.StatusBadRequest, "bad_request")
		writeError(w, http.StatusBadRequest, "bad_request", "invalid fetch-on-behalf request")
		return
	}
	c.agentID, c.waitID = in.AgentID, in.WaitID

	principal := s.onBehalfPrincipal(w, r, c, in.AgentID)
	if principal == nil {
		return
	}
	waitGrant := findGrant(principal, "wait", "")
	if waitGrant == nil {
		c.emit(audit.DecisionDeny, http.StatusForbidden, "no_wait_grant")
		writeError(w, http.StatusForbidden, "no_grant", "agent has no wait grant")
		return
	}
	c.resource = waitGrant.ResourceID

	if !s.waitPollAllowed(w, c, in.AgentID, waitGrant) {
		return
	}

	grant, driverName, payload := onBehalfTarget(principal, waitGrant, in)
	if grant == nil {
		c.emit(audit.DecisionDeny, http.StatusForbidden, "no_rest_grant")
		writeError(w, http.StatusForbidden, "no_grant", "agent has no grant to this rest resource")
		return
	}
	if in.ResourceID != "" {
		c.resource = "rest:" + in.ResourceID
	}
	if required, _ := policy.ConfirmationRequirement(grant, driverOperation(driverName)); required {
		c.emit(audit.DecisionDeny, http.StatusForbidden, "confirmation_required")
		writeError(w, http.StatusForbidden, "confirmation_required", "this resource needs owner approval per call; a scheduled poll cannot get it")
		return
	}

	drv, ok := s.driverOrNotFound(w, c.emit, driverName)
	if !ok {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		c.emit(audit.DecisionError, http.StatusInternalServerError, "encode_failed")
		writeError(w, http.StatusInternalServerError, "internal", "could not build the poll")
		return
	}
	resp, err := drv.Handle(r.Context(), &drivers.Request{
		Agent: principal, Resource: grant.ResourceID, Operation: driverOperation(driverName),
		Payload: raw, Grant: grant,
	})
	if err != nil {
		s.writeOnBehalfFailure(w, err, c)
		return
	}
	out, ok := onBehalfResponse(resp.Body)
	if !ok {
		c.emit(audit.DecisionError, http.StatusBadGateway, "unexpected_driver_response")
		writeError(w, http.StatusBadGateway, "fetch_failed", msgOnBehalfFailed)
		return
	}
	s.writeDriverResponse(w, &drivers.Response{StatusCode: http.StatusOK, Body: out, AuditDetail: onBehalfAuditDetail(in, out)}, c, grant)
}

// waitPollAllowed counts the poll against the agent's system-wait bucket
// and writes the refusal when it is over. Every poll counts, through
// either driver. The rate is the web driver's effective one (the lowest
// across config, ceiling and constraints). The web driver keeps its own
// bucket for the same grant at that rate and sees a subset of these
// calls, so it never refuses one this check allowed. The rate is checked
// before the API resource's grant, so a wait that is about to be
// disabled may first be skipped for up to one interval.
func (s *Server) waitPollAllowed(w http.ResponseWriter, c *callAudit, agentID string, waitGrant *policy.Grant) bool {
	waitPol, err := webdriver.EffectivePolicy(waitGrant.Config, waitGrant.Ceiling, waitGrant.Constraints)
	if err != nil {
		c.emit(audit.DecisionDeny, http.StatusForbidden, "invalid_policy")
		writeError(w, http.StatusForbidden, "denied", "invalid_policy")
		return false
	}
	if !s.waitLimits.Allow(ratelimit.Key(agentID, waitGrant.ResourceID), waitPol.RatePerMin, time.Now()) {
		c.emit(audit.DecisionDeny, http.StatusTooManyRequests, "rate_limited")
		writeError(w, http.StatusTooManyRequests, "rate_limited", "wait polls are over the agent's rate")
		return false
	}
	return true
}

// onBehalfTarget picks the grant, driver and payload for the poll: the
// web driver under the wait grant, or a GET through the named API (rest)
// resource. The grant is nil when the agent has no grant to that
// resource.
func onBehalfTarget(principal *auth.AgentPrincipal, waitGrant *policy.Grant, in fetchOnBehalfRequest) (*policy.Grant, string, any) {
	if in.ResourceID == "" {
		return waitGrant, "web", webdriver.Request{URL: in.URL}
	}
	return findGrant(principal, "rest", in.ResourceID), "rest", restdriver.Request{Method: http.MethodGet, Path: in.URL}
}

const msgOnBehalfFailed = "poll failed (blocked by policy or unreachable target)"

// onBehalfPrincipal loads the agent's policy snapshot. There is no agent
// credential to check: the internal token already proved the caller is
// the control plane, which names the agent.
func (s *Server) onBehalfPrincipal(w http.ResponseWriter, r *http.Request, c *callAudit, agentID string) *auth.AgentPrincipal {
	snap, err := s.deps.Policy.Get(r.Context(), agentID)
	if err == nil && (snap == nil || snap.AgentID != agentID) {
		err = policy.ErrPolicyUnavailable
	}
	if err != nil {
		writeAuthFailure(w, err, c.emit, false)
		return nil
	}
	return &auth.AgentPrincipal{AgentID: agentID, Snapshot: snap}
}

// writeOnBehalfFailure maps a driver error. A driver's own rate limit
// (the rest resource's) is a skip like the wait bucket's; every other
// denial or upstream error is a failure of this poll.
func (s *Server) writeOnBehalfFailure(w http.ResponseWriter, err error, c *callAudit) {
	var denied *drivers.DeniedError
	if errors.As(err, &denied) && denied.Reason == "rate_limited" {
		c.emit(audit.DecisionDeny, http.StatusTooManyRequests, "rate_limited")
		writeError(w, http.StatusTooManyRequests, "rate_limited", "the resource's rate is used up")
		return
	}
	if writeDenial(w, err, c.emit, nil) {
		return
	}
	// Upstream errors can carry the URL; the audit gets a fixed detail
	// so the poll target stays where the wait is stored.
	writeDriverFailure(w, err, c.emit, driverFailure{
		badRequestMsg: "invalid poll target",
		failCode:      "fetch_failed",
		failMsg:       msgOnBehalfFailed,
		failDetail:    "fetch_failed",
	})
}

func driverOperation(driverName string) string {
	if driverName == "rest" {
		return "rest_call"
	}
	return "wait_poll"
}

// onBehalfResponse keeps the fields a wait's condition reads.
func onBehalfResponse(body any) (fetchOnBehalfResponse, bool) {
	switch b := body.(type) {
	case *webdriver.Response:
		return fetchOnBehalfResponse{Status: b.Status, BodyB64: b.BodyB64, Truncated: b.Truncated}, true
	case *restdriver.Response:
		return fetchOnBehalfResponse{Status: b.Status, BodyB64: b.BodyB64, Truncated: b.Truncated}, true
	}
	return fetchOnBehalfResponse{}, false
}

// onBehalfAuditDetail is the allow event's detail: the host polled (for
// an API resource, its path stays out too), the upstream status and the
// body size. Never the full URL: wait URLs can carry tokens in their
// path or query.
func onBehalfAuditDetail(in fetchOnBehalfRequest, out fetchOnBehalfResponse) string {
	d := struct {
		URLHost string `json:"url_host,omitempty"`
		Status  int    `json:"status"`
		Bytes   int    `json:"bytes"`
	}{Status: out.Status, Bytes: base64.StdEncoding.DecodedLen(len(out.BodyB64)) - strings.Count(out.BodyB64, "=")}
	if in.ResourceID == "" {
		if u, err := url.Parse(in.URL); err == nil {
			d.URLHost = u.Hostname()
		}
	}
	b, err := json.Marshal(d)
	if err != nil {
		return ""
	}
	return string(b)
}
