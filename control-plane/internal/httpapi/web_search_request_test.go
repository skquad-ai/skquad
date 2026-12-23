package httpapi

// The web_search request checks split out of agentWebSearch.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSearchRequestProblem(t *testing.T) {
	t.Parallel()
	tooLong := fmt.Sprintf("query must be at most %d bytes", maxSearchQueryBytes)
	badMax := fmt.Sprintf("maxResults must be between 1 and %d", searchMaxResultsCap)
	for _, tc := range []struct {
		name  string
		query string
		max   int
		want  string
	}{
		{"valid", "go generics", 5, ""},
		{"maxResults not set", "go generics", 0, ""},
		{"maxResults at the cap", "go", searchMaxResultsCap, ""},
		{"empty", "", 5, "query is required"},
		{"blank", "  \t ", 5, "query is required"},
		{"at the byte limit", strings.Repeat("a", maxSearchQueryBytes), 0, ""},
		{"over the byte limit", strings.Repeat("a", maxSearchQueryBytes+1), 0, tooLong},
		{"surrounding space does not count", "  " + strings.Repeat("a", maxSearchQueryBytes) + "  ", 0, ""},
		{"negative maxResults", "go", -1, badMax},
		{"maxResults over the cap", "go", searchMaxResultsCap + 1, badMax},
		{"query checked before maxResults", "", -1, "query is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, searchRequestProblem(tc.query, tc.max))
		})
	}
}

func TestSearchMaxResults(t *testing.T) {
	t.Parallel()
	policy := json.RawMessage(`{"maxResults":7}`)
	require.Equal(t, 3, searchMaxResults(policy, 3), "the request's value wins")
	require.Equal(t, 7, searchMaxResults(policy, 0), "then the policy's")
	require.Equal(t, defaultSearchMaxResults, searchMaxResults(json.RawMessage(`{}`), 0), "then the default")
	require.Equal(t, defaultSearchMaxResults, searchMaxResults(json.RawMessage(`{"maxResults":0}`), 0))
	require.Equal(t, defaultSearchMaxResults, searchMaxResults(nil, 0))
}
