package domain

// Approval request expiry: how long a tool-call approval request
// (pending confirmation) waits for an answer before it is closed as
// expired. The value lives in the platform_settings store (no migration:
// migration 0026 created the key/value table), so a platform admin can
// change it from Platform settings without a redeploy.

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PlatformSettingApprovalExpirySeconds is the platform_settings key that
// holds the approval request expiry in seconds. Unset means
// DefaultApprovalExpiry.
const PlatformSettingApprovalExpirySeconds = "approval_expiry_seconds"

const (
	// DefaultApprovalExpiry applies when no platform setting is stored.
	DefaultApprovalExpiry = 48 * time.Hour
	// MinApprovalExpiryHours and MaxApprovalExpiryHours bound the value a
	// platform admin may set.
	MinApprovalExpiryHours = 1
	MaxApprovalExpiryHours = 30 * 24
)

// ResolveApprovalExpiry reads the approval request expiry from the
// platform settings, falling back to DefaultApprovalExpiry when the
// setting is unset, unreadable or out of bounds.
func ResolveApprovalExpiry(ctx context.Context, get func(context.Context, string) (string, bool, error)) time.Duration {
	raw, found, err := get(ctx, PlatformSettingApprovalExpirySeconds)
	if err != nil || !found {
		return DefaultApprovalExpiry
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return DefaultApprovalExpiry
	}
	d := time.Duration(seconds) * time.Second
	if d < time.Duration(MinApprovalExpiryHours)*time.Hour || d > time.Duration(MaxApprovalExpiryHours)*time.Hour {
		return DefaultApprovalExpiry
	}
	return d
}

// ValidateApprovalExpiryHours checks an admin-supplied expiry in hours.
func ValidateApprovalExpiryHours(hours int) error {
	if hours < MinApprovalExpiryHours || hours > MaxApprovalExpiryHours {
		return fmt.Errorf("approval_expiry_hours must be between %d and %d", MinApprovalExpiryHours, MaxApprovalExpiryHours)
	}
	return nil
}
