package domain

// S-507: how many of a squad's agents may have a browser running at the
// same time. The setting lives in the squad's operating model under
// "browsers" and reaches the operator on the Squad resource, like the
// egress settings (ADR-0029). Unset means the platform default
// (browserService.perAgent.maxPerSquad in the chart).

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// OperatingModelBrowsersKey is the operating-model key holding the
// squad's browser settings. Only PUT /squads/{id}/browsers changes it.
const OperatingModelBrowsersKey = "browsers"

// Bounds of a squad's browsers-at-once setting. Each browser runs its
// own pod (1Gi by default), so the ceiling stays small.
const (
	MinSquadBrowsersAtOnce = 1
	MaxSquadBrowsersAtOnce = 10
)

// SquadBrowsers is the stored "browsers" object. A nil MaxAtOnce means
// the platform default applies.
type SquadBrowsers struct {
	MaxAtOnce *int `json:"max_at_once,omitempty"`
}

// SquadBrowsersFromOperatingModel reads the "browsers" object; an absent
// object or field is the zero value (platform default).
func SquadBrowsersFromOperatingModel(raw json.RawMessage) (SquadBrowsers, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return SquadBrowsers{}, nil
	}
	var model struct {
		Browsers *SquadBrowsers `json:"browsers"`
	}
	if err := json.Unmarshal(raw, &model); err != nil {
		return SquadBrowsers{}, fmt.Errorf("operating_model: %w", err)
	}
	if model.Browsers == nil {
		return SquadBrowsers{}, nil
	}
	return *model.Browsers, nil
}

// ValidateSquadBrowsers checks the bounds of a set value.
func ValidateSquadBrowsers(b SquadBrowsers) error {
	if b.MaxAtOnce == nil {
		return nil
	}
	if n := *b.MaxAtOnce; n < MinSquadBrowsersAtOnce || n > MaxSquadBrowsersAtOnce {
		return fmt.Errorf("max_at_once must be between %d and %d", MinSquadBrowsersAtOnce, MaxSquadBrowsersAtOnce)
	}
	return nil
}

// EffectiveBrowsersAtOnce is the squad's value, or platformDefault when
// the squad has none.
func (b SquadBrowsers) EffectiveBrowsersAtOnce(platformDefault int) int {
	if b.MaxAtOnce != nil {
		return *b.MaxAtOnce
	}
	return platformDefault
}

// OperatingModelWithBrowsers returns raw with its "browsers" object
// replaced by b; an unset b removes the key.
func OperatingModelWithBrowsers(raw json.RawMessage, b SquadBrowsers) (json.RawMessage, error) {
	model := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &model); err != nil {
			return nil, fmt.Errorf("operating_model: %w", err)
		}
		if model == nil {
			model = map[string]json.RawMessage{}
		}
	}
	if b.MaxAtOnce == nil {
		delete(model, OperatingModelBrowsersKey)
	} else {
		encoded, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		model[OperatingModelBrowsersKey] = encoded
	}
	return json.Marshal(model)
}
