package httpapi

// Approval request expiry.
//
// A tool-call approval request (pending confirmation) used to stay
// pending until someone answered it: nothing closed it when the agent
// stopped waiting, so old requests piled up in the owner's inbox and in
// the agent's approval list. This sweep closes every pending request
// older than the approval expiry (platform setting, default 48 hours):
// the request moves to expired, its inbox message is marked read, and a
// confirmation.expired audit row is written, in one transaction.
//
// An agent that asks again after its request expired gets a new request
// (the runtime treats confirmation_expired as "ask again").
//
// Pattern follows RunNotificationRetention: a goroutine started from main
// with the deterministic core exported for tests. Safe on every replica:
// the store skips rows another sweep holds.

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

const (
	// DefaultConfirmationExpiryTick is how often the sweep runs.
	DefaultConfirmationExpiryTick = time.Minute
	// confirmationExpiryBatch caps rows closed per transaction;
	// confirmationExpiryMaxBatches caps transactions per tick, so a large
	// backlog drains over a few ticks without one long transaction.
	confirmationExpiryBatch      = 200
	confirmationExpiryMaxBatches = 10
)

// RunConfirmationExpiry runs ExpireConfirmationsOnce every interval.
// Failures are logged and never fatal.
func RunConfirmationExpiry(ctx context.Context, store Store, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultConfirmationExpiryTick
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := ExpireConfirmationsOnce(ctx, store, time.Now().UTC())
			if err != nil {
				slog.Warn("approval request expiry sweep failed", "error", err, "expired", n)
				continue
			}
			if n > 0 {
				slog.Info("approval requests expired", "count", n)
			}
		}
	}
}

// ExpireConfirmationsOnce closes every pending confirmation created
// before now minus the approval expiry setting, and returns how many it
// closed. Exported for deterministic tests.
func ExpireConfirmationsOnce(ctx context.Context, store Store, now time.Time) (int, error) {
	cutoff := now.Add(-domain.ResolveApprovalExpiry(ctx, store.GetPlatformSetting))
	total := 0
	for i := 0; i < confirmationExpiryMaxBatches; i++ {
		rows, err := store.ExpirePendingConfirmations(ctx, cutoff, confirmationExpiryBatch, confirmationExpiredAudit)
		total += len(rows)
		if err != nil {
			return total, err
		}
		if len(rows) < confirmationExpiryBatch {
			break
		}
	}
	return total, nil
}

// confirmationExpiredAudit is the audit row for one expired request.
func confirmationExpiredAudit(c *domain.PendingConfirmation) *domain.AuditEntry {
	return confirmationAuditEntry("system", uuid.Nil.String(), "confirmation.expired", c.ResourceID, map[string]any{
		"confirmation_id": c.ID,
		"agent_id":        c.AgentID,
		"tool":            truncateAuditField(c.Tool),
		"created_at":      c.CreatedAt.UTC().Format(time.RFC3339),
	})
}

// approvalExpiry is the effective approval request expiry.
func (s *Server) approvalExpiry(ctx context.Context) time.Duration {
	return domain.ResolveApprovalExpiry(ctx, s.store.GetPlatformSetting)
}

// confirmationFreshSince is the dedup cut-off for pending requests
// (ADR-0025 D4.2): confirmationPendingFresh, or the approval expiry when
// that is shorter, so a request the sweep is about to close is never
// reused.
func (s *Server) confirmationFreshSince(ctx context.Context, now time.Time) time.Time {
	fresh := confirmationPendingFresh
	if exp := s.approvalExpiry(ctx); exp < fresh {
		fresh = exp
	}
	return now.Add(-fresh)
}

// closeConfirmationInbox marks the owner's inbox message for an answered
// request read, so it leaves the unread list. Best-effort: the decision
// has already committed.
func (s *Server) closeConfirmationInbox(ctx context.Context, conf *domain.PendingConfirmation) {
	if conf == nil || conf.InboxMessageID == "" {
		return
	}
	if err := s.store.CloseConfirmationInboxMessages(ctx, []string{conf.InboxMessageID}); err != nil {
		slog.Warn("close approval request inbox message", "confirmation", conf.ID, "error", err)
	}
}

// pendingApprovalCounts counts pending approval requests for agents. A
// failed read returns nil, so the field is left off.
func (s *Server) pendingApprovalCounts(ctx context.Context, agents []*domain.Agent) map[string]int {
	if len(agents) == 0 {
		return nil
	}
	ids := make([]string, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	counts, err := s.store.CountPendingConfirmationsByAgent(ctx, ids)
	if err != nil {
		slog.Warn("count pending approval requests", "error", err)
		return nil
	}
	return counts
}

// attachPendingApprovals sets Agent.PendingApprovals from one count
// query. A failed read leaves the field off.
func (s *Server) attachPendingApprovals(ctx context.Context, agents ...*domain.Agent) {
	counts := s.pendingApprovalCounts(ctx, agents)
	if counts == nil {
		return
	}
	for _, a := range agents {
		a.PendingApprovals = counts[a.ID]
	}
}
