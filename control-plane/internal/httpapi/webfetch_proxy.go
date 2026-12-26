// web_fetch: POST /api/v1/tools/web_fetch, forwarded to the tool gateway.
//
// The agent pods cannot reach the internet themselves. The control plane
// checks the platform flag, the agent's grant and the URL's shape, then
// forwards the call to the gateway's /v1/web/fetch with the agent's
// credential headers, so the gateway authenticates the same agent and
// applies its web grant, SSRF guard, limits and audit (ADR-0033). The
// gateway's answer is re-emitted under the runtime's contract. Without a
// gateway the tool is unavailable (D5).

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
	"github.com/skquad-ai/skquad/control-plane/internal/storage"
)

const (
	defaultFetchTimeoutSeconds = 30
	defaultFetchMaxBytes       = 262144
	fetchMaxRedirects          = 3
	fetchUserAgent             = "skquad-webfetch/1.0"
	fetchBlockedMsg            = "fetch failed (blocked by network policy or unreachable target)"
)

// fetchPolicy is the validated read of the web_fetch policy row: how
// long the control plane waits for the gateway and how much it reads.
type fetchPolicy struct {
	timeoutSeconds int
	maxBytes       int
}

func webFetchPolicyOf(cfg *domain.BuiltinToolConfig) fetchPolicy {
	p := fetchPolicy{
		timeoutSeconds: defaultFetchTimeoutSeconds,
		maxBytes:       defaultFetchMaxBytes,
	}
	if len(cfg.Policy) == 0 {
		return p
	}
	var raw struct {
		TimeoutSeconds int `json:"timeoutSeconds"`
		MaxBytes       int `json:"maxBytes"`
	}
	if err := json.Unmarshal(cfg.Policy, &raw); err == nil {
		if raw.TimeoutSeconds > 0 {
			p.timeoutSeconds = raw.TimeoutSeconds
		}
		if raw.MaxBytes > 0 {
			p.maxBytes = raw.MaxBytes
		}
	}
	return p
}

// agentWebFetch — POST /api/v1/tools/web_fetch (agent-credential auth).
// Body: {"url": "https://example.com"}.
// Response: {"url","status","contentType","bodyB64","truncated"}.
func (s *Server) agentWebFetch(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetBuiltinTool(r.Context(), domain.BuiltinToolWebFetch)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		writeStorageError(w, err)
		return
	}
	if err != nil || cfg == nil || !cfg.Enabled {
		writeError(w, http.StatusForbidden, "tool_disabled", "web_fetch is disabled by platform policy")
		return
	}
	// S-390: the agent must hold the web_fetch built-in grant, checked
	// here as well as by the gateway's system-web grant. Checked after
	// the platform flag, as for web_search.
	held, err := s.store.AgentHoldsBuiltinGrant(r.Context(), currentAgent(r.Context()).Agent.ID, domain.BuiltinToolWebFetch)
	if err != nil {
		writeStorageError(w, err)
		return
	}
	if !held {
		writeError(w, http.StatusForbidden, "tool_not_granted", "web_fetch is not granted to this agent")
		return
	}
	if !gatewayToolReady(s.cfg, domain.BuiltinToolWebFetch) {
		writeToolNeedsGateway(w, domain.BuiltinToolWebFetch)
		return
	}

	var req struct {
		URL string `json:"url"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	target := strings.TrimSpace(req.URL)
	if target == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "url is required")
		return
	}
	if _, ok := validFetchURL(target); !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "url must be a valid http(s) URL")
		return
	}

	s.webFetchViaGateway(w, r, webFetchPolicyOf(cfg), target)
}

// validFetchURL parses and validates a web_fetch target URL.
func validFetchURL(target string) (*url.URL, bool) {
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, false
	}
	return parsed, true
}

// webFetchViaGateway forwards a validated web_fetch to the tool gateway
// (POST {gateway}/v1/web/fetch), passing through the agent's credential
// headers so the gateway authenticates the same agent and enforces the
// grant-side policy. The gateway's success body is re-emitted under the
// runtime's contract (url/status/contentType/bodyB64/truncated; any
// additive gateway fields are dropped). Any gateway failure surfaces as
// 502 fetch_failed.
func (s *Server) webFetchViaGateway(w http.ResponseWriter, r *http.Request, p fetchPolicy, target string) {
	principal := currentAgent(r.Context())
	body, err := json.Marshal(map[string]string{"url": target})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "failed to encode gateway request")
		return
	}
	gwURL := s.cfg.ToolGatewayURL + "/v1/web/fetch"

	// Gateway gets the fetch timeout plus slack for its own policy/authn
	// round-trips; the CP never waits longer than that.
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(p.timeoutSeconds+15)*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gwURL, bytes.NewReader(body))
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

	client := &http.Client{Timeout: time.Duration(p.timeoutSeconds+15) * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("web_fetch gateway error agent=%s url=%q: %v", principal.Agent.ID, target, err)
		writeError(w, http.StatusBadGateway, "fetch_failed", fetchBlockedMsg)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Every gateway failure (401/403/429/5xx) is a 502-class tool
		// error; the runtime treats tool errors uniformly.
		log.Printf("web_fetch gateway status=%d agent=%s url=%q", resp.StatusCode, principal.Agent.ID, target)
		writeError(w, http.StatusBadGateway, "fetch_failed", fetchBlockedMsg)
		return
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(p.maxBytes)*2+4096))
	if err != nil {
		log.Printf("web_fetch gateway read error agent=%s url=%q: %v", principal.Agent.ID, target, err)
		writeError(w, http.StatusBadGateway, "fetch_failed", "failed reading gateway response")
		return
	}
	var gw struct {
		URL         string `json:"url"`
		Status      int    `json:"status"`
		ContentType string `json:"contentType"`
		BodyB64     string `json:"bodyB64"`
		Truncated   bool   `json:"truncated"`
	}
	if err := json.Unmarshal(raw, &gw); err != nil || gw.BodyB64 == "" && gw.Status == 0 {
		log.Printf("web_fetch gateway bad response agent=%s url=%q: %v", principal.Agent.ID, target, err)
		writeError(w, http.StatusBadGateway, "fetch_failed", "malformed gateway response")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"url":         gw.URL,
		"status":      gw.Status,
		"contentType": gw.ContentType,
		"bodyB64":     gw.BodyB64,
		"truncated":   gw.Truncated,
	})
}
