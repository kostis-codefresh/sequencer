package main

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPGSpecStore runs against a migrated Postgres given in
// TEST_DATABASE_URL; see TestPGKeyStore.
func TestPGSpecStore(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := openDB(url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx := context.Background()

	// IDs no GitHub account has, removed with their specs afterwards.
	const alice, bob int64 = -1005, -1006
	cleanup := func() {
		_, err := pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1, $2)`, alice, bob)
		require.NoError(t, err)
	}
	cleanup()
	t.Cleanup(cleanup)
	_, err = pool.Exec(ctx, `INSERT INTO users (id, login) VALUES ($1, 'test-alice'), ($2, 'test-bob')`, alice, bob)
	require.NoError(t, err)

	projects := pgProjectStore{pool: pool}
	proj, err := projects.add(ctx, alice, project{Name: "test-specs"})
	require.NoError(t, err)

	s := pgSpecStore{pool: pool}
	_, err = s.add(ctx, alice, proj.Name, " ", "c")
	require.EqualError(t, err, "title is required")
	_, err = s.add(ctx, alice, "test-nope", "t", "c")
	require.EqualError(t, err, `project "test-nope" not found`)

	first, err := s.add(ctx, alice, proj.Name, "  Use Postgres ", "# Use Postgres\n\nBecause.")
	require.NoError(t, err)
	assert.Equal(t, "Use Postgres", first.Title)
	assert.Equal(t, "# Use Postgres\n\nBecause.", first.Content)
	assert.Equal(t, "test-alice", first.Author)
	assert.Equal(t, proj.Name, first.Project)
	second, err := s.add(ctx, bob, proj.Name, "Use Go", "We like Go.")
	require.NoError(t, err)

	got, err := s.get(ctx, first.ID)
	require.NoError(t, err)
	assert.Equal(t, first, got)
	_, err = s.get(ctx, -1)
	require.ErrorIs(t, err, errSpecNotFound)

	list, err := s.list(ctx, "")
	require.NoError(t, err)
	var ids []int64
	for _, d := range list {
		if d.ID == first.ID || d.ID == second.ID {
			ids = append(ids, d.ID)
		}
	}
	assert.Equal(t, []int64{second.ID, first.ID}, ids, "everyone's specs, newest first")

	list, err = s.list(ctx, proj.Name)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, second.ID, list[0].ID)

	_, err = s.update(ctx, alice, second.ID, specChanges{Title: ptr("Mine")})
	require.ErrorIs(t, err, errNotSpecOwner)
	_, err = s.update(ctx, bob, -1, specChanges{Title: ptr("t")})
	require.ErrorIs(t, err, errSpecNotFound)
	_, err = s.update(ctx, bob, second.ID, specChanges{})
	require.EqualError(t, err, "nothing to update: give a title or content")
	updated, err := s.update(ctx, bob, second.ID, specChanges{Title: ptr(" Use Go 1.24 ")})
	require.NoError(t, err)
	assert.Equal(t, "Use Go 1.24", updated.Title)
	assert.Equal(t, "We like Go.", updated.Content, "content not given should be kept")
	assert.Equal(t, "test-bob", updated.Author)
	updated, err = s.update(ctx, bob, second.ID, specChanges{Content: ptr("We love Go.")})
	require.NoError(t, err)
	assert.Equal(t, "Use Go 1.24", updated.Title)
	got, err = s.get(ctx, second.ID)
	require.NoError(t, err)
	assert.Equal(t, updated, got)

	require.ErrorIs(t, s.remove(ctx, alice, second.ID), errNotSpecOwner)
	require.NoError(t, s.remove(ctx, bob, second.ID))
	require.ErrorIs(t, s.remove(ctx, bob, second.ID), errSpecNotFound)

	// The specs of a deleted project are no longer listed.
	require.NoError(t, projects.remove(ctx, alice, proj.Name))
	list, err = s.list(ctx, proj.Name)
	require.NoError(t, err)
	assert.Empty(t, list)
}
