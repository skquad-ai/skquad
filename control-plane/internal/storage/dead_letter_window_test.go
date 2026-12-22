package storage

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

// Retries can move the final failure into a later window than creation.
// Seed the two timestamps independently so both stores see the same cases.
func exerciseDeadLetterWindow(t *testing.T, store Store, agentID string, insert func(time.Time, *time.Time) string) {
	t.Helper()
	since := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	until := since.Add(2 * time.Minute)
	before := since.Add(-2 * time.Minute)
	after := until.Add(time.Minute)

	old := insert(before, nil)
	lower := insert(before, &since)
	legacy := insert(since.Add(time.Minute), nil)
	retried := insert(before, &until)
	later := insert(since, &after)

	for _, tc := range []struct {
		name   string
		filter domain.DeadLetterFilter
		want   []string
	}{
		{"since", domain.DeadLetterFilter{Since: &since}, []string{later, retried, legacy, lower}},
		{"until", domain.DeadLetterFilter{Until: &until}, []string{retried, legacy, lower, old}},
		{"inclusive", domain.DeadLetterFilter{Since: &since, Until: &until}, []string{retried, legacy, lower}},
		{"newest before limit", domain.DeadLetterFilter{Limit: 2}, []string{later, retried}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.filter.AgentID = agentID
			got, err := store.ListDeadLetters(context.Background(), tc.filter)
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]string, len(got))
			for i, msg := range got {
				ids[i] = msg.ID
			}
			if !slices.Equal(ids, tc.want) {
				t.Fatalf("dead letters = %v, want %v", ids, tc.want)
			}
		})
	}
}

func TestMemoryDeadLetterWindow(t *testing.T) {
	t.Parallel()
	store := NewMemoryStore()
	agentID := uuid.NewString()
	exerciseDeadLetterWindow(t, store, agentID, func(created time.Time, failed *time.Time) string {
		msg := &domain.Message{ID: uuid.NewString(), ToAgentID: agentID, Status: domain.MessageDead, CreatedAt: created}
		if failed != nil {
			msg.DeliveredAt = *failed
		}
		store.messages[msg.ID] = msg
		return msg.ID
	})
}

func TestPostgresDeadLetterWindow(t *testing.T) {
	store := postgresTestStore(t)
	f := newPGFixture(t, store)
	exerciseDeadLetterWindow(t, store, f.agent.ID, func(created time.Time, failed *time.Time) string {
		t.Helper()
		var id string
		err := store.pool.QueryRow(context.Background(), `
			INSERT INTO messages (from_type, from_id, to_agent_id, squad_id, type, status, created_at, delivered_at)
			VALUES ('user', $1, $2, $3, 'ping', 'dead', $4, $5)
			RETURNING id::text`, f.user.ID, f.agent.ID, f.squad.ID, created, failed).Scan(&id)
		if err != nil {
			t.Fatalf("insert dead letter: %v", err)
		}
		return id
	})
}
