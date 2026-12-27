package storage

// ADR-0033: migration 0094 removes the retired allowPrivateNetwork key
// from the stored web_fetch policy and leaves its other keys, and other
// tools' policies, as they were.

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestPostgresWebFetchPolicyMigrationDropsPrivateNetwork(t *testing.T) {
	baseDSN := os.Getenv("SKQUAD_TEST_DATABASE_URL")
	if baseDSN == "" {
		baseDSN = os.Getenv("DATABASE_URL")
	}
	if baseDSN == "" {
		t.Skip("SKQUAD_TEST_DATABASE_URL (or DATABASE_URL) is required for Postgres store tests")
	}
	dsn := createThrowawayDB(t, baseDSN)
	t.Cleanup(func() { dropThrowawayDB(baseDSN, dsn) })

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	store, err := NewPostgresStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	// The state an install that saved the old admin switch is in.
	set := func(name, policy string) {
		t.Helper()
		if _, err := store.pool.Exec(ctx, `UPDATE builtin_tools_config SET policy = $2::jsonb WHERE name = $1`, name, policy); err != nil {
			t.Fatal(err)
		}
	}
	set("web_fetch", `{"maxBytes": 262144, "timeoutSeconds": 30, "allowPrivateNetwork": false}`)
	set("web_search", `{"provider": "duckduckgo", "allowPrivateNetwork": true}`)

	if _, err := store.pool.Exec(ctx, migrationSQL(t, "0094_web_fetch_drop_private_network.sql")); err != nil {
		t.Fatalf("re-run 0094: %v", err)
	}

	policyOf := func(name string) map[string]any {
		t.Helper()
		var raw []byte
		if err := store.pool.QueryRow(ctx, `SELECT policy FROM builtin_tools_config WHERE name = $1`, name).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	web := policyOf("web_fetch")
	if _, has := web["allowPrivateNetwork"]; has {
		t.Fatalf("web_fetch policy still has allowPrivateNetwork: %v", web)
	}
	if web["maxBytes"] != float64(262144) || web["timeoutSeconds"] != float64(30) {
		t.Fatalf("web_fetch policy lost other keys: %v", web)
	}
	// Only web_fetch is touched.
	if search := policyOf("web_search"); search["allowPrivateNetwork"] != true {
		t.Fatalf("web_search policy changed: %v", search)
	}
	// A second run finds nothing to do.
	if _, err := store.pool.Exec(ctx, migrationSQL(t, "0094_web_fetch_drop_private_network.sql")); err != nil {
		t.Fatalf("re-run 0094 twice: %v", err)
	}
}
