package controller

// S-507: a squad may set how many of its agents run a browser at once, in
// spec.operatingModel.browsers.max_at_once on its Squad resource (the
// control plane writes it from the squad's settings). Unset, or out of
// range, means the platform value (SKQUAD_BROWSER_MAX_PER_SQUAD). The
// value is both the per-squad browser cap and the room the squad quota
// keeps for browser pods (ADR-0030 D4).

import (
	"context"
	"encoding/json"

	"sigs.k8s.io/controller-runtime/pkg/client"

	skquadv1 "github.com/skquad-ai/skquad/operator/internal/api/v1"
)

// Bounds the control plane accepts (domain.MinSquadBrowsersAtOnce and
// MaxSquadBrowsersAtOnce); a value outside them falls back to the
// platform value instead of trusting it.
const (
	minSquadBrowsersAtOnce = 1
	maxSquadBrowsersAtOnce = 10
)

// squadBrowsersAtOnce returns the squad's browsers-at-once setting, or
// platform when the squad has none (0 = no cap).
func squadBrowsersAtOnce(squad *skquadv1.Squad, platform int) int {
	if squad == nil || len(squad.Spec.OperatingModel.Raw) == 0 {
		return platform
	}
	var model struct {
		Browsers struct {
			MaxAtOnce *int `json:"max_at_once"`
		} `json:"browsers"`
	}
	if json.Unmarshal(squad.Spec.OperatingModel.Raw, &model) != nil || model.Browsers.MaxAtOnce == nil {
		return platform
	}
	n := *model.Browsers.MaxAtOnce
	if n < minSquadBrowsersAtOnce || n > maxSquadBrowsersAtOnce {
		return platform
	}
	return n
}

// browserLimitForAgent is the browser cap of the agent's squad, read from
// the cached Squad list; the platform value when the Squad is not found.
func (r *AgentReconciler) browserLimitForAgent(ctx context.Context, agent *skquadv1.Agent) (int, error) {
	var squads skquadv1.SquadList
	if err := r.List(ctx, &squads, client.InNamespace(agent.Namespace)); err != nil {
		return 0, err
	}
	for i := range squads.Items {
		if squads.Items[i].Spec.SquadID == agent.Spec.SquadID {
			return squadBrowsersAtOnce(&squads.Items[i], r.Browser.MaxPerSquad), nil
		}
	}
	return r.Browser.MaxPerSquad, nil
}
