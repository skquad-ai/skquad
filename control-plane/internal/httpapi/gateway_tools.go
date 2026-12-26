package httpapi

// ADR-0033 D5: web_fetch, web_search and wait_for reach the internet only
// through the tool gateway. The control plane has no fetch or search path
// of its own, so on an install without a gateway these tools are
// unavailable: the agent's tool list leaves them out, their endpoints
// answer 503 tool_unavailable, and platform health shows a degraded
// condition that names them.

import (
	"net/http"

	"github.com/skquad-ai/skquad/control-plane/internal/config"
	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

// gatewayOnlyTools are the built-in tools that run only through the tool
// gateway, in display order.
var gatewayOnlyTools = []string{domain.BuiltinToolWebFetch, domain.BuiltinToolWebSearch, domain.BuiltinToolWaitFor}

// gatewayToolReady reports whether a built-in tool that needs the tool
// gateway can run on this install. web_fetch and web_search are
// forwarded with the agent's own credential and need the gateway URL;
// the wait_for polls use the on-behalf route and also need the internal
// token. Any other tool is ready as far as the gateway goes.
func gatewayToolReady(cfg *config.Config, tool string) bool {
	switch tool {
	case domain.BuiltinToolWebFetch, domain.BuiltinToolWebSearch:
		return cfg != nil && cfg.ToolGatewayURL != ""
	case domain.BuiltinToolWaitFor:
		return cfg != nil && cfg.ToolGatewayURL != "" && cfg.GatewayInternalToken != ""
	}
	return true
}

// unavailableGatewayTools lists the gateway-only tools this install cannot
// run, in display order; empty when the gateway is fully configured.
func unavailableGatewayTools(cfg *config.Config) []string {
	var out []string
	for _, tool := range gatewayOnlyTools {
		if !gatewayToolReady(cfg, tool) {
			out = append(out, tool)
		}
	}
	return out
}

// writeToolNeedsGateway is the answer of a gateway-only tool's endpoint on
// an install without a (configured) tool gateway.
func writeToolNeedsGateway(w http.ResponseWriter, tool string) {
	writeError(w, http.StatusServiceUnavailable, "tool_unavailable",
		tool+" runs through the tool gateway, which this platform does not have configured")
}
