package main

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPGEventStore runs against a migrated Postgres given in
// TEST_DATABASE_URL; see TestPGKeyStore. It checks that the stores record
// their changes and that list reads them back.
func TestPGEventStore(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := openDB(url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx := context.Background()

	// IDs no GitHub account has, removed with their projects and events afterwards.
	const alice, bob int64 = -1009, -1010
	cleanup := func() {
		_, err := pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1, $2)`, alice, bob)
		require.NoError(t, err)
	}
	cleanup()
	t.Cleanup(cleanup)
	_, err = pool.Exec(ctx, `INSERT INTO users (id, login) VALUES ($1, 'test-alice'), ($2, 'test-bob')`, alice, bob)
	require.NoError(t, err)

	projects := pgProjectStore{pool: pool}
	proj, err := projects.add(ctx, alice, project{Name: "test-events"})
	require.NoError(t, err)
	other, err := projects.add(ctx, alice, project{Name: "test-events-other"})
	require.NoError(t, err)
	_, err = projects.update(ctx, alice, proj.Name, projectChanges{Description: ptr("Audit me")})
	require.NoError(t, err)

	specs := pgSpecStore{pool: pool}
	kept, err := specs.add(ctx, bob, proj.Name, "Kept", "k", 0)
	require.NoError(t, err)
	_, err = specs.update(ctx, bob, kept.ID, specChanges{Title: ptr("Kept, renamed")})
	require.NoError(t, err)
	gone, err := specs.add(ctx, alice, proj.Name, "Gone", "g", 0)
	require.NoError(t, err)
	require.NoError(t, specs.remove(ctx, alice, gone.ID))
	d, err := pgDecisionStore{pool: pool}.add(ctx, alice, proj.Name, "Decided", "d")
	require.NoError(t, err)
	_, err = pgEpicStore{pool: pool}.add(ctx, alice, other.Name, "Elsewhere", "e")
	require.NoError(t, err)

	// Refused changes record nothing.
	require.ErrorIs(t, specs.remove(ctx, alice, kept.ID), errNotSpecOwner)
	_, err = projects.update(ctx, bob, proj.Name, projectChanges{Description: ptr("x")})
	require.ErrorIs(t, err, errNotProjectOwner)

	type row struct {
		Kind, Action, Title, Author string
		ItemID                      int64
		Live                        bool
		Href                        string
	}
	list, err := pgEventStore{pool: pool}.list(ctx, proj.Name)
	require.NoError(t, err)
	got := make([]row, len(list))
	for i, e := range list {
		assert.Equal(t, proj.Name, e.Project)
		got[i] = row{e.Kind, e.Action, e.Title, e.Author, e.ItemID, e.Live, e.Href()}
	}
	assert.Equal(t, []row{
		{"decision", "created", "Decided", "test-alice", d.ID, true, "decisions/" + strconv.FormatInt(d.ID, 10)},
		{"spec", "deleted", "Gone", "test-alice", gone.ID, false, ""},
		{"spec", "created", "Gone", "test-alice", gone.ID, false, ""},
		{"spec", "updated", "Kept, renamed", "test-bob", kept.ID, true, "specs/" + strconv.FormatInt(kept.ID, 10)},
		{"spec", "created", "Kept", "test-bob", kept.ID, true, "specs/" + strconv.FormatInt(kept.ID, 10)},
		{"project", "updated", proj.Name, "test-alice", proj.ID, true, "/select-project?name=test-events&next=index.html"},
		{"project", "created", proj.Name, "test-alice", proj.ID, true, "/select-project?name=test-events&next=index.html"},
	}, got, "newest first, only this project's")

	// A renamed project keeps its history; a deleted one shows none.
	_, err = projects.update(ctx, alice, proj.Name, projectChanges{Name: ptr("test-events-renamed")})
	require.NoError(t, err)
	list, err = pgEventStore{pool: pool}.list(ctx, "test-events-renamed")
	require.NoError(t, err)
	require.Len(t, list, 8)
	assert.Equal(t, "test-events-renamed", list[0].Title)
	assert.Equal(t, "test-events-renamed", list[7].Project)

	require.NoError(t, projects.remove(ctx, alice, "test-events-renamed"))
	list, err = pgEventStore{pool: pool}.list(ctx, "test-events-renamed")
	require.NoError(t, err)
	assert.Empty(t, list)
	var deleted int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM events WHERE project_id = $1 AND kind = 'project' AND action = 'deleted'`, proj.ID).Scan(&deleted))
	assert.Equal(t, 1, deleted)
}
