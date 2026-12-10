package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDecisionStore is an in-memory decisionStore with the same rules as
// pgDecisionStore. logins maps user IDs to the logins shown as authors.
type fakeDecisionStore struct {
	mu        sync.Mutex
	logins    map[int64]string
	projects  *fakeProjectStore
	decisions []fakeDecision
	nextID    int64
}

type fakeDecision struct {
	decision
	userID int64
}

func (s *fakeDecisionStore) list(_ context.Context, project string) ([]decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []decision{}
	for _, d := range slices.Backward(s.decisions) {
		if (project == "" || d.Project == project) && s.projects.active(d.Project) {
			list = append(list, d.decision)
		}
	}
	return list, nil
}

func (s *fakeDecisionStore) get(_ context.Context, id int64) (decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.decisions {
		if d.ID == id {
			return d.decision, nil
		}
	}
	return decision{}, errDecisionNotFound
}

func (s *fakeDecisionStore) add(_ context.Context, userID int64, project, title, content string) (decision, error) {
	title, err := checkDecision(project, title, content)
	if err != nil {
		return decision{}, err
	}
	if !s.projects.active(project) {
		return decision{}, errUnknownProject(project)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	d := decision{ID: s.nextID, Project: project, Title: title, Content: content, Author: s.logins[userID], CreatedAt: time.Now().UTC()}
	s.decisions = append(s.decisions, fakeDecision{d, userID})
	return d, nil
}

func (s *fakeDecisionStore) remove(_ context.Context, userID, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.decisions, func(d fakeDecision) bool { return d.ID == id })
	switch {
	case i < 0:
		return errDecisionNotFound
	case s.decisions[i].userID != userID:
		return errNotDecisionOwner
	}
	s.decisions = slices.Delete(s.decisions, i, i+1)
	return nil
}

func (s *fakeDecisionStore) update(_ context.Context, userID, id int64, c decisionChanges) (decision, error) {
	c, err := checkDecisionChanges(c)
	if err != nil {
		return decision{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.decisions, func(d fakeDecision) bool { return d.ID == id })
	switch {
	case i < 0:
		return decision{}, errDecisionNotFound
	case s.decisions[i].userID != userID:
		return decision{}, errNotDecisionOwner
	}
	d := &s.decisions[i].decision
	if c.Title != nil {
		d.Title = *c.Title
	}
	if c.Content != nil {
		d.Content = *c.Content
	}
	return *d, nil
}

// decisionsApp is the app with alice (user 1) and bob (user 2) each holding an
// API key.
func decisionsApp(t *testing.T) (h http.Handler, aliceKey, bobKey string) {
	t.Helper()
	logins := map[int64]string{1: "alice", 2: "bob"}
	projects := newFakeProjects(logins, "payments", "argo")
	decisions := &fakeDecisionStore{logins: logins, projects: projects}
	h = newHandler(testAuthConfig, nil, &fakeKeyStore{}, projects, decisions, nil, nil, nil, nil)
	aliceKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 1, "alice", "token-a")), "ci")
	bobKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 2, "bob", "token-b")), "ci")
	return h, aliceKey, bobKey
}

func createDecision(t *testing.T, h http.Handler, key, title, content string) decision {
	t.Helper()
	body, err := json.Marshal(map[string]string{"project": "payments", "title": title, "content": content})
	require.NoError(t, err)
	rec := apiCall(t, h, http.MethodPost, "/api/decisions", key, string(body))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var d decision
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &d))
	assert.Equal(t, "payments", d.Project)
	assert.Equal(t, "/api/decisions/"+strconv.FormatInt(d.ID, 10), rec.Header().Get("Location"))
	return d
}

func TestDecisionsAreReadableByEveryone(t *testing.T) {
	h, aliceKey, bobKey := decisionsApp(t)

	rec := get(t, h, "/api/decisions")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"decisions":[]}`, rec.Body.String())

	first := createDecision(t, h, aliceKey, "  Use Postgres  ", "# Use Postgres\n\nBecause.")
	assert.Equal(t, "Use Postgres", first.Title, "the title should be trimmed")
	assert.Equal(t, "alice", first.Author)
	second := createDecision(t, h, bobKey, "Use Go", "We like Go.")
	assert.Equal(t, "bob", second.Author)

	// No API key needed to read, and everyone sees everyone's decisions.
	var list struct{ Decisions []decision }
	rec = get(t, h, "/api/decisions")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Decisions, 2)
	assert.Equal(t, []string{"Use Go", "Use Postgres"},
		[]string{list.Decisions[0].Title, list.Decisions[1].Title}, "newest first")

	rec = get(t, h, "/api/decisions/"+strconv.FormatInt(first.ID, 10))
	require.Equal(t, http.StatusOK, rec.Code)
	var got decision
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, first, got)

	rec = get(t, h, "/api/decisions?project=argo")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"decisions":[]}`, rec.Body.String(), "only the project's decisions")

	for _, path := range []string{"/api/decisions/999", "/api/decisions/abc"} {
		rec = get(t, h, path)
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
		assert.JSONEq(t, `{"error":"decision not found"}`, rec.Body.String(), path)
	}
}

func TestCreateDecisionRequiresKey(t *testing.T) {
	h, _, _ := decisionsApp(t)
	body := `{"project":"payments","title":"t","content":"c"}`

	assertUnauthorized(t, apiCall(t, h, http.MethodPost, "/api/decisions", "", body))
	assertUnauthorized(t, apiCall(t, h, http.MethodPost, "/api/decisions", "seq_wrong", body))
	assertUnauthorized(t, apiCall(t, h, http.MethodDelete, "/api/decisions/1", "", ""))
	assertUnauthorized(t, apiCall(t, h, http.MethodPatch, "/api/decisions/1", "", `{"title":"t"}`))
	assert.JSONEq(t, `{"decisions":[]}`, get(t, h, "/api/decisions").Body.String())
}

func TestCreateDecisionValidation(t *testing.T) {
	h, key, _ := decisionsApp(t)
	for body, want := range map[string]string{
		`{"project":"payments","title":" ","content":"c"}`:                                `{"error":"title is required"}`,
		`{"project":"payments","title":"t","content":" "}`:                                `{"error":"content is required"}`,
		`{"project":"payments","title":"` + strings.Repeat("a", 201) + `","content":"c"}`: `{"error":"title is longer than 200 bytes"}`,
		`{"title":"t","content":"c"}`:                                                     `{"error":"project is required"}`,
		`{"project":"nope","title":"t","content":"c"}`:                                    `{"error":"project \"nope\" not found"}`,
		`{"project":"payments","title":"t","content":"c","x":1}`:                          "",
	} {
		rec := apiCall(t, h, http.MethodPost, "/api/decisions", key, body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		if want != "" {
			assert.JSONEq(t, want, rec.Body.String())
		}
	}
}

func TestOnlyCreatorDeletesDecision(t *testing.T) {
	h, aliceKey, bobKey := decisionsApp(t)
	d := createDecision(t, h, bobKey, "Use Go", "We like Go.")
	path := "/api/decisions/" + strconv.FormatInt(d.ID, 10)

	rec := apiCall(t, h, http.MethodDelete, path, aliceKey, "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, `{"error":"only the creator can change or delete a decision"}`, rec.Body.String())
	assert.Equal(t, http.StatusOK, get(t, h, path).Code, "a refused delete should keep the decision")

	assert.Equal(t, http.StatusNoContent, apiCall(t, h, http.MethodDelete, path, bobKey, "").Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, path).Code)
	assert.Equal(t, http.StatusNotFound, apiCall(t, h, http.MethodDelete, path, bobKey, "").Code)
}

func TestUpdateDecision(t *testing.T) {
	h, aliceKey, bobKey := decisionsApp(t)
	d := createDecision(t, h, bobKey, "Use Go", "We like Go.")
	path := "/api/decisions/" + strconv.FormatInt(d.ID, 10)

	rec := apiCall(t, h, http.MethodPatch, path, aliceKey, `{"title":"Mine now"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, `{"error":"only the creator can change or delete a decision"}`, rec.Body.String())

	rec = apiCall(t, h, http.MethodPatch, path, bobKey, `{"title":"  Use Go 1.24 "}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got decision
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "Use Go 1.24", got.Title, "the title should be trimmed")
	assert.Equal(t, "We like Go.", got.Content, "content not given should be kept")

	rec = apiCall(t, h, http.MethodPatch, path, bobKey, `{"content":"We love Go."}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(get(t, h, path).Body.Bytes(), &got))
	assert.Equal(t, "Use Go 1.24", got.Title)
	assert.Equal(t, "We love Go.", got.Content)

	for body, want := range map[string]string{
		`{}`:                 `{"error":"nothing to update: give a title or content"}`,
		`{"title":" "}`:      `{"error":"title is required"}`,
		`{"content":" "}`:    `{"error":"content is required"}`,
		`{"project":"argo"}`: "",
	} {
		rec = apiCall(t, h, http.MethodPatch, path, bobKey, body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		if want != "" {
			assert.JSONEq(t, want, rec.Body.String(), body)
		}
	}

	for _, p := range []string{"/api/decisions/999", "/api/decisions/abc"} {
		rec = apiCall(t, h, http.MethodPatch, p, bobKey, `{"title":"t"}`)
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
	}
}

func TestDecisionsWithoutDatabase(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, path := range []string{"/api/decisions", "/api/decisions/1"} {
		rec := get(t, h, path)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, path)
		assert.JSONEq(t, `{"error":"decisions need a database"}`, rec.Body.String(), path)
	}
}
