package httpapi

// ADR-0033: the grants behind web_search and the wait_for polls in the
// tool gateway. No grant row is stored. The policy snapshot derives them:
// an agent holds the system-search (system-wait) grant while it holds the
// web_search (wait_for) built-in grant, the platform flag of that tool is
// on, and the resource is active. So revoking the built-in grant or
// turning the tool off reaches the gateway within its policy TTL, with
// nothing to re-derive.

import (
	"context"
	"encoding/json"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
	"github.com/skquad-ai/skquad/control-plane/internal/storage"
)

// derivedGrantSources pairs each built-in tool with the system resource
// its grant follows.
var derivedGrantSources = []struct {
	tool       string
	resourceID string
}{
	{domain.BuiltinToolWebSearch, storage.SystemSearchResourceID},
	{domain.BuiltinToolWaitFor, storage.SystemWaitResourceID},
}

// derivedBuiltinGrants returns the agent's derived grants, in
// derivedGrantSources order.
func (s *Server) derivedBuiltinGrants(ctx context.Context, agentID string) ([]policyGrant, error) {
	var out []policyGrant
	for _, src := range derivedGrantSources {
		grant, err := s.derivedBuiltinGrant(ctx, agentID, src.tool, src.resourceID)
		if err != nil {
			return nil, err
		}
		if grant != nil {
			out = append(out, *grant)
		}
	}
	return out, nil
}

// derivedBuiltinGrant is one derived grant, or nil when the agent does
// not hold it. A missing flag row counts as off (fail closed), as for
// system-web.
func (s *Server) derivedBuiltinGrant(ctx context.Context, agentID, tool, resourceID string) (*policyGrant, error) {
	held, err := s.store.AgentHoldsBuiltinGrant(ctx, agentID, tool)
	if err != nil || !held {
		return nil, err
	}
	cfg, err := s.store.GetBuiltinTool(ctx, tool)
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if cfg == nil || !cfg.Enabled {
		return nil, nil
	}
	resource, err := s.store.GetResourceByID(ctx, resourceID)
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if resource.Status != domain.ResourceActive {
		return nil, nil
	}
	config := resource.EndpointConfig
	if tool == domain.BuiltinToolWebSearch {
		config = s.searchGrantConfig(resource.EndpointConfig, cfg)
	}
	return &policyGrant{
		ResourceID:   resource.ID,
		ResourceType: string(resource.Type),
		Config:       safeConfigJSON(config),
		RiskTier:     resource.RiskTier,
		EgressClass:  resource.EgressClass,
	}, nil
}

// searchGrantConfig is the system-search config the gateway's search
// driver reads: the resource's own fields (its rate limit) plus the
// provider, timeout and result cap from the web_search tool's policy,
// with the same defaults the control plane applies today.
func (s *Server) searchGrantConfig(base json.RawMessage, cfg *domain.BuiltinToolConfig) json.RawMessage {
	merged := map[string]any{}
	if len(base) > 0 {
		// A malformed seeded config leaves only the policy fields.
		_ = json.Unmarshal(base, &merged)
	}
	provider, timeout := s.webSearchPolicy(cfg)
	maxResults := defaultSearchMaxResults
	if policyMax := policyInt(cfg.Policy, "maxResults"); policyMax > 0 {
		maxResults = policyMax
	}
	// The tool policy uses camelCase (timeoutSeconds, maxResults); the
	// gateway's search driver reads these snake_case names.
	merged["provider"] = provider
	merged["timeout_seconds"] = int(timeout.Seconds())
	merged["max_results"] = maxResults
	out, err := json.Marshal(merged)
	if err != nil {
		return base
	}
	return out
}
