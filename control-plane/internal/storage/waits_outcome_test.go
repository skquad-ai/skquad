package storage

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

// ADR-0033: a poll the tool gateway skipped for rate re-arms the wait
// and leaves its run of failures as it was, on both stores.
func TestSkipWaitCheckKeepsTheFailureCount(t *testing.T) {
	run := func(t *testing.T, store Store, agent *domain.Agent) {
		ctx := context.Background()
		now := time.Now().UTC().Truncate(time.Second)
		w, err := store.CreateWait(ctx, &domain.Wait{
			AgentID: agent.ID, SquadID: agent.SquadID, URL: "https://checks.example/s",
			IntervalSeconds: 600, Deadline: now.Add(time.Hour),
			DoneWhen: json.RawMessage(`{"contains":"ok"}`), Enabled: true, NextCheckAt: now,
			CreatedByType: "agent", CreatedByID: agent.ID,
		})
		if err != nil {
			t.Fatalf("create wait: %v", err)
		}
		if _, err := store.FailWaitCheck(ctx, w.ID, now, 5, "x"); err != nil {
			t.Fatalf("fail check: %v", err)
		}
		next := now.Add(10 * time.Minute)
		if err := store.SkipWaitCheck(ctx, w.ID, now.Add(time.Second), next); err != nil {
			t.Fatalf("skip check: %v", err)
		}
		got, err := store.GetWait(ctx, w.ID)
		if err != nil {
			t.Fatalf("get wait: %v", err)
		}
		if got.LastCheckStatus != domain.WaitStatusSkipped || got.FailCount != 1 || !got.Enabled || !got.NextCheckAt.Equal(next) {
			t.Fatalf("after skip: status=%q fail_count=%d enabled=%v next=%s, want skipped/1/true/%s",
				got.LastCheckStatus, got.FailCount, got.Enabled, got.NextCheckAt, next)
		}
		if err := store.DeleteWait(ctx, w.ID); err != nil {
			t.Fatalf("delete wait: %v", err)
		}
	}
	t.Run("memory", func(t *testing.T) {
		mem := NewMemoryStore()
		squad, err := mem.CreateSquad(context.Background(), &domain.Squad{Name: "s"})
		if err != nil {
			t.Fatal(err)
		}
		agent, err := mem.CreateAgent(context.Background(), &domain.Agent{SquadID: squad.ID, Name: "a", Status: domain.AgentIdle})
		if err != nil {
			t.Fatal(err)
		}
		run(t, mem, agent)
	})
	t.Run("postgres", func(t *testing.T) {
		store := postgresTestStore(t)
		f := newPGFixture(t, store)
		run(t, store, f.agent)
	})
}

// FailWaitCheck counts each failure and disables the wait at the limit,
// on both stores. (The Postgres query once numbered its parameters
// wrongly and failed on every call.)
func TestFailWaitCheckDisablesAtTheLimit(t *testing.T) {
	run := func(t *testing.T, store Store, agent *domain.Agent) {
		ctx := context.Background()
		now := time.Now().UTC().Truncate(time.Second)
		w, err := store.CreateWait(ctx, &domain.Wait{
			AgentID: agent.ID, SquadID: agent.SquadID, URL: "https://checks.example/f",
			IntervalSeconds: 600, Deadline: now.Add(time.Hour),
			DoneWhen: json.RawMessage(`{"contains":"ok"}`), Enabled: true, NextCheckAt: now,
			CreatedByType: "agent", CreatedByID: agent.ID,
		})
		if err != nil {
			t.Fatalf("create wait: %v", err)
		}
		for i := 1; i <= 3; i++ {
			disabled, err := store.FailWaitCheck(ctx, w.ID, now, 3, "gave up")
			if err != nil {
				t.Fatalf("fail check %d: %v", i, err)
			}
			if disabled != (i == 3) {
				t.Fatalf("failure %d reported disabled=%v; only the third disables", i, disabled)
			}
			got, err := store.GetWait(ctx, w.ID)
			if err != nil {
				t.Fatalf("get wait: %v", err)
			}
			wantEnabled := i < 3
			if got.FailCount != i || got.Enabled != wantEnabled || got.LastCheckStatus != domain.WaitStatusFailed {
				t.Fatalf("after %d failures: fail_count=%d enabled=%v status=%q", i, got.FailCount, got.Enabled, got.LastCheckStatus)
			}
			if !wantEnabled && got.DisabledReason != "gave up" {
				t.Fatalf("disabled_reason=%q, want %q", got.DisabledReason, "gave up")
			}
		}
		if again, err := store.FailWaitCheck(ctx, w.ID, now, 3, "gave up"); err != nil || again {
			t.Fatalf("a failure on a disabled wait: disabled=%v err=%v, want false/nil", again, err)
		}
		if err := store.DeleteWait(ctx, w.ID); err != nil {
			t.Fatalf("delete wait: %v", err)
		}
	}
	runOnBothStores(t, run)
}

// ADR-0033: resource_id round-trips, and a retired bearer is cleared.
func TestWaitResourceIDAndBearerClear(t *testing.T) {
	run := func(t *testing.T, store Store, agent *domain.Agent) {
		ctx := context.Background()
		now := time.Now().UTC().Truncate(time.Second)
		w, err := store.CreateWait(ctx, &domain.Wait{
			AgentID: agent.ID, SquadID: agent.SquadID, URL: "/repos/o/r/commits/abc/check-runs", ResourceID: "res-github",
			IntervalSeconds: 600, Deadline: now.Add(time.Hour),
			DoneWhen: json.RawMessage(`{"contains":"ok"}`), Enabled: true, NextCheckAt: now,
			CreatedByType: "agent", CreatedByID: agent.ID,
		})
		if err != nil {
			t.Fatalf("create wait: %v", err)
		}
		got, err := store.GetWait(ctx, w.ID)
		if err != nil || got.ResourceID != "res-github" || got.URL != "/repos/o/r/commits/abc/check-runs" {
			t.Fatalf("round trip: %+v err=%v", got, err)
		}
		if err := store.ClearWaitBearer(ctx, w.ID); err != nil {
			t.Fatalf("clear bearer: %v", err)
		}
		if got, err := store.GetWait(ctx, w.ID); err != nil || got.Bearer != "" {
			t.Fatalf("bearer after clear: %q err=%v", got.Bearer, err)
		}
		if err := store.DeleteWait(ctx, w.ID); err != nil {
			t.Fatalf("delete wait: %v", err)
		}
	}
	runOnBothStores(t, run)
}

func runOnBothStores(t *testing.T, run func(t *testing.T, store Store, agent *domain.Agent)) {
	t.Helper()
	t.Run("memory", func(t *testing.T) {
		mem := NewMemoryStore()
		squad, err := mem.CreateSquad(context.Background(), &domain.Squad{Name: "s"})
		if err != nil {
			t.Fatal(err)
		}
		agent, err := mem.CreateAgent(context.Background(), &domain.Agent{SquadID: squad.ID, Name: "a", Status: domain.AgentIdle})
		if err != nil {
			t.Fatal(err)
		}
		run(t, mem, agent)
	})
	t.Run("postgres", func(t *testing.T) {
		store := postgresTestStore(t)
		f := newPGFixture(t, store)
		run(t, store, f.agent)
	})
}
