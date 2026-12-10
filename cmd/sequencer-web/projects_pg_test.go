package main

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPGProjectStore runs against a migrated Postgres given in
// TEST_DATABASE_URL; see TestPGKeyStore.
func TestPGProjectStore(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := openDB(url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx := context.Background()

	// IDs no GitHub account has, removed with their projects afterwards.
	const alice, bob int64 = -1009, -1010
	cleanup := func() {
		_, err := pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1, $2)`, alice, bob)
		require.NoError(t, err)
	}
	cleanup()
	t.Cleanup(cleanup)
	_, err = pool.Exec(ctx, `INSERT INTO users (id, login) VALUES ($1, 'test-alice'), ($2, 'test-bob')`, alice, bob)
	require.NoError(t, err)

	s := pgProjectStore{pool: pool}
	_, err = s.add(ctx, alice, project{Name: "Bad Name"})
	require.ErrorAs(t, err, new(errInvalidProject))

	first, err := s.add(ctx, alice, project{Name: " test-payments ", Description: " Card payments ", RepoURL: "github.com/acme/payments"})
	require.NoError(t, err)
	assert.Equal(t, "test-payments", first.Name)
	assert.Equal(t, "Card payments", first.Description)
	assert.Equal(t, "github.com/acme/payments", first.RepoURL)
	assert.Empty(t, first.Website)
	assert.Equal(t, "test-alice", first.Author)
	_, err = s.add(ctx, bob, project{Name: "test-payments"})
	require.EqualError(t, err, `a project named "test-payments" already exists`)
	second, err := s.add(ctx, bob, project{Name: "test-argo"})
	require.NoError(t, err)

	got, err := s.get(ctx, "test-payments")
	require.NoError(t, err)
	assert.Equal(t, first, got)
	_, err = s.get(ctx, "test-nope")
	require.ErrorIs(t, err, errProjectNotFound)

	list, err := s.list(ctx)
	require.NoError(t, err)
	var names []string
	for _, p := range list {
		if p.ID == first.ID || p.ID == second.ID {
			names = append(names, p.Name)
		}
	}
	assert.Equal(t, []string{"test-argo", "test-payments"}, names, "by name")

	// Updates: only the creator, only the fields given, no clashing names.
	_, err = s.update(ctx, bob, "test-payments", projectChanges{Website: ptr("w")})
	require.ErrorIs(t, err, errNotProjectOwner)
	_, err = s.update(ctx, alice, "test-nope", projectChanges{})
	require.ErrorIs(t, err, errProjectNotFound)
	_, err = s.update(ctx, alice, "test-payments", projectChanges{Name: ptr("test-argo")})
	require.EqualError(t, err, `a project named "test-argo" already exists`)
	updated, err := s.update(ctx, alice, "test-payments", projectChanges{Name: ptr("test-billing"), Website: ptr(" w ")})
	require.NoError(t, err)
	assert.Equal(t, "test-billing", updated.Name)
	assert.Equal(t, "Card payments", updated.Description)
	assert.Equal(t, "w", updated.Website)

	// Deleting hides the project and frees its name.
	require.ErrorIs(t, s.remove(ctx, bob, "test-billing"), errNotProjectOwner)
	require.NoError(t, s.remove(ctx, alice, "test-billing"))
	require.ErrorIs(t, s.remove(ctx, alice, "test-billing"), errProjectNotFound)
	_, err = s.get(ctx, "test-billing")
	require.ErrorIs(t, err, errProjectNotFound)
	_, err = s.add(ctx, bob, project{Name: "test-billing"})
	require.NoError(t, err)
}
