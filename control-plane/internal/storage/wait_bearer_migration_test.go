package storage

// ADR-0033 D4: migration 0093 removes wait_for bearers from stored chat
// tool-call logs and task subagent threads, and leaves everything else as
// it was.

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

func TestPostgresWaitBearerMigrationCleansLogs(t *testing.T) {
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
	f := newPGFixture(t, store)

	const secret = "ghp_MIGRATION_FAKE_TOKEN" // #nosec G101 -- fake test value
	message := func(payload string) string {
		t.Helper()
		m, err := store.CreateMessage(ctx, &domain.Message{
			FromType: "user", FromID: f.user.ID, ToAgentID: f.agent.ID, SquadID: f.squad.ID,
			Type: domain.MessagePing, Payload: json.RawMessage(payload), MaxAttempts: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	// A reply whose log holds a wait_for call with a bearer, next to
	// another call; a reply whose subagent thread holds one as a string;
	// and a reply that only mentions both words in its text.
	topLevel := message(`{"message":"ok","tool_calls":[` +
		`{"name":"web_fetch","arguments":{"url":"https://a.example","bearer":"keep-not-wait"}},` +
		`{"name":"wait_for","arguments":{"action":"add","url":"https://ci.example","bearer":"` + secret + `"},"ok":true}]}`)
	nested := message(`{"message":"ok","tool_calls":[{"name":"spawn_subagent","arguments":{},"subagent":{"thread":[` +
		`{"role":"assistant","tool_calls":[{"name":"wait_for","arguments":"{\"action\": \"add\", \"bearer\": \"` + secret + `\"}"}]}]}}]}`)
	plainText := `{"message":"use wait_for, not a bearer","tool_calls":[{"name":"wait_for","arguments":{"action":"list"}}]}`
	untouched := message(plainText)

	task := f.newTask(t, store, "snapshot")
	if _, err := store.ClaimNextTask(ctx, f.agent.ID, testWorkerID, time.Minute); err != nil {
		t.Fatal(err)
	}
	snapshot := `{"thread":[{"role":"assistant","tool_calls":[{"name":"wait_for","arguments":"{\"bearer\": \"` + secret + `\"}"}]}],"steps":["wait_for"]}`
	if err := store.SaveSubagentThreadSnapshot(ctx, task.ID, []byte(snapshot)); err != nil {
		t.Fatal(err)
	}

	if _, err := store.pool.Exec(ctx, migrationSQL(t, "0093_wait_resource_bearer_retired.sql")); err != nil {
		t.Fatalf("re-run 0093: %v", err)
	}

	payloadOf := func(id string) string {
		t.Helper()
		var s string
		if err := store.pool.QueryRow(ctx, `SELECT payload::text FROM messages WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, id := range []string{topLevel, nested} {
		if got := payloadOf(id); strings.Contains(got, secret) {
			t.Fatalf("bearer left in %s", got)
		}
	}
	var log struct {
		Message   string `json:"message"`
		ToolCalls []struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
			OK        bool           `json:"ok"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal([]byte(payloadOf(topLevel)), &log); err != nil {
		t.Fatal(err)
	}
	if len(log.ToolCalls) != 2 || log.ToolCalls[0].Name != "web_fetch" || log.ToolCalls[1].Name != "wait_for" {
		t.Fatalf("log order or entries changed: %+v", log)
	}
	if log.ToolCalls[0].Arguments["bearer"] != "keep-not-wait" {
		t.Fatal("only wait_for arguments are changed")
	}
	if _, has := log.ToolCalls[1].Arguments["bearer"]; has || log.ToolCalls[1].Arguments["url"] != "https://ci.example" || !log.ToolCalls[1].OK {
		t.Fatalf("wait_for entry = %+v", log.ToolCalls[1])
	}
	if got := payloadOf(nested); !strings.Contains(got, `"arguments": "[removed]"`) {
		t.Fatalf("nested string arguments = %s", got)
	}
	var same bool
	if err := store.pool.QueryRow(ctx, `SELECT payload = $2::jsonb FROM messages WHERE id = $1`, untouched, plainText).Scan(&same); err != nil {
		t.Fatal(err)
	}
	if !same {
		t.Fatalf("a payload without a wait_for bearer changed: %s", payloadOf(untouched))
	}

	var thread string
	if err := store.pool.QueryRow(ctx, `SELECT subagent_thread::text FROM task_executions WHERE task_id = $1`, task.ID).Scan(&thread); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(thread, secret) || !strings.Contains(thread, `"steps": ["wait_for"]`) {
		t.Fatalf("subagent thread = %s", thread)
	}

	// The helper does not outlive the migration.
	var n int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM pg_proc WHERE proname = 'skquad_0093_strip_wait_bearer'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("0093 must drop its helper function")
	}
}
