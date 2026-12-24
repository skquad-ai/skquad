// ADR-0033 step 2: wait_for polls through the tool gateway.
//
// With SKQUAD_WAITFOR_VIA_GATEWAY on, each poll is one call to
//
//	POST {SKQUAD_TOOL_GATEWAY_URL}/internal/v1/web/fetch-on-behalf
//	X-Skquad-Internal-Token: <SKQUAD_GATEWAY_INTERNAL_TOKEN>
//	{"agent_id","wait_id","url"}
//
// and the gateway fetches the URL as the agent's call, under the
// agent's derived wait grant (contract: tool-gateway/internal/httpapi/
// fetchonbehalf.go). The gateway's refusals say what happens to the wait:
//
//	429 rate_limited                     skip: retry at the next interval,
//	                                     not a failure
//	403 no_grant, confirmation_required  stop: disable now and wake the
//	                                     agent with the reason
//	anything else                        failure: counts toward
//	                                     maxWaitFailures in a row
//
// A wait on an API resource sends its resource_id too; the gateway's rest
// driver adds the resource's credential. Waits that still hold a bearer
// are retired before any fetch (ADR-0033 D4, wait_for.go).
package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/skquad-ai/skquad/control-plane/internal/config"
	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

// errWaitPollSkipped: the gateway refused the poll for rate.
var errWaitPollSkipped = errors.New("wait poll skipped: rate limited")

// waitPollRefusedError: the gateway will not poll for this agent any
// more (grant revoked, or the resource needs approval per call).
type waitPollRefusedError struct{ code string }

func (e *waitPollRefusedError) Error() string { return "wait poll refused: " + e.code }

// reason is the disabled_reason and the agent's note.
func (e *waitPollRefusedError) reason() string {
	if e.code == "confirmation_required" {
		return "stopped: the API resource needs owner approval for each call, so it cannot be checked on a schedule"
	}
	return "stopped: wait_for is no longer granted to this agent, or the tool is turned off"
}

// handleWaitPollError records a poll that returned no response. Returns
// true when the wait fired (expired, or stopped with a wake).
func handleWaitPollError(ctx context.Context, store Store, w *domain.Wait, now time.Time, err error) bool {
	var refused *waitPollRefusedError
	switch {
	case errors.Is(err, errWaitPollSkipped):
		if !now.Before(w.Deadline) {
			note := fmt.Sprintf("Deadline %s passed without the condition becoming true (the last check was skipped: rate limit).",
				w.Deadline.UTC().Format(time.RFC3339))
			return finishWait(ctx, store, w, now, waitFiring{
				status: domain.WaitStatusExpired, note: note, reason: "deadline passed",
			})
		}
		slog.Info("wait poll skipped (rate limited)", "wait", w.ID, "agent", w.AgentID)
		next := now.Add(time.Duration(w.IntervalSeconds) * time.Second)
		if serr := store.SkipWaitCheck(ctx, w.ID, now, next); serr != nil {
			slog.Error("recording skipped wait check", "wait", w.ID, "error", serr)
		}
		return false
	case errors.As(err, &refused):
		reason := refused.reason()
		note := "Your wait was " + reason + ". Nothing more will be checked."
		return finishWait(ctx, store, w, now, waitFiring{
			status: domain.WaitStatusFailed, note: note, reason: reason,
		})
	default:
		return recordWaitFailure(ctx, store, w, now, err)
	}
}

// gatewayWaitFetcher polls through the tool gateway's on-behalf route.
type gatewayWaitFetcher struct {
	baseURL       string
	internalToken string
	client        *http.Client
}

func newGatewayWaitFetcher(baseURL, internalToken string) *gatewayWaitFetcher {
	return &gatewayWaitFetcher{
		baseURL:       strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		internalToken: internalToken,
		// The gateway's own fetch timeout is 10 s (system-wait); the
		// slack covers its policy lookup.
		client: &http.Client{Timeout: waitFetchTimeout + 15*time.Second},
	}
}

func (g *gatewayWaitFetcher) fetch(ctx context.Context, w *domain.Wait) (int, []byte, error) {
	fields := map[string]string{"agent_id": w.AgentID, "wait_id": w.ID, "url": w.URL}
	if w.ResourceID != "" {
		fields["resource_id"] = w.ResourceID
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return 0, nil, err
	}
	// #nosec G704 -- the target is the operator-configured tool-gateway
	// URL (SKQUAD_TOOL_GATEWAY_URL), not user input; the wait's URL
	// travels in the body and the gateway guards the actual fetch.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.baseURL+"/internal/v1/web/fetch-on-behalf", bytes.NewReader(payload)) // #nosec G704
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(mcpInternalAuthHeader, g.internalToken)
	resp, err := g.client.Do(req) // #nosec G704 -- fixed gateway host only
	if err != nil {
		// Never surface the raw error: it carries the gateway URL only,
		// but keep the taxonomy uniform with the other gateway clients.
		return 0, nil, errors.New("tool gateway unreachable")
	}
	defer resp.Body.Close()
	// 1 MiB body, base64 (4/3) plus the JSON frame.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, waitMaxBodyBytes*2))
	if err != nil {
		return 0, nil, errors.New("reading the tool gateway response failed")
	}
	if resp.StatusCode != http.StatusOK {
		return 0, nil, gatewayPollError(resp.StatusCode, raw)
	}
	var out struct {
		Status  int    `json:"status"`
		BodyB64 string `json:"bodyB64"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Status == 0 {
		return 0, nil, errors.New("malformed tool gateway response")
	}
	body, err := base64.StdEncoding.DecodeString(out.BodyB64)
	if err != nil {
		return 0, nil, errors.New("malformed tool gateway response body")
	}
	if len(body) > waitMaxBodyBytes {
		body = body[:waitMaxBodyBytes]
	}
	return out.Status, body, nil
}

// gatewayPollError maps a refusal from the on-behalf route.
func gatewayPollError(status int, raw []byte) error {
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	switch {
	case status == http.StatusTooManyRequests && e.Error == "rate_limited":
		return errWaitPollSkipped
	case status == http.StatusForbidden && (e.Error == "no_grant" || e.Error == "confirmation_required"):
		return &waitPollRefusedError{code: e.Error}
	}
	code := e.Error
	if code == "" {
		code = "error"
	}
	return fmt.Errorf("tool gateway refused the check: HTTP %d %s", status, code)
}

// NewWaitFetcher picks the poll path from the configuration: through the
// tool gateway when SKQUAD_WAITFOR_VIA_GATEWAY is on and the gateway URL
// and internal token are set, otherwise the control plane's own guarded
// fetch.
func NewWaitFetcher(cfg *config.Config) waitFetcher {
	direct := newGuardedFetcher()
	if cfg == nil || !cfg.WaitForViaGateway {
		return direct
	}
	if !waitsViaGateway(cfg) {
		slog.Warn("SKQUAD_WAITFOR_VIA_GATEWAY is on but the tool gateway URL or internal token is missing; wait_for polls stay in the control plane")
		return direct
	}
	return newGatewayWaitFetcher(cfg.ToolGatewayURL, cfg.GatewayInternalToken).fetch
}

// waitsViaGateway reports whether the poller uses the tool gateway: the
// setting is on and the gateway URL and internal token are set. Waits on
// an API resource need it, since only the gateway holds the credential.
func waitsViaGateway(cfg *config.Config) bool {
	return cfg != nil && cfg.WaitForViaGateway && cfg.ToolGatewayURL != "" && cfg.GatewayInternalToken != ""
}
