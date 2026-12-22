package httpapi

// S-507: how many of a squad's agents may have a browser running at once.
//
//	GET /api/v1/squads/{squadID}/browsers
//	PUT /api/v1/squads/{squadID}/browsers
//
// Both: the squad owner or a platform admin. The PUT body is
// {"max_at_once": n} with n from 1 to 10, or {"max_at_once": null} to go
// back to the platform default. The view carries the squad's own value
// (null when unset), the platform default, the value in force, and
// "active": whether the platform runs a browser per agent at all
// (browserService.perAgent.enabled), so the setting means anything.
//
// The value lives in the squad's operating model under "browsers" and
// reaches the operator on the Squad resource, which enforces it when an
// agent's browser starts. PATCH /squads/{id} keeps the stored value
// whatever its body says.

import (
	"encoding/json"
	"net/http"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

type squadBrowsersView struct {
	SquadID string `json:"squad_id"`
	// MaxAtOnce is the squad's own value; null means the default applies.
	MaxAtOnce *int `json:"max_at_once"`
	// Default is the platform's value (0 = no limit).
	Default int `json:"default"`
	// Effective is the value in force (0 = no limit).
	Effective int  `json:"effective"`
	Min       int  `json:"min"`
	Max       int  `json:"max"`
	Active    bool `json:"active"`
}

// GET /api/v1/squads/{squadID}/browsers
func (s *Server) getSquadBrowsers(w http.ResponseWriter, r *http.Request) {
	squad, ok := s.loadOwnedOrAdminSquad(w, r)
	if !ok {
		return
	}
	browsers, err := domain.SquadBrowsersFromOperatingModel(squad.OperatingModel)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "the squad's stored browser settings cannot be read")
		return
	}
	writeJSON(w, http.StatusOK, s.squadBrowsersView(squad.ID, browsers))
}

// PUT /api/v1/squads/{squadID}/browsers
func (s *Server) setSquadBrowsers(w http.ResponseWriter, r *http.Request) {
	squad, ok := s.loadOwnedOrAdminSquad(w, r)
	if !ok {
		return
	}
	var req domain.SquadBrowsers
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := domain.ValidateSquadBrowsers(req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_browsers", err.Error())
		return
	}
	current, err := domain.SquadBrowsersFromOperatingModel(squad.OperatingModel)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "the squad's stored browser settings cannot be read")
		return
	}
	if sameBrowsersAtOnce(current.MaxAtOnce, req.MaxAtOnce) {
		// Nothing to change: no write, no audit entry.
		writeJSON(w, http.StatusOK, s.squadBrowsersView(squad.ID, current))
		return
	}
	metadata, _ := json.Marshal(map[string]any{
		"max_at_once": req.MaxAtOnce, "max_at_once_before": current.MaxAtOnce,
	})
	ctx := s.pendingUserAuditCtx(r, "squad_browsers.set", "squad", squad.ID, squad.ID, metadata)
	if _, err := s.store.SetSquadBrowsers(ctx, squad.ID, req); err != nil {
		writeStorageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.squadBrowsersView(squad.ID, req))
}

func (s *Server) squadBrowsersView(squadID string, b domain.SquadBrowsers) squadBrowsersView {
	platformDefault, active := 0, false
	if s.cfg != nil {
		platformDefault, active = s.cfg.BrowserMaxPerSquad, s.cfg.BrowserPerAgent
	}
	return squadBrowsersView{
		SquadID:   squadID,
		MaxAtOnce: b.MaxAtOnce,
		Default:   platformDefault,
		Effective: b.EffectiveBrowsersAtOnce(platformDefault),
		Min:       domain.MinSquadBrowsersAtOnce,
		Max:       domain.MaxSquadBrowsersAtOnce,
		Active:    active,
	}
}

func sameBrowsersAtOnce(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// validCreateBrowsers applies the PUT checks to a "browsers" object given
// at squad creation. Returns false when an error response was written.
func validCreateBrowsers(w http.ResponseWriter, raw []byte) bool {
	browsers, err := domain.SquadBrowsersFromOperatingModel(raw)
	if err == nil {
		err = domain.ValidateSquadBrowsers(browsers)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_browsers", "operating_model.browsers: "+err.Error())
		return false
	}
	return true
}
