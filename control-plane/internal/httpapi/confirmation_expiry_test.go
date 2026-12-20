package httpapi

// Approval request expiry: the sweep, the platform setting, closing the
// inbox message on expiry and on a decision, and pending_approvals on
// the agent and dashboard responses.

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
	"github.com/skquad-ai/skquad/control-plane/internal/storage"
)

// pendingRequestFixture creates one pending approval request for a new
// agent of Bob's on a resource Alice owns.
func pendingRequestFixture(t *testing.T, squadName string) (http.Handler, *storage.MemoryStore, domain.Agent, *domain.PendingConfirmation) {
	t.Helper()
	handler, store := confHarness(t)
	alice := userIDOf(t, handler, authAlice)
	res := createOwnedResource(t, handler, squadName+"-res", "high", alice)
	agent := createAgentOf(t, handler, authBob, squadName)
	grantAgentOn(t, store, agent.ID, res)
	checked := checkConfirmation(t, handler, res.ID, agent.ID, "write_object", confArgsHash)
	conf, err := store.GetPendingConfirmation(context.Background(), checked.ConfirmationID)
	require.NoError(t, err)
	require.NotEmpty(t, conf.InboxMessageID)
	return handler, store, agent, conf
}

func inboxRead(t *testing.T, store *storage.MemoryStore, id string) bool {
	t.Helper()
	msg, err := store.GetInboxMessage(context.Background(), id)
	require.NoError(t, err)
	return msg.ReadAt != nil
}

func agentPendingApprovals(t *testing.T, handler http.Handler, agentID string) int {
	t.Helper()
	var got domain.Agent
	doJSONAuth(t, handler, authBob, http.MethodGet, "/api/v1/agents/"+agentID, nil, http.StatusOK, &got)
	return got.PendingApprovals
}

func TestConfirmationExpirySweepClosesStaleRequest(t *testing.T) {
	t.Parallel()
	handler, store, agent, conf := pendingRequestFixture(t, "expiry-sweep")
	ctx := context.Background()

	// The agent reports one request waiting, on the agent, the squad
	// list and the dashboard.
	require.Equal(t, 1, agentPendingApprovals(t, handler, agent.ID))
	var list []domain.Agent
	doJSONAuth(t, handler, authBob, http.MethodGet, pathSquadsPrefix+agent.SquadID+pathAgents, nil, http.StatusOK, &list)
	require.Len(t, list, 1)
	require.Equal(t, 1, list[0].PendingApprovals)
	var dash DashboardPayload
	doJSONAuth(t, handler, authBob, http.MethodGet, "/api/v1/dashboard", nil, http.StatusOK, &dash)
	found := false
	for _, sq := range dash.Squads {
		for _, a := range sq.Agents {
			if a.ID == agent.ID {
				found = true
				require.Equal(t, 1, a.PendingApprovals)
			}
		}
	}
	require.True(t, found, "agent on the dashboard")

	// Younger than the default 48 hours: left alone.
	n, err := ExpireConfirmationsOnce(ctx, store, time.Now().UTC().Add(47*time.Hour))
	require.NoError(t, err)
	require.Zero(t, n)

	n, err = ExpireConfirmationsOnce(ctx, store, time.Now().UTC().Add(49*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, n)

	got, err := store.GetPendingConfirmation(ctx, conf.ID)
	require.NoError(t, err)
	require.Equal(t, domain.ConfirmationExpired, got.State)
	require.True(t, inboxRead(t, store, conf.InboxMessageID), "the inbox message is closed")
	require.Zero(t, agentPendingApprovals(t, handler, agent.ID))

	entries, err := store.ListAudit(ctx, "", 1000)
	require.NoError(t, err)
	audited := false
	for _, e := range entries {
		if e.Action == "confirmation.expired" && strings.Contains(string(e.Metadata), conf.ID) {
			audited = true
			require.Equal(t, "system", e.ActorType)
		}
	}
	require.True(t, audited, "confirmation.expired audit row")

	// An expired request is no longer answerable.
	doJSONAuth(t, handler, authAlice, http.MethodPost, "/api/v1/confirmations/"+conf.ID+"/approve-once", nil, http.StatusConflict, &map[string]any{})
}

func TestConfirmationExpiryFollowsPlatformSetting(t *testing.T) {
	t.Parallel()
	handler, store, _, conf := pendingRequestFixture(t, "expiry-setting")
	ctx := context.Background()

	var out map[string]any
	doJSONAuth(t, handler, authAdmin, http.MethodPut, "/api/v1/admin/settings", map[string]any{"approval_expiry_hours": 2}, http.StatusOK, &out)
	require.Equal(t, float64(2), out["approval_expiry_hours"])

	n, err := ExpireConfirmationsOnce(ctx, store, time.Now().UTC().Add(time.Hour))
	require.NoError(t, err)
	require.Zero(t, n)
	n, err = ExpireConfirmationsOnce(ctx, store, time.Now().UTC().Add(3*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got, err := store.GetPendingConfirmation(ctx, conf.ID)
	require.NoError(t, err)
	require.Equal(t, domain.ConfirmationExpired, got.State)
}

func TestConfirmationDecisionClosesInboxMessage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, path string
		body       any
	}{
		{"approve-once", "/approve-once", nil},
		{"approve-standing", "/approve-standing", nil},
		{"deny", "/deny", map[string]any{"reason": "no"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, store, _, conf := pendingRequestFixture(t, "decide-"+tc.name)
			require.False(t, inboxRead(t, store, conf.InboxMessageID))
			doJSONAuth(t, handler, authAlice, http.MethodPost, "/api/v1/confirmations/"+conf.ID+tc.path, tc.body, http.StatusOK, &map[string]any{})
			require.True(t, inboxRead(t, store, conf.InboxMessageID), "answered requests leave the unread list")
		})
	}
}

func TestAdminSettingsApprovalExpiry(t *testing.T) {
	t.Parallel()
	handler, store := newIdleSettingsFixture(t)
	var view adminSettingsView
	doJSONAuth(t, handler, authAdmin, http.MethodGet, "/api/v1/admin/settings", nil, http.StatusOK, &view)
	require.Equal(t, 48, view.ApprovalExpiryHours, "default")

	for _, bad := range []int{0, -1, 721} {
		doJSONAuth(t, handler, authAdmin, http.MethodPut, "/api/v1/admin/settings", map[string]any{"approval_expiry_hours": bad}, http.StatusBadRequest, &map[string]any{})
	}
	for _, ok := range []int{1, 720, 72} {
		doJSONAuth(t, handler, authAdmin, http.MethodPut, "/api/v1/admin/settings", map[string]any{"approval_expiry_hours": ok}, http.StatusOK, &map[string]any{})
	}
	raw, found, err := store.GetPlatformSetting(context.Background(), domain.PlatformSettingApprovalExpirySeconds)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "259200", raw, "stored in seconds")
	doJSONAuth(t, handler, authAdmin, http.MethodGet, "/api/v1/admin/settings", nil, http.StatusOK, &view)
	require.Equal(t, 72, view.ApprovalExpiryHours)

	doJSONAuth(t, handler, authAlice, http.MethodPut, "/api/v1/admin/settings", map[string]any{"approval_expiry_hours": 5}, http.StatusForbidden, &map[string]any{})
}

func TestConfirmationFreshSinceCappedByExpiry(t *testing.T) {
	t.Parallel()
	s, store, _, _, start := confServiceSetup(t)
	ctx := context.Background()
	require.Equal(t, start.Add(-confirmationPendingFresh), s.confirmationFreshSince(ctx, start), "default expiry is longer than the dedup window")
	require.NoError(t, store.SetPlatformSetting(ctx, domain.PlatformSettingApprovalExpirySeconds, "7200", ""))
	require.Equal(t, start.Add(-2*time.Hour), s.confirmationFreshSince(ctx, start), "a shorter expiry wins")
}

func TestResolveApprovalExpiry(t *testing.T) {
	t.Parallel()
	get := func(v string, found bool) func(context.Context, string) (string, bool, error) {
		return func(context.Context, string) (string, bool, error) { return v, found, nil }
	}
	ctx := context.Background()
	require.Equal(t, domain.DefaultApprovalExpiry, domain.ResolveApprovalExpiry(ctx, get("", false)))
	require.Equal(t, domain.DefaultApprovalExpiry, domain.ResolveApprovalExpiry(ctx, get("soon", true)))
	require.Equal(t, domain.DefaultApprovalExpiry, domain.ResolveApprovalExpiry(ctx, get("60", true)), "below the minimum")
	require.Equal(t, domain.DefaultApprovalExpiry, domain.ResolveApprovalExpiry(ctx, get("99999999", true)), "above the maximum")
	require.Equal(t, 3*time.Hour, domain.ResolveApprovalExpiry(ctx, get(" 10800 ", true)))
}
