package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSquadBrowsersFromOperatingModel(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "{}", `{"board":{}}`, `{"browsers":{}}`} {
		b, err := SquadBrowsersFromOperatingModel(json.RawMessage(raw))
		require.NoError(t, err, raw)
		require.Nil(t, b.MaxAtOnce, raw)
		require.Equal(t, 3, b.EffectiveBrowsersAtOnce(3), raw)
	}
	b, err := SquadBrowsersFromOperatingModel(json.RawMessage(`{"browsers":{"max_at_once":6}}`))
	require.NoError(t, err)
	require.Equal(t, 6, b.EffectiveBrowsersAtOnce(3))
	_, err = SquadBrowsersFromOperatingModel(json.RawMessage(`[1]`))
	require.Error(t, err)
}

func TestValidateSquadBrowsers(t *testing.T) {
	t.Parallel()
	n := func(v int) *int { return &v }
	require.NoError(t, ValidateSquadBrowsers(SquadBrowsers{}))
	require.NoError(t, ValidateSquadBrowsers(SquadBrowsers{MaxAtOnce: n(1)}))
	require.NoError(t, ValidateSquadBrowsers(SquadBrowsers{MaxAtOnce: n(10)}))
	require.Error(t, ValidateSquadBrowsers(SquadBrowsers{MaxAtOnce: n(0)}))
	require.Error(t, ValidateSquadBrowsers(SquadBrowsers{MaxAtOnce: n(11)}))
}

func TestOperatingModelWithBrowsers(t *testing.T) {
	t.Parallel()
	five := 5
	out, err := OperatingModelWithBrowsers(json.RawMessage(`{"egress":{"hosts":["a.example"]}}`), SquadBrowsers{MaxAtOnce: &five})
	require.NoError(t, err)
	require.JSONEq(t, `{"egress":{"hosts":["a.example"]},"browsers":{"max_at_once":5}}`, string(out))
	out, err = OperatingModelWithBrowsers(out, SquadBrowsers{})
	require.NoError(t, err)
	require.JSONEq(t, `{"egress":{"hosts":["a.example"]}}`, string(out))
	out, err = OperatingModelWithBrowsers(nil, SquadBrowsers{MaxAtOnce: &five})
	require.NoError(t, err)
	require.JSONEq(t, `{"browsers":{"max_at_once":5}}`, string(out))
}
