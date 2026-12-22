package storage

// ADR-0033: MemoryStore counterpart of migration
// 0092_system_search_wait.sql: the system-search and system-wait
// resources behind web_search and the wait_for polls in the tool gateway.

import (
	"context"
	"encoding/json"
	"time"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
)

// Fixed ids and names of the two resources (mirror migration 0092).
const (
	SystemSearchResourceID   = "736b7175-6164-4000-8000-000000000004"
	SystemSearchResourceName = "system-search"
	SystemWaitResourceID     = "736b7175-6164-4000-8000-000000000005"
	SystemWaitResourceName   = "system-wait"
)

// SystemSearchConfig and SystemWaitConfig are the resources' seeded
// endpoint_config (mirror migration 0092).
const (
	SystemSearchConfig = `{"rate_per_min": 30}`
	SystemWaitConfig   = `{"deny_domains": [], "deny_cidrs": [], "max_bytes": 1048576, "timeout_seconds": 10, "rate_per_min": 10, "allow_private_network": false}`
)

// SeedSystemSearchWait idempotently registers system-search and
// system-wait with their fixed ids.
func (m *MemoryStore) SeedSystemSearchWait(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	seeds := []struct {
		id, name, description, config string
		typ                           domain.ResourceType
	}{
		{SystemSearchResourceID, SystemSearchResourceName,
			"Web search through the tool gateway (ADR-0033). Follows the web_search built-in grant; not grantable.",
			SystemSearchConfig, domain.ResSearch},
		{SystemWaitResourceID, SystemWaitResourceName,
			"wait_for polls through the tool gateway (ADR-0033). Follows the wait_for built-in grant; not grantable.",
			SystemWaitConfig, domain.ResWait},
	}
	now := time.Now().UTC()
	for _, sd := range seeds {
		if _, ok := m.resources[sd.id]; ok {
			continue
		}
		m.resources[sd.id] = &domain.RegistryResource{
			ID:             sd.id,
			Type:           sd.typ,
			Name:           sd.name,
			Description:    sd.description,
			Manifest:       json.RawMessage(`{}`),
			Status:         domain.ResourceActive,
			RegisteredBy:   SystemWebUserID,
			CreatedAt:      now,
			EndpointConfig: json.RawMessage(sd.config),
			PolicyCeiling:  json.RawMessage(`{}`),
			RiskTier:       "medium",
			EgressClass:    "public",
		}
	}
	return nil
}
