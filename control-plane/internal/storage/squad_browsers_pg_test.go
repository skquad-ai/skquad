package storage

// S-507: SetSquadBrowsers and UpdateSquad keeping the stored browsers
// object (and the egress next to it), against Postgres.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

func TestPostgresSquadBrowsers(t *testing.T) {
	store := postgresTestStore(t)
	f := newPGFixture(t, store)
	ctx := context.Background()

	f.squad.OperatingModel = json.RawMessage(`{"board":{"columns":[]}}`)
	if _, err := store.UpdateSquad(ctx, f.squad); err != nil {
		t.Fatalf("update squad: %v", err)
	}
	egress := domain.SquadEgress{Hosts: []string{"pypi.org"}, Allow: []domain.EgressGrant{}}
	if _, err := store.SetSquadEgress(ctx, f.squad.ID, egress, domain.SquadEgressETag(domain.SquadEgress{})); err != nil {
		t.Fatalf("set egress: %v", err)
	}
	five := 5
	updated, err := store.SetSquadBrowsers(ctx, f.squad.ID, domain.SquadBrowsers{MaxAtOnce: &five})
	if err != nil {
		t.Fatalf("set browsers: %v", err)
	}
	model := operatingModelKeys(t, updated.OperatingModel)
	for _, key := range []string{"board", "egress", "browsers"} {
		if _, ok := model[key]; !ok {
			t.Fatalf("%s key missing: %s", key, updated.OperatingModel)
		}
	}

	// UpdateSquad keeps both stored objects, whether the body drops them
	// or sends its own.
	for _, body := range []string{
		`{"board":{"columns":[{"status":"todo"}]}}`,
		`{"browsers":{"max_at_once":10},"egress":{"hosts":["*"]}}`,
	} {
		f.squad.OperatingModel = json.RawMessage(body)
		after, err := store.UpdateSquad(ctx, f.squad)
		if err != nil {
			t.Fatalf("update squad: %v", err)
		}
		got, err := domain.SquadBrowsersFromOperatingModel(after.OperatingModel)
		if err != nil || got.MaxAtOnce == nil || *got.MaxAtOnce != 5 {
			t.Fatalf("body %s: browsers became %s", body, after.OperatingModel)
		}
		kept, err := domain.SquadEgressFromOperatingModel(after.OperatingModel)
		if err != nil || domain.SquadEgressETag(kept) != domain.SquadEgressETag(egress) {
			t.Fatalf("body %s: egress became %s", body, after.OperatingModel)
		}
	}

	// Clearing removes the key, and UpdateSquad then adds none.
	cleared, err := store.SetSquadBrowsers(ctx, f.squad.ID, domain.SquadBrowsers{})
	if err != nil {
		t.Fatalf("clear browsers: %v", err)
	}
	if _, ok := operatingModelKeys(t, cleared.OperatingModel)["browsers"]; ok {
		t.Fatalf("browsers key kept after clearing: %s", cleared.OperatingModel)
	}
	f.squad.OperatingModel = json.RawMessage(`{"browsers":{"max_at_once":2}}`)
	after, err := store.UpdateSquad(ctx, f.squad)
	if err != nil {
		t.Fatalf("update squad: %v", err)
	}
	if _, ok := operatingModelKeys(t, after.OperatingModel)["browsers"]; ok {
		t.Fatalf("UpdateSquad added browsers: %s", after.OperatingModel)
	}
}
