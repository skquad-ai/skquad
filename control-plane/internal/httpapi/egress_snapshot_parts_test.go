// The parts of buildPolicySnapshot: the squad namespace, the identity and
// the live grants, each with its not-found and error paths.
package httpapi

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skquad-ai/skquad/control-plane/internal/domain"
	"github.com/skquad-ai/skquad/control-plane/internal/storage"
)

var errSnapshotStore = errors.New("store unavailable")

// snapshotFaultStore returns err from the one lookup named by fail.
type snapshotFaultStore struct {
	Store
	fail string
	err  error
}

func (s snapshotFaultStore) GetSquad(ctx context.Context, id string) (*domain.Squad, error) {
	if s.fail == "squad" {
		return nil, s.err
	}
	return s.Store.GetSquad(ctx, id)
}

func (s snapshotFaultStore) GetAgentIdentity(ctx context.Context, agentID string) (*domain.AgentIdentity, error) {
	if s.fail == "identity" {
		return nil, s.err
	}
	return s.Store.GetAgentIdentity(ctx, agentID)
}

func (s snapshotFaultStore) ListAgentPermissions(ctx context.Context, agentID string) ([]*domain.AgentPermission, error) {
	if s.fail == "permissions" {
		return nil, s.err
	}
	return s.Store.ListAgentPermissions(ctx, agentID)
}

func TestBuildPolicySnapshotParts(t *testing.T) {
	f := newS386Fixture(t)
	full, err := (&Server{store: f.store}).buildPolicySnapshot(ctxBackground(), f.agentID)
	require.NoError(t, err)
	require.NotEmpty(t, full.SquadNamespace)
	require.NotEmpty(t, full.CredentialHash)
	require.NotNil(t, full.Grants, "no grants encode as [], not null")
	require.Empty(t, full.Grants)

	t.Run("missing squad leaves the namespace empty", func(t *testing.T) {
		s := &Server{store: snapshotFaultStore{Store: f.store, fail: "squad", err: storage.ErrNotFound}}
		snap, err := s.buildPolicySnapshot(ctxBackground(), f.agentID)
		require.NoError(t, err)
		require.Empty(t, snap.SquadNamespace)
		require.Equal(t, full.CredentialHash, snap.CredentialHash)
	})

	t.Run("missing identity leaves the credential empty", func(t *testing.T) {
		s := &Server{store: snapshotFaultStore{Store: f.store, fail: "identity", err: storage.ErrNotFound}}
		snap, err := s.buildPolicySnapshot(ctxBackground(), f.agentID)
		require.NoError(t, err)
		require.Equal(t, full.SquadNamespace, snap.SquadNamespace)
		require.Empty(t, snap.CredentialHash)
		require.Zero(t, snap.Generation)
	})

	for _, fail := range []string{"squad", "identity", "permissions"} {
		t.Run(fail+" error fails the snapshot", func(t *testing.T) {
			s := &Server{store: snapshotFaultStore{Store: f.store, fail: fail, err: errSnapshotStore}}
			snap, err := s.buildPolicySnapshot(ctxBackground(), f.agentID)
			require.ErrorIs(t, err, errSnapshotStore)
			require.Nil(t, snap)
		})
	}
}

func TestSnapshotSquadNamespaceWithoutSquad(t *testing.T) {
	s := &Server{store: snapshotFaultStore{Store: storage.NewMemoryStore(), fail: "squad", err: errSnapshotStore}}
	ns, err := s.snapshotSquadNamespace(ctxBackground(), "")
	require.NoError(t, err, "an agent without a squad does not look one up")
	require.Empty(t, ns)
}
