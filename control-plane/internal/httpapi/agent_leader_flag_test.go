package httpapi

// The agent and dashboard responses carry a computed leader flag from the
// squad's board policy (ADR-0016 D5), so the web app can badge leaders.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
	"github.com/skquad-ai/skquad/control-plane/internal/storage"
)

func TestAgentResponsesCarryLeaderFlag(t *testing.T) {
	t.Parallel()

	handler := New(testConfig(), storage.NewMemoryStore())
	var squad domain.Squad
	doJSON(t, handler, http.MethodPost, pathSquads, map[string]any{"name": "Leader Squad"}, http.StatusCreated, &squad)
	var lead, member domain.Agent
	doJSON(t, handler, http.MethodPost, pathSquadsPrefix+squad.ID+pathAgents, map[string]any{"name": "lead", "role": "planner"}, http.StatusCreated, &lead)
	doJSON(t, handler, http.MethodPost, pathSquadsPrefix+squad.ID+pathAgents, map[string]any{"name": "member", "role": "worker"}, http.StatusCreated, &member)

	leaders := func() map[string]bool {
		out := map[string]bool{}
		var list []domain.Agent
		doJSON(t, handler, http.MethodGet, pathSquadsPrefix+squad.ID+pathAgents, nil, http.StatusOK, &list)
		for _, a := range list {
			out["list:"+a.ID] = a.Leader
		}
		for _, id := range []string{lead.ID, member.ID} {
			var got domain.Agent
			doJSON(t, handler, http.MethodGet, "/api/v1/agents/"+id, nil, http.StatusOK, &got)
			out["get:"+id] = got.Leader
		}
		var dash DashboardPayload
		doJSON(t, handler, http.MethodGet, pathDashboard, nil, http.StatusOK, &dash)
		for _, sq := range dash.Squads {
			for _, a := range sq.Agents {
				out["dash:"+a.ID] = a.Leader
			}
		}
		return out
	}

	// No grants yet: nobody leads.
	for key, isLeader := range leaders() {
		require.False(t, isLeader, key)
	}

	// One capability is enough to lead; an all-false grant is not.
	doJSON(t, handler, http.MethodPut, pathSquadsPrefix+squad.ID+"/board-policy", map[string]any{
		"leader_grants": map[string]any{
			lead.ID:   map[string]bool{"can_prioritize": false, "can_assign_others": true},
			member.ID: map[string]bool{"can_prioritize": false, "can_assign_others": false},
		},
	}, http.StatusOK, &boardPolicyResp{})
	got := leaders()
	for _, view := range []string{"list:", "get:", "dash:"} {
		require.True(t, got[view+lead.ID], view+"lead")
		require.False(t, got[view+member.ID], view+"member")
	}
}
