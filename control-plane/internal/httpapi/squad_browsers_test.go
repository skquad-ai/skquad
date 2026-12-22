package httpapi

// S-507 handler tests: GET/PUT /squads/{id}/browsers (owner or admin,
// bounds, default, audit), and PATCH /squads/{id} and POST /squads
// keeping to the same rules.

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/config"
	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

func squadBrowsersPath(squadID string) string {
	return pathSquadsPrefix + squadID + "/browsers"
}

func getSquadBrowsers(t *testing.T, e toolsViewEnv, authorization string) squadBrowsersView {
	t.Helper()
	var v squadBrowsersView
	doJSONAuth(t, e.handler, authorization, http.MethodGet, squadBrowsersPath(e.squadID), nil, http.StatusOK, &v)
	return v
}

func putSquadBrowsers(t *testing.T, e toolsViewEnv, authorization string, body any, status int) squadBrowsersView {
	t.Helper()
	var v squadBrowsersView
	doJSONAuth(t, e.handler, authorization, http.MethodPut, squadBrowsersPath(e.squadID), body, status, &v)
	return v
}

func browsersPlatform(c *config.Config) {
	c.BrowserPerAgent = true
	c.BrowserMaxPerSquad = 3
}

func TestSquadBrowsersDefault(t *testing.T) {
	t.Parallel()
	e := newToolsViewEnv(t, "http://gw", browsersPlatform)
	v := getSquadBrowsers(t, e, authUser)
	require.Equal(t, e.squadID, v.SquadID)
	require.Nil(t, v.MaxAtOnce)
	require.Equal(t, 3, v.Default)
	require.Equal(t, 3, v.Effective)
	require.Equal(t, 1, v.Min)
	require.Equal(t, 10, v.Max)
	require.True(t, v.Active)

	off := newToolsViewEnv(t, "http://gw")
	require.False(t, getSquadBrowsers(t, off, authUser).Active, "off unless the platform runs a browser per agent")
}

func TestSquadBrowsersSetResetAndAudit(t *testing.T) {
	t.Parallel()
	e := newToolsViewEnv(t, "http://gw", browsersPlatform)
	audits := func() int {
		all, err := e.store.ListAudit(context.Background(), e.squadID, 500)
		require.NoError(t, err)
		n := 0
		for _, a := range all {
			if a.Action == "squad_browsers.set" {
				n++
			}
		}
		return n
	}

	v := putSquadBrowsers(t, e, authUser, map[string]any{"max_at_once": 5}, http.StatusOK)
	require.Equal(t, 5, *v.MaxAtOnce)
	require.Equal(t, 5, v.Effective)
	require.JSONEq(t, `{"max_at_once":5}`, string(storedOperatingModel(t, e)["browsers"]))
	require.Equal(t, 5, *getSquadBrowsers(t, e, authUser).MaxAtOnce)

	// The same value again writes nothing.
	putSquadBrowsers(t, e, authUser, map[string]any{"max_at_once": 5}, http.StatusOK)
	require.Equal(t, 1, audits())

	// null goes back to the platform default and drops the stored key.
	v = putSquadBrowsers(t, e, authUser, map[string]any{"max_at_once": nil}, http.StatusOK)
	require.Nil(t, v.MaxAtOnce)
	require.Equal(t, 3, v.Effective)
	_, has := storedOperatingModel(t, e)["browsers"]
	require.False(t, has)
	require.Equal(t, 2, audits())
}

func TestSquadBrowsersBounds(t *testing.T) {
	t.Parallel()
	e := newToolsViewEnv(t, "http://gw", browsersPlatform)
	for _, n := range []int{0, -1, 11} {
		var bad map[string]map[string]string
		doJSONAuth(t, e.handler, authUser, http.MethodPut, squadBrowsersPath(e.squadID),
			map[string]any{"max_at_once": n}, http.StatusBadRequest, &bad)
		require.Equal(t, "invalid_browsers", bad["error"]["code"], n)
	}
	for _, n := range []int{1, 10} {
		require.Equal(t, n, *putSquadBrowsers(t, e, authUser, map[string]any{"max_at_once": n}, http.StatusOK).MaxAtOnce)
	}
}

func TestSquadBrowsersAuth(t *testing.T) {
	t.Parallel()
	e := newToolsViewEnv(t, "http://gw", browsersPlatform)
	path := squadBrowsersPath(e.squadID)
	rec := rawCall(t, e.handler, http.MethodGet, path, "", "", "")
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	var denied map[string]map[string]string
	doJSONAuth(t, e.handler, authToolsOther, http.MethodGet, path, nil, http.StatusForbidden, &denied)
	doJSONAuth(t, e.handler, authToolsOther, http.MethodPut, path, map[string]any{"max_at_once": 4}, http.StatusForbidden, &denied)
	// A platform admin who does not own the squad may read and change it.
	getSquadBrowsers(t, e, authAdmin)
	require.Equal(t, 4, *putSquadBrowsers(t, e, authAdmin, map[string]any{"max_at_once": 4}, http.StatusOK).MaxAtOnce)
}

func TestSquadPatchKeepsStoredBrowsers(t *testing.T) {
	t.Parallel()
	e := newToolsViewEnv(t, "http://gw", browsersPlatform)
	putSquadBrowsers(t, e, authUser, map[string]any{"max_at_once": 5}, http.StatusOK)
	require.Equal(t, http.StatusOK, putSquadEgress(t, e.handler, e.squadID, map[string]any{"hosts": []string{"pypi.org"}}).Code)

	// A stale board save, and one sending its own browsers, change neither
	// the stored browsers nor the egress.
	for _, model := range []string{
		`{"board":{"columns":[{"status":"todo"}]}}`,
		`{"board":{"columns":[]},"browsers":{"max_at_once":10}}`,
	} {
		var squad domain.Squad
		doJSONAuth(t, e.handler, authUser, http.MethodPatch, pathSquadsPrefix+e.squadID,
			map[string]any{"operating_model": json.RawMessage(model)}, http.StatusOK, &squad)
		stored := storedOperatingModel(t, e)
		require.JSONEq(t, `{"max_at_once":5}`, string(stored["browsers"]), model)
		require.JSONEq(t, `{"hosts":["pypi.org"],"allow":[]}`, string(stored["egress"]), model)
		require.Contains(t, string(stored["board"]), "columns")
	}
}

func TestSquadCreateChecksBrowsers(t *testing.T) {
	t.Parallel()
	e := newToolsViewEnv(t, "http://gw", browsersPlatform)
	var bad map[string]map[string]string
	doJSONAuth(t, e.handler, authUser, http.MethodPost, pathSquads, map[string]any{
		"name": "Many Browsers", "operating_model": map[string]any{"browsers": map[string]any{"max_at_once": 50}},
	}, http.StatusBadRequest, &bad)
	require.Equal(t, "invalid_browsers", bad["error"]["code"])

	var squad domain.Squad
	doJSONAuth(t, e.handler, authUser, http.MethodPost, pathSquads, map[string]any{
		"name": "Two Browsers", "operating_model": map[string]any{"browsers": map[string]any{"max_at_once": 2}},
	}, http.StatusCreated, &squad)
	got, err := domain.SquadBrowsersFromOperatingModel(squad.OperatingModel)
	require.NoError(t, err)
	require.Equal(t, 2, *got.MaxAtOnce)
}
