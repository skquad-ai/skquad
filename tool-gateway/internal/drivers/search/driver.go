// Package search implements the gateway's governed `search` driver
// (ADR-0033 D2): the web_search built-in tool, moved from the control
// plane.
//
// Invariants enforced here:
//
//   - The provider, timeout and result cap come from the grant's config
//     (the control plane derives the system-search grant from the
//     web_search built-in grant and the tool's platform policy).
//   - The provider API keys live only in the gateway; the agent never
//     sees them.
//   - rate_per_min per (agent, resource) leaky bucket.
//   - The audit detail carries the provider, the query's length and its
//     SHA-256, and the result count, never the query text. The text is
//     already recorded once, in the tool-event record of the call. The
//     hash is a commitment, not privacy: a short query can be recovered
//     by hashing guesses.
package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/skquad-ai/skquad/shared/search"
	"github.com/skquad-ai/skquad/tool-gateway/internal/drivers"
	"github.com/skquad-ai/skquad/tool-gateway/internal/ratelimit"
)

const (
	// DefaultProvider is used when the grant names none.
	DefaultProvider = "duckduckgo"
	// DefaultTimeout and DefaultMaxResults mirror the control plane's
	// web_search defaults.
	DefaultTimeout    = 20 * time.Second
	DefaultMaxResults = 8
	// MaxResultsCap bounds any requested or configured result count.
	MaxResultsCap = 20
	// maxQueryBytes bounds the query sent to a provider.
	maxQueryBytes = 2048
)

// Keys are the provider API keys. A provider without a key is not
// available; DuckDuckGo needs none.
type Keys struct {
	Brave      string
	Perplexity string
}

// Policy is the effective search policy from the grant's config.
type Policy struct {
	Provider   string
	Timeout    time.Duration
	MaxResults int
	RatePerMin int
}

type configShape struct {
	Provider       string `json:"provider"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	MaxResults     int    `json:"max_results"`
	RatePerMin     int    `json:"rate_per_min"`
}

// EffectivePolicy reads the grant config. Missing fields take the
// defaults; a malformed config is an error (the caller denies).
func EffectivePolicy(configRaw json.RawMessage) (*Policy, error) {
	var cfg configShape
	if len(configRaw) > 0 {
		if err := json.Unmarshal(configRaw, &cfg); err != nil {
			return nil, fmt.Errorf("config: %w", err)
		}
	}
	p := &Policy{
		Provider:   strings.TrimSpace(cfg.Provider),
		Timeout:    DefaultTimeout,
		MaxResults: DefaultMaxResults,
		RatePerMin: cfg.RatePerMin,
	}
	if p.Provider == "" {
		p.Provider = DefaultProvider
	}
	if cfg.TimeoutSeconds > 0 {
		p.Timeout = time.Duration(cfg.TimeoutSeconds) * time.Second
	}
	if cfg.MaxResults > 0 {
		p.MaxResults = min(cfg.MaxResults, MaxResultsCap)
	}
	return p, nil
}

// Request is the driver's inbound payload, the same body the control
// plane's web_search endpoint takes.
type Request struct {
	Query      string `json:"query"`
	MaxResults int    `json:"maxResults"`
}

// Response is the control plane's web_search contract, so its facade can
// pass it through unchanged.
type Response struct {
	Results []search.Result `json:"results"`
}

// auditDetail is what the gateway audit records about one search.
type auditDetail struct {
	Provider    string `json:"provider"`
	QueryBytes  int    `json:"query_bytes"`
	QuerySHA256 string `json:"query_sha256"`
	ResultCount int    `json:"result_count"`
}

// Driver performs governed web searches.
type Driver struct {
	providers map[string]search.Provider
	limits    *ratelimit.Limiters
}

// New builds a search driver. DuckDuckGo is always available; Brave and
// Perplexity only with a key. The HTTP clients carry no timeout of their
// own: each search runs under the policy timeout.
func New(keys Keys) *Driver {
	providers := map[string]search.Provider{
		"duckduckgo": search.NewDuckDuckGo(&http.Client{}),
	}
	if k := strings.TrimSpace(keys.Brave); k != "" {
		providers["brave"] = search.NewBrave(&http.Client{}, k)
	}
	if k := strings.TrimSpace(keys.Perplexity); k != "" {
		providers["perplexity"] = search.NewPerplexity(&http.Client{}, k)
	}
	return NewWithProviders(providers)
}

// NewWithProviders builds a driver over the given providers (tests).
func NewWithProviders(providers map[string]search.Provider) *Driver {
	return &Driver{providers: providers, limits: ratelimit.New()}
}

// Name implements drivers.Driver.
func (d *Driver) Name() string { return "search" }

// ErrProviderUnavailable means the configured provider has no key here.
var ErrProviderUnavailable = errors.New("search provider unavailable")

// Handle implements drivers.Driver.
func (d *Driver) Handle(ctx context.Context, req *drivers.Request) (*drivers.Response, error) {
	if req.Grant == nil {
		return nil, drivers.Denied("no_grant")
	}
	var in Request
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return nil, fmt.Errorf("bad_request: %w", err)
	}
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return nil, fmt.Errorf("bad_request: query is required")
	}
	if len(query) > maxQueryBytes {
		return nil, fmt.Errorf("bad_request: query is too long")
	}
	if in.MaxResults < 0 || in.MaxResults > MaxResultsCap {
		return nil, fmt.Errorf("bad_request: maxResults must be between 1 and %d", MaxResultsCap)
	}
	pol, err := EffectivePolicy(req.Grant.Config)
	if err != nil {
		// A malformed policy must never widen reach: deny.
		return nil, drivers.Denied("invalid_policy")
	}
	provider, ok := d.providers[pol.Provider]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrProviderUnavailable, pol.Provider)
	}
	agentID := ""
	if req.Agent != nil {
		agentID = req.Agent.AgentID
	}
	if pol.RatePerMin > 0 && !d.limits.Allow(ratelimit.Key(agentID, req.Resource), pol.RatePerMin, time.Now()) {
		return nil, drivers.Denied("rate_limited")
	}
	maxResults := pol.MaxResults
	if in.MaxResults > 0 {
		maxResults = in.MaxResults
	}

	ctx, cancel := context.WithTimeout(ctx, pol.Timeout)
	defer cancel()
	results, err := provider.Search(ctx, query, maxResults)
	if err != nil {
		return nil, fmt.Errorf("search failed: %w", err)
	}
	if results == nil {
		results = []search.Result{}
	}
	return &drivers.Response{
		StatusCode:  http.StatusOK,
		Body:        Response{Results: results},
		AuditDetail: auditDetailFor(pol.Provider, query, len(results)),
	}, nil
}

// auditDetailFor is the JSON audit detail of one search.
func auditDetailFor(provider, query string, results int) string {
	sum := sha256.Sum256([]byte(query))
	out, err := json.Marshal(auditDetail{
		Provider:    provider,
		QueryBytes:  len(query),
		QuerySHA256: hex.EncodeToString(sum[:]),
		ResultCount: results,
	})
	if err != nil {
		return ""
	}
	return string(out)
}
