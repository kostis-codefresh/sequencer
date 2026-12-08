package main

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPGKeyStore runs against a migrated Postgres given in TEST_DATABASE_URL,
// e.g. after make db-up db-migrate-up:
//
//	TEST_DATABASE_URL=postgres://sequencer:sequencer@localhost:5432/sequencer?sslmode=disable go test ./cmd/sequencer-web -run PG
func TestPGKeyStore(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := openDB(url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx := context.Background()

	// IDs no GitHub account has, removed with their keys afterwards.
	const alice, bob int64 = -1001, -1002
	cleanup := func() {
		_, err := pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1, $2)`, alice, bob)
		require.NoError(t, err)
	}
	cleanup()
	t.Cleanup(cleanup)

	s := pgKeyStore{pool: pool}
	token, err := s.add(ctx, alice, "test-alice", "  ci  ")
	require.NoError(t, err)
	assert.Regexp(t, `^seq_[0-9a-f]{32}$`, token)

	_, err = s.add(ctx, alice, "test-alice", "ci")
	require.EqualError(t, err, `a key named "ci" already exists`)
	_, err = s.add(ctx, alice, "test-alice", " ")
	require.EqualError(t, err, "name of key is required")
	bobToken, err := s.add(ctx, bob, "test-bob", "ci")
	require.NoError(t, err, "names are unique per user only")

	var hash []byte
	var prefix string
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT token_hash, prefix FROM api_keys WHERE user_id = $1`, alice).Scan(&hash, &prefix))
	assert.Equal(t, hashToken(token), hash, "only the hash should be stored")
	assert.Equal(t, token[:8], prefix)

	keys, err := s.list(ctx, alice)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, "ci", keys[0].Name)
	assert.Equal(t, token[:8], keys[0].Prefix)

	for tok, want := range map[string]int64{token: alice, bobToken: bob, "seq_wrong": 0, "": 0} {
		userID, err := s.user(ctx, tok)
		require.NoError(t, err)
		assert.Equal(t, want, userID, tok)
	}

	require.NoError(t, s.remove(ctx, bob, "ci"))
	userID, err := s.user(ctx, bobToken)
	require.NoError(t, err)
	assert.Zero(t, userID, "a removed key should no longer be valid")
	userID, err = s.user(ctx, token)
	require.NoError(t, err)
	assert.Equal(t, alice, userID, "removing bob's key should not touch alice's")
}
