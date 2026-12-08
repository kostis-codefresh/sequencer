package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// tokenPrefix marks sequencer API keys, so secret scanners can spot leaked ones.
const tokenPrefix = "seq_"

// apiKey is a key as listed to its owner. The token itself is never stored:
// only its hash, and Prefix (its first characters) for telling keys apart.
type apiKey struct {
	Name      string
	Prefix    string
	CreatedAt time.Time
}

// keyStore holds API keys, each owned by a user (their GitHub numeric ID).
type keyStore interface {
	// add creates a key for the user and returns its token, the only time the
	// token is available. login is recorded for the user.
	add(ctx context.Context, userID int64, login, name string) (string, error)
	remove(ctx context.Context, userID int64, name string) error
	// list returns the user's keys, oldest first.
	list(ctx context.Context, userID int64) ([]apiKey, error)
	// user returns the ID of the user owning token's key, or 0 if no stored
	// key has that token.
	user(ctx context.Context, token string) (int64, error)
}

// errInvalidKey is a key the user asked for that cannot be created; its
// message is shown to them.
type errInvalidKey struct{ msg string }

func (e errInvalidKey) Error() string { return e.msg }

func checkKeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errInvalidKey{"name of key is required"}
	}
	return name, nil
}

func errKeyExists(name string) error {
	return errInvalidKey{fmt.Sprintf("a key named %q already exists", name)}
}

// newToken returns a random token, its display prefix and its SHA-256 hash.
// A plain hash is enough: the token has 128 random bits, so it cannot be
// guessed from the hash.
func newToken() (token, prefix string, hash []byte) {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails since Go 1.24
	token = tokenPrefix + hex.EncodeToString(b)
	return token, token[:len(tokenPrefix)+4], hashToken(token)
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// pgKeyStore keeps keys in the api_keys table.
type pgKeyStore struct {
	pool *pgxpool.Pool
}

func (s pgKeyStore) add(ctx context.Context, userID int64, login, name string) (string, error) {
	name, err := checkKeyName(name)
	if err != nil {
		return "", err
	}
	token, prefix, hash := newToken()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO users (id, login) VALUES ($1, $2)
			 ON CONFLICT (id) DO UPDATE SET login = EXCLUDED.login`, userID, login); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO api_keys (user_id, name, token_hash, prefix) VALUES ($1, $2, $3, $4)`,
			userID, name, hash, prefix)
		return err
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "api_keys_user_id_name_key" {
		return "", errKeyExists(name)
	}
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s pgKeyStore) remove(ctx context.Context, userID int64, name string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM api_keys WHERE user_id = $1 AND name = $2`, userID, name)
	return err
}

func (s pgKeyStore) list(ctx context.Context, userID int64) ([]apiKey, error) {
	rows, _ := s.pool.Query(ctx,
		`SELECT name, prefix, created_at FROM api_keys WHERE user_id = $1 ORDER BY created_at, name`, userID)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (apiKey, error) {
		var k apiKey
		err := row.Scan(&k.Name, &k.Prefix, &k.CreatedAt)
		return k, err
	})
}

func (s pgKeyStore) user(ctx context.Context, token string) (int64, error) {
	if !strings.HasPrefix(token, tokenPrefix) {
		return 0, nil
	}
	var userID int64
	err := s.pool.QueryRow(ctx, `SELECT user_id FROM api_keys WHERE token_hash = $1`, hashToken(token)).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return userID, err
}
