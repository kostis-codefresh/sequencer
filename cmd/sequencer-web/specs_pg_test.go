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
	_, err = s.add(ctx, alice, proj.Name, " ", "c", 0)
	require.EqualError(t, err, "title is required")
	_, err = s.add(ctx, alice, "test-nope", "t", "c", 0)
	require.EqualError(t, err, `project "test-nope" not found`)

	first, err := s.add(ctx, alice, proj.Name, "  Use Postgres ", "# Use Postgres\n\nBecause.", 0)
	require.NoError(t, err)
	assert.Equal(t, "Use Postgres", first.Title)
	assert.Equal(t, "# Use Postgres\n\nBecause.", first.Content)
	assert.Equal(t, "test-alice", first.Author)
	assert.Equal(t, proj.Name, first.Project)
	second, err := s.add(ctx, bob, proj.Name, "Use Go", "We like Go.", 0)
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
	require.EqualError(t, err, "nothing to update: give a title, content or epic_id")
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

// TestPGSpecEpicLink runs against a migrated Postgres given in
// TEST_DATABASE_URL; see TestPGKeyStore.
func TestPGSpecEpicLink(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := openDB(url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx := context.Background()

	const alice, bob int64 = -1013, -1014
	cleanup := func() {
		_, err := pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1, $2)`, alice, bob)
		require.NoError(t, err)
	}
	cleanup()
	t.Cleanup(cleanup)
	_, err = pool.Exec(ctx, `INSERT INTO users (id, login) VALUES ($1, 'test-alice'), ($2, 'test-bob')`, alice, bob)
	require.NoError(t, err)

	projects := pgProjectStore{pool: pool}
	proj, err := projects.add(ctx, alice, project{Name: "test-spec-epics"})
	require.NoError(t, err)
	other, err := projects.add(ctx, alice, project{Name: "test-spec-epics-other"})
	require.NoError(t, err)
	epics := pgEpicStore{pool: pool}
	epic, err := epics.add(ctx, alice, proj.Name, "Resilience", "e")
	require.NoError(t, err)
	foreign, err := epics.add(ctx, alice, other.Name, "Other", "e")
	require.NoError(t, err)

	s := pgSpecStore{pool: pool}
	_, err = s.add(ctx, alice, proj.Name, "t", "c", foreign.ID)
	require.EqualError(t, err, errNoSpecEpic(foreign.ID, proj.Name).Error())
	_, err = s.add(ctx, alice, "test-nope", "t", "c", epic.ID)
	require.EqualError(t, err, `project "test-nope" not found`)

	first, err := s.add(ctx, alice, proj.Name, "Retry policy", "s", epic.ID)
	require.NoError(t, err)
	assert.Equal(t, &docRef{epic.ID, "Resilience"}, first.Epic)
	second, err := s.add(ctx, bob, proj.Name, "Timeouts", "s", 0)
	require.NoError(t, err)
	assert.Nil(t, second.Epic)

	got, err := s.get(ctx, first.ID)
	require.NoError(t, err)
	assert.Equal(t, first, got)

	_, err = s.update(ctx, bob, second.ID, specChanges{EpicID: ptr(foreign.ID)})
	require.EqualError(t, err, errNoSpecEpic(foreign.ID, proj.Name).Error())
	_, err = s.update(ctx, alice, second.ID, specChanges{EpicID: ptr(epic.ID)})
	require.ErrorIs(t, err, errNotSpecOwner)
	updated, err := s.update(ctx, bob, second.ID, specChanges{EpicID: ptr(epic.ID)})
	require.NoError(t, err)
	assert.Equal(t, &docRef{epic.ID, "Resilience"}, updated.Epic)
	updated, err = s.update(ctx, bob, second.ID, specChanges{Title: ptr("Timeouts v2")})
	require.NoError(t, err)
	assert.NotNil(t, updated.Epic, "an epic not given should be kept")

	refs, err := s.forEpic(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, []docRef{{second.ID, "Timeouts v2"}, {first.ID, "Retry policy"}}, refs)

	updated, err = s.update(ctx, bob, second.ID, specChanges{EpicID: ptr(int64(0))})
	require.NoError(t, err)
	assert.Nil(t, updated.Epic)

	// Deleting the epic unlinks its specs.
	require.NoError(t, epics.remove(ctx, alice, epic.ID))
	got, err = s.get(ctx, first.ID)
	require.NoError(t, err)
	assert.Nil(t, got.Epic)

	require.NoError(t, projects.remove(ctx, alice, proj.Name))
	require.NoError(t, projects.remove(ctx, alice, other.Name))
}
