package main

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPGChangeStore runs against a migrated Postgres given in
// TEST_DATABASE_URL; see TestPGKeyStore.
func TestPGChangeStore(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := openDB(url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx := context.Background()

	// IDs no GitHub account has, removed with their changes afterwards.
	const alice, bob int64 = -1011, -1012
	cleanup := func() {
		_, err := pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1, $2)`, alice, bob)
		require.NoError(t, err)
	}
	cleanup()
	t.Cleanup(cleanup)
	_, err = pool.Exec(ctx, `INSERT INTO users (id, login) VALUES ($1, 'test-alice'), ($2, 'test-bob')`, alice, bob)
	require.NoError(t, err)

	projects := pgProjectStore{pool: pool}
	proj, err := projects.add(ctx, alice, project{Name: "test-changes"})
	require.NoError(t, err)
	other, err := projects.add(ctx, alice, project{Name: "test-changes-other"})
	require.NoError(t, err)
	epics := pgEpicStore{pool: pool}
	specs := pgSpecStore{pool: pool}
	epic, err := epics.add(ctx, alice, proj.Name, "Resilience", "e")
	require.NoError(t, err)
	spec1, err := specs.add(ctx, alice, proj.Name, "Retry policy", "s", 0)
	require.NoError(t, err)
	spec2, err := specs.add(ctx, bob, proj.Name, "Timeouts", "s", 0)
	require.NoError(t, err)
	otherEpic, err := epics.add(ctx, alice, other.Name, "Other", "e")
	require.NoError(t, err)
	otherSpec, err := specs.add(ctx, alice, other.Name, "Other", "s", 0)
	require.NoError(t, err)

	s := pgChangeStore{pool: pool}
	_, err = s.add(ctx, alice, proj.Name, " ", "c", 0, nil)
	require.EqualError(t, err, "title is required")
	_, err = s.add(ctx, alice, "test-nope", "t", "c", 0, nil)
	require.EqualError(t, err, `project "test-nope" not found`)
	_, err = s.add(ctx, alice, proj.Name, "t", "c", otherEpic.ID, nil)
	require.ErrorAs(t, err, new(errInvalidChange))
	_, err = s.add(ctx, alice, proj.Name, "t", "c", 0, []int64{spec1.ID, otherSpec.ID})
	require.EqualError(t, err, errNoSpec(otherSpec.ID, proj.Name).Error())

	first, err := s.add(ctx, alice, proj.Name, "  Add retries ", "# Retries", epic.ID, []int64{spec2.ID, spec1.ID, spec2.ID})
	require.NoError(t, err)
	assert.Equal(t, "Add retries", first.Title)
	assert.Equal(t, "test-alice", first.Author)
	assert.Equal(t, proj.Name, first.Project)
	assert.Equal(t, &docRef{epic.ID, "Resilience"}, first.Epic)
	assert.Equal(t, []docRef{{spec1.ID, "Retry policy"}, {spec2.ID, "Timeouts"}}, first.Specs)
	second, err := s.add(ctx, bob, proj.Name, "Drop v1", "Old API.", 0, nil)
	require.NoError(t, err)
	assert.Nil(t, second.Epic)
	assert.Equal(t, []docRef{}, second.Specs)

	got, err := s.get(ctx, first.ID)
	require.NoError(t, err)
	assert.Equal(t, first, got)
	_, err = s.get(ctx, -1)
	require.ErrorIs(t, err, errChangeNotFound)

	list, err := s.list(ctx, proj.Name)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, second.ID, list[0].ID, "newest first")
	assert.Equal(t, first, list[1])

	refs, err := s.forEpic(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, []docRef{{first.ID, "Add retries"}}, refs)
	refs, err = s.forSpec(ctx, spec1.ID)
	require.NoError(t, err)
	assert.Equal(t, []docRef{{first.ID, "Add retries"}}, refs)

	_, err = s.update(ctx, alice, second.ID, changeChanges{Title: ptr("Mine")})
	require.ErrorIs(t, err, errNotChangeOwner)
	_, err = s.update(ctx, bob, -1, changeChanges{Title: ptr("t")})
	require.ErrorIs(t, err, errChangeNotFound)
	_, err = s.update(ctx, bob, second.ID, changeChanges{EpicID: ptr(otherEpic.ID)})
	require.ErrorAs(t, err, new(errInvalidChange))
	updated, err := s.update(ctx, bob, second.ID, changeChanges{Title: ptr(" Drop v1 API "), EpicID: ptr(epic.ID), SpecIDs: &[]int64{spec2.ID}})
	require.NoError(t, err)
	assert.Equal(t, "Drop v1 API", updated.Title)
	assert.Equal(t, "Old API.", updated.Content, "content not given should be kept")
	assert.Equal(t, &docRef{epic.ID, "Resilience"}, updated.Epic)
	assert.Equal(t, []docRef{{spec2.ID, "Timeouts"}}, updated.Specs)
	updated, err = s.update(ctx, bob, second.ID, changeChanges{Content: ptr("New.")})
	require.NoError(t, err)
	assert.NotNil(t, updated.Epic, "links not given should be kept")
	assert.Len(t, updated.Specs, 1)

	refs, err = s.forEpic(ctx, epic.ID)
	require.NoError(t, err)
	assert.Equal(t, []docRef{{second.ID, "Drop v1 API"}, {first.ID, "Add retries"}}, refs)

	updated, err = s.update(ctx, bob, second.ID, changeChanges{EpicID: ptr(int64(0)), SpecIDs: &[]int64{}})
	require.NoError(t, err)
	assert.Nil(t, updated.Epic)
	assert.Empty(t, updated.Specs)

	// Deleting an epic or a spec removes the links to it.
	require.NoError(t, epics.remove(ctx, alice, epic.ID))
	require.NoError(t, specs.remove(ctx, alice, spec1.ID))
	got, err = s.get(ctx, first.ID)
	require.NoError(t, err)
	assert.Nil(t, got.Epic)
	assert.Equal(t, []docRef{{spec2.ID, "Timeouts"}}, got.Specs)

	require.ErrorIs(t, s.remove(ctx, alice, second.ID), errNotChangeOwner)
	require.NoError(t, s.remove(ctx, bob, second.ID))
	require.ErrorIs(t, s.remove(ctx, bob, second.ID), errChangeNotFound)

	// Every change is recorded on the Pulse page.
	events, err := pgEventStore{pool: pool}.list(ctx, proj.Name)
	require.NoError(t, err)
	var actions []string
	for _, e := range events {
		if e.Kind == "change" {
			actions = append(actions, e.Action)
		}
	}
	assert.Equal(t, []string{"deleted", "updated", "updated", "updated", "created", "created"}, actions)

	// The changes of a deleted project are no longer listed.
	require.NoError(t, projects.remove(ctx, alice, proj.Name))
	require.NoError(t, projects.remove(ctx, alice, other.Name))
	list, err = s.list(ctx, proj.Name)
	require.NoError(t, err)
	assert.Empty(t, list)
}
