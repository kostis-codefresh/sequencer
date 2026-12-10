package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeKeyStore is an in-memory keyStore with the same per-user rules as
// pgKeyStore, and like it keeps only the token's hash.
type fakeKeyStore struct {
	mu   sync.Mutex
	keys []fakeKey
}

type fakeKey struct {
	apiKey
	userID int64
	hash   []byte
}

func (s *fakeKeyStore) add(_ context.Context, userID int64, _, name string) (string, error) {
	name, err := checkKeyName(name)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.keys, func(k fakeKey) bool { return k.userID == userID && k.Name == name }) {
		return "", errKeyExists(name)
	}
	token, prefix, hash := newToken()
	s.keys = append(s.keys, fakeKey{apiKey{name, prefix, time.Now().UTC()}, userID, hash})
	return token, nil
}

func (s *fakeKeyStore) remove(_ context.Context, userID int64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = slices.DeleteFunc(s.keys, func(k fakeKey) bool { return k.userID == userID && k.Name == name })
	return nil
}

func (s *fakeKeyStore) list(_ context.Context, userID int64) ([]apiKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []apiKey
	for _, k := range s.keys {
		if k.userID == userID {
			keys = append(keys, k.apiKey)
		}
	}
	slices.SortFunc(keys, func(a, b apiKey) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.Name, b.Name))
	})
	return keys, nil
}

func (s *fakeKeyStore) user(_ context.Context, token string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := hashToken(token)
	for _, k := range s.keys {
		if bytes.Equal(k.hash, h) {
			return k.userID, nil
		}
	}
	return 0, nil
}

func TestNewToken(t *testing.T) {
	token, prefix, hash := newToken()
	assert.Regexp(t, `^seq_[0-9a-f]{32}$`, token)
	assert.Equal(t, token[:8], prefix)
	want := sha256.Sum256([]byte(token))
	assert.Equal(t, want[:], hash)

	other, _, _ := newToken()
	assert.NotEqual(t, token, other, "tokens should be random")
}

// TestKeysArePerUser: two users share one store, but each sees, uses and
// deletes only their own keys, and both can use the same name.
func TestKeysArePerUser(t *testing.T) {
	h := newHandler(testAuthConfig, nil, &fakeKeyStore{}, nil, nil, nil, nil, nil, nil)
	alice := withCookie(h, sessionCookie(t, testAuthConfig, 1, "alice", "token-a"))
	bob := withCookie(h, sessionCookie(t, testAuthConfig, 2, "bob", "token-b"))

	aliceKey := newKey(t, alice, "ci")
	bobKey := newKey(t, bob, "ci")
	assert.NotEqual(t, aliceKey, bobKey)

	bobPage := get(t, bob, "/api-keys.html").Body.String()
	assert.Equal(t, 1, strings.Count(bobPage, "<td>ci</td>"), "bob should see only his own key")
	assert.Contains(t, bobPage, bobKey[:8])
	assert.NotContains(t, bobPage, aliceKey[:8])

	// Bob deleting "ci" removes his key, not Alice's.
	bob.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api-keys?name=ci", nil))
	assertUnauthorized(t, apiCall(t, h, http.MethodGet, "/api/tasks", bobKey, ""))
	assert.Equal(t, http.StatusOK, apiCall(t, h, http.MethodGet, "/api/tasks", aliceKey, "").Code)
	assert.Contains(t, get(t, alice, "/api-keys.html").Body.String(), "<td>ci</td>")
}

func TestKeysWithoutDatabase(t *testing.T) {
	h := withCookie(newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil, nil), sessionCookie(t, testAuthConfig, 1, "test-user", "test-token"))

	page := get(t, h, "/api-keys.html")
	require.Equal(t, http.StatusOK, page.Code)
	assert.Contains(t, page.Body.String(), "API keys need a database")
	body := createKey(t, h, "ci")
	assert.Contains(t, body, "API keys need a database")
	assert.NotContains(t, body, "seq_")

	rec := apiCall(t, h, http.MethodGet, "/api/tasks", "seq_00000000000000000000000000000000", "")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.JSONEq(t, `{"error":"API keys need a database"}`, rec.Body.String())
}
