package storage

// Approval request expiry: ExpirePendingConfirmations,
// CloseConfirmationInboxMessages and CountPendingConfirmationsByAgent on
// the memory store and, with SKQUAD_TEST_DATABASE_URL, on Postgres.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

type expiryStore interface {
	ConfirmationStore
	CreateResource(ctx context.Context, r *domain.RegistryResource) (*domain.RegistryResource, error)
	CreateInboxMessage(ctx context.Context, msg *domain.InboxMessage) (*domain.InboxMessage, error)
	GetInboxMessage(ctx context.Context, id string) (*domain.InboxMessage, error)
	ListAudit(ctx context.Context, squadID string, limit int) ([]*domain.AuditEntry, error)
}

// runExpiryContract checks the expiry contract on one store. age moves a
// confirmation's created_at back by d.
func runExpiryContract(t *testing.T, store expiryStore, ownerID, agentID string, age func(id string, d time.Duration)) {
	t.Helper()
	ctx := context.Background()
	res, err := store.CreateResource(ctx, &domain.RegistryResource{
		Type: domain.ResGit, Name: fmt.Sprintf("expiry-git-%d", time.Now().UnixNano()), Status: domain.ResourceActive,
		RegisteredBy: ownerID, OwnerUserID: ownerID, Manifest: []byte(`{}`),
	})
	require.NoError(t, err)
	create := func(hash string, withInbox bool) (*domain.PendingConfirmation, string) {
		row, err := store.CreatePendingConfirmation(ctx, &domain.PendingConfirmation{
			ResourceID: res.ID, AgentID: agentID, Tool: "git_push#acme/api#refs/heads/main", ArgsHash: hash,
			State: domain.ConfirmationPending, RequestedBy: ownerID,
		})
		require.NoError(t, err)
		if !withInbox {
			return row, ""
		}
		msg, err := store.CreateInboxMessage(ctx, &domain.InboxMessage{
			UserID: ownerID, Kind: domain.InboxActionRequired, Message: "Confirmation required", Subject: "Approve?",
		})
		require.NoError(t, err)
		_, err = store.UpdateConfirmationState(ctx, row.ID, domain.ConfirmationPending, ConfirmationUpdate{
			State: domain.ConfirmationPending, InboxMessageID: &msg.ID,
		})
		require.NoError(t, err)
		return row, msg.ID
	}

	stale1, inbox1 := create(strings.Repeat("1", 64), true)
	stale2, _ := create(strings.Repeat("2", 64), false)
	fresh, inboxFresh := create(strings.Repeat("3", 64), true)
	decided, _ := create(strings.Repeat("4", 64), false)
	// Ages far beyond any other row in a shared test database, so the
	// cut-off below selects only this test's rows (the sweep is global).
	const ancient = 200 * 365 * 24 * time.Hour
	age(stale1.ID, ancient)
	age(stale2.ID, ancient-time.Hour)
	age(decided.ID, ancient)
	_, err = store.UpdateConfirmationState(ctx, decided.ID, domain.ConfirmationPending, ConfirmationUpdate{State: domain.ConfirmationDenied, DeniedReason: "no"})
	require.NoError(t, err)

	counts, err := store.CountPendingConfirmationsByAgent(ctx, []string{agentID, "99999999-9999-9999-9999-999999999999"})
	require.NoError(t, err)
	require.Equal(t, 3, counts[agentID])
	require.NotContains(t, counts, "99999999-9999-9999-9999-999999999999")

	cutoff := time.Now().Add(-ancient + 2*time.Hour)
	audit := func(c *domain.PendingConfirmation) *domain.AuditEntry {
		return &domain.AuditEntry{
			ActorType: "system", ActorID: "00000000-0000-0000-0000-000000000000", Action: "confirmation.expired",
			ResourceType: "tool_resource", ResourceID: c.ResourceID, Metadata: []byte(`{"confirmation_id":"` + c.ID + `"}`),
		}
	}

	// The limit closes the oldest first.
	first, err := store.ExpirePendingConfirmations(ctx, cutoff, 1, audit)
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Equal(t, stale1.ID, first[0].ID)
	require.Equal(t, domain.ConfirmationExpired, first[0].State)

	rest, err := store.ExpirePendingConfirmations(ctx, cutoff, 10, audit)
	require.NoError(t, err)
	require.Len(t, rest, 1)
	require.Equal(t, stale2.ID, rest[0].ID)

	again, err := store.ExpirePendingConfirmations(ctx, cutoff, 10, audit)
	require.NoError(t, err)
	require.Empty(t, again, "nothing left to close")

	// The stale request's inbox message is closed; the fresh one's is not.
	msg, err := store.GetInboxMessage(ctx, inbox1)
	require.NoError(t, err)
	require.NotNil(t, msg.ReadAt)
	msg, err = store.GetInboxMessage(ctx, inboxFresh)
	require.NoError(t, err)
	require.Nil(t, msg.ReadAt)

	// The fresh and the decided rows are untouched.
	got, err := store.GetPendingConfirmation(ctx, fresh.ID)
	require.NoError(t, err)
	require.Equal(t, domain.ConfirmationPending, got.State)
	got, err = store.GetPendingConfirmation(ctx, decided.ID)
	require.NoError(t, err)
	require.Equal(t, domain.ConfirmationDenied, got.State)

	// One audit row per expired request.
	entries, err := store.ListAudit(ctx, "", 1000)
	require.NoError(t, err)
	audited := map[string]bool{}
	for _, e := range entries {
		if e.Action == "confirmation.expired" && e.ResourceID == res.ID {
			for _, id := range []string{stale1.ID, stale2.ID} {
				if strings.Contains(string(e.Metadata), id) {
					audited[id] = true
				}
			}
		}
	}
	require.Len(t, audited, 2)

	counts, err = store.CountPendingConfirmationsByAgent(ctx, []string{agentID})
	require.NoError(t, err)
	require.Equal(t, 1, counts[agentID])

	// CloseConfirmationInboxMessages marks a message read and ignores
	// unknown ids.
	require.NoError(t, store.CloseConfirmationInboxMessages(ctx, []string{inboxFresh, "00000000-0000-0000-0000-00000000dead"}))
	msg, err = store.GetInboxMessage(ctx, inboxFresh)
	require.NoError(t, err)
	require.NotNil(t, msg.ReadAt)
	require.NoError(t, store.CloseConfirmationInboxMessages(ctx, nil))

	// The dedup path closes the inbox message of the row it expires.
	stale3, inbox3 := create(strings.Repeat("5", 64), true)
	_, outcome, err := store.CreateOrReusePendingConfirmation(ctx, &domain.PendingConfirmation{
		ResourceID: res.ID, AgentID: agentID, Tool: stale3.Tool, ArgsHash: stale3.ArgsHash, RequestedBy: ownerID,
	}, time.Now().Add(time.Hour), time.Now().Add(-time.Minute))
	require.NoError(t, err)
	require.Equal(t, ConfirmationCreated, outcome)
	msg, err = store.GetInboxMessage(ctx, inbox3)
	require.NoError(t, err)
	require.NotNil(t, msg.ReadAt, "the replaced request's inbox message is closed")
}

func TestMemoryExpirePendingConfirmations(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	owner, err := store.UpsertUser(ctx, &domain.User{Email: "expiry-owner@example.com", Name: "Owner"})
	require.NoError(t, err)
	runExpiryContract(t, store, owner.ID, "11111111-2222-3333-4444-555555555555", func(id string, d time.Duration) {
		store.mu.Lock()
		defer store.mu.Unlock()
		store.pendingConfirms[id].CreatedAt = store.pendingConfirms[id].CreatedAt.Add(-d)
	})
}

func TestPostgresExpirePendingConfirmations(t *testing.T) {
	store := postgresTestStore(t)
	f := newPGFixture(t, store)
	runExpiryContract(t, store, f.user.ID, f.agent.ID, func(id string, d time.Duration) {
		_, err := store.pool.Exec(context.Background(),
			`UPDATE pending_confirmations SET created_at = created_at - make_interval(secs => $2) WHERE id = $1`, id, d.Seconds())
		require.NoError(t, err)
	})
}
