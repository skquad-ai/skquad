package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/shared/search"
	"github.com/skquad-ai/skquad/tool-gateway/internal/auth"
	"github.com/skquad-ai/skquad/tool-gateway/internal/drivers"
	"github.com/skquad-ai/skquad/tool-gateway/internal/policy"
)

// fakeProvider records its calls and returns canned results.
type fakeProvider struct {
	results        []search.Result
	err            error
	calls          int
	query          string
	max            int
	ctxHasDeadline bool
}

func (f *fakeProvider) Search(ctx context.Context, query string, maxResults int) ([]search.Result, error) {
	f.calls++
	f.query, f.max = query, maxResults
	_, f.ctxHasDeadline = ctx.Deadline()
	return f.results, f.err
}

func request(config, payload string) *drivers.Request {
	return &drivers.Request{
		Agent:     &auth.AgentPrincipal{AgentID: "agent-1"},
		Resource:  "system-search",
		Operation: "search",
		Payload:   []byte(payload),
		Grant:     &policy.Grant{ResourceID: "system-search", ResourceType: "search", Config: json.RawMessage(config)},
	}
}

func TestEffectivePolicyDefaultsAndCaps(t *testing.T) {
	p, err := EffectivePolicy(nil)
	require.NoError(t, err)
	require.Equal(t, &Policy{Provider: DefaultProvider, Timeout: DefaultTimeout, MaxResults: DefaultMaxResults}, p)

	p, err = EffectivePolicy(json.RawMessage(`{"provider":"brave","timeout_seconds":5,"max_results":50,"rate_per_min":7}`))
	require.NoError(t, err)
	require.Equal(t, &Policy{Provider: "brave", Timeout: 5 * time.Second, MaxResults: MaxResultsCap, RatePerMin: 7}, p)

	_, err = EffectivePolicy(json.RawMessage(`not json`))
	require.Error(t, err)
}

func TestHandleSearchesWithPolicyAndAuditsMetadataOnly(t *testing.T) {
	fp := &fakeProvider{results: []search.Result{{Title: "a", URL: "https://a.example", Snippet: "s"}}}
	d := NewWithProviders(map[string]search.Provider{"duckduckgo": fp})

	const query = "secret project codename"
	resp, err := d.Handle(context.Background(), request(`{"max_results":3}`, `{"query":"  `+query+`  "}`))
	require.NoError(t, err)
	require.Equal(t, 1, fp.calls)
	require.Equal(t, query, fp.query, "query is trimmed")
	require.Equal(t, 3, fp.max, "result cap from the grant config")
	require.True(t, fp.ctxHasDeadline, "the provider runs under the policy timeout")
	require.Equal(t, Response{Results: fp.results}, resp.Body)

	require.NotContains(t, resp.AuditDetail, "secret", "the audit never holds the query text")
	var detail auditDetail
	require.NoError(t, json.Unmarshal([]byte(resp.AuditDetail), &detail))
	sum := sha256.Sum256([]byte(query))
	require.Equal(t, auditDetail{
		Provider: "duckduckgo", QueryBytes: len(query), QuerySHA256: hex.EncodeToString(sum[:]), ResultCount: 1,
	}, detail)
}

func TestHandleRequestMaxResultsWinsAndNilResultsBecomeEmpty(t *testing.T) {
	fp := &fakeProvider{}
	d := NewWithProviders(map[string]search.Provider{"duckduckgo": fp})
	resp, err := d.Handle(context.Background(), request(`{}`, `{"query":"q","maxResults":5}`))
	require.NoError(t, err)
	require.Equal(t, 5, fp.max)
	require.Equal(t, Response{Results: []search.Result{}}, resp.Body)
}

func TestHandleRejectsBadRequests(t *testing.T) {
	fp := &fakeProvider{}
	d := NewWithProviders(map[string]search.Provider{"duckduckgo": fp})
	for name, payload := range map[string]string{
		"not json":     `{`,
		"empty query":  `{"query":"   "}`,
		"too long":     `{"query":"` + strings.Repeat("x", maxQueryBytes+1) + `"}`,
		"negative max": `{"query":"q","maxResults":-1}`,
		"max over cap": `{"query":"q","maxResults":21}`,
	} {
		_, err := d.Handle(context.Background(), request(`{}`, payload))
		require.Error(t, err, name)
		require.True(t, strings.HasPrefix(err.Error(), "bad_request"), name)
	}
	require.Zero(t, fp.calls)
}

func TestHandleDeniesWithoutGrantOrWithBadPolicy(t *testing.T) {
	d := NewWithProviders(map[string]search.Provider{"duckduckgo": &fakeProvider{}})
	req := request(`{}`, `{"query":"q"}`)
	req.Grant = nil
	_, err := d.Handle(context.Background(), req)
	require.ErrorIs(t, err, drivers.Denied("no_grant"))

	_, err = d.Handle(context.Background(), request(`[1]`, `{"query":"q"}`))
	require.ErrorIs(t, err, drivers.Denied("invalid_policy"))
}

func TestHandleProviderWithoutKeyIsUnavailable(t *testing.T) {
	d := New(Keys{}) // no Brave key
	_, err := d.Handle(context.Background(), request(`{"provider":"brave"}`, `{"query":"q"}`))
	require.ErrorIs(t, err, ErrProviderUnavailable)
}

func TestHandleRateLimitsPerAgent(t *testing.T) {
	fp := &fakeProvider{}
	d := NewWithProviders(map[string]search.Provider{"duckduckgo": fp})
	cfg := `{"rate_per_min":2}`
	for range 2 {
		_, err := d.Handle(context.Background(), request(cfg, `{"query":"q"}`))
		require.NoError(t, err)
	}
	_, err := d.Handle(context.Background(), request(cfg, `{"query":"q"}`))
	require.ErrorIs(t, err, drivers.Denied("rate_limited"))
	require.Equal(t, 2, fp.calls)

	other := request(cfg, `{"query":"q"}`)
	other.Agent = &auth.AgentPrincipal{AgentID: "agent-2"}
	_, err = d.Handle(context.Background(), other)
	require.NoError(t, err, "another agent has its own budget")
}

func TestHandleProviderErrorIsWrapped(t *testing.T) {
	d := NewWithProviders(map[string]search.Provider{"duckduckgo": &fakeProvider{err: errors.New("boom")}})
	_, err := d.Handle(context.Background(), request(`{}`, `{"query":"q"}`))
	require.ErrorContains(t, err, "search failed")
	require.NotErrorIs(t, err, drivers.ErrDenied)
}
