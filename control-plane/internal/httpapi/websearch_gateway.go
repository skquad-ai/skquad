// ADR-0033 step 2: web_search through the tool gateway.
//
// With SKQUAD_WEBSEARCH_VIA_GATEWAY on, a validated web_search is
// forwarded to POST {gateway}/v1/web/search with the agent's credential
// headers passed through, as web_fetch is. The gateway checks the
// agent's derived search grant, runs the provider and audits the call
// without the query text. The runtime contract is unchanged:
// {"results": [...]} or the same error codes as the control plane's own
// path.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/skquad-ai/skquad/shared/search"
)

// gatewaySearchSlack covers the gateway's policy lookup on top of the
// provider timeout.
const gatewaySearchSlack = 15 * time.Second

func (s *Server) webSearchViaGateway(w http.ResponseWriter, r *http.Request, query string, maxResults int, timeout time.Duration) {
	principal := currentAgent(r.Context())
	body, err := json.Marshal(map[string]any{"query": query, "maxResults": maxResults})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "failed to encode gateway request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout+gatewaySearchSlack)
	defer cancel()
	// #nosec G704 -- the target is the operator-configured tool-gateway
	// URL (SKQUAD_TOOL_GATEWAY_URL), not user input.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.ToolGatewayURL+"/v1/web/search", bytes.NewReader(body)) // #nosec G704
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "failed to build gateway request")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if v := r.Header.Get("X-Skquad-Agent-ID"); v != "" {
		req.Header.Set("X-Skquad-Agent-ID", v)
	}
	if v := r.Header.Get("Authorization"); v != "" {
		req.Header.Set("Authorization", v)
	}
	resp, err := (&http.Client{Timeout: timeout + gatewaySearchSlack}).Do(req) // #nosec G704 -- fixed gateway host only
	if err != nil {
		// The error carries the gateway URL, never the query (it is in
		// the body), but log only that the call failed.
		log.Printf("web_search gateway unreachable agent=%s", principal.Agent.ID)
		writeError(w, http.StatusBadGateway, "search_provider_error", "search provider request failed")
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadGateway, "search_provider_error", "search provider request failed")
		return
	}
	if resp.StatusCode != http.StatusOK {
		writeGatewaySearchError(w, principal.Agent.ID, resp.StatusCode, raw)
		return
	}
	var out struct {
		Results []search.Result `json:"results"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		log.Printf("web_search gateway bad response agent=%s", principal.Agent.ID)
		writeError(w, http.StatusBadGateway, "search_provider_error", "search provider request failed")
		return
	}
	if out.Results == nil {
		out.Results = []search.Result{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out.Results})
}

// writeGatewaySearchError maps a gateway refusal onto the control
// plane's web_search errors.
func writeGatewaySearchError(w http.ResponseWriter, agentID string, status int, raw []byte) {
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &e)
	log.Printf("web_search gateway status=%d error=%s agent=%s", status, e.Error, agentID)
	switch {
	case status == http.StatusBadRequest:
		writeError(w, http.StatusBadRequest, "bad_request", "invalid search request (the query may be too long)")
	case status == http.StatusForbidden && e.Error == "denied" && e.Message == "rate_limited":
		writeError(w, http.StatusTooManyRequests, "rate_limited", "web_search is over its rate for this agent; try again in a minute")
	case status == http.StatusForbidden && e.Error == "no_grant":
		writeError(w, http.StatusForbidden, "tool_not_granted", "web_search is not granted to this agent")
	case status == http.StatusBadGateway && e.Error == "search_provider_unavailable":
		writeError(w, http.StatusBadGateway, "search_provider_unavailable", "the configured search provider has no API key on the tool gateway")
	default:
		writeError(w, http.StatusBadGateway, "search_provider_error", "search provider request failed")
	}
}
