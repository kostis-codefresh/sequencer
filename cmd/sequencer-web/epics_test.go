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

// fakeEpicStore is an in-memory epicStore with the same rules as
// pgEpicStore. logins maps user IDs to the logins shown as authors.
type fakeEpicStore struct {
	mu       sync.Mutex
	logins   map[int64]string
	projects *fakeProjectStore
	epics    []fakeEpic
	nextID   int64
}

type fakeEpic struct {
	epic
	userID int64
}

func (s *fakeEpicStore) list(_ context.Context, project string) ([]epic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []epic{}
	for _, d := range slices.Backward(s.epics) {
		if (project == "" || d.Project == project) && s.projects.active(d.Project) {
			list = append(list, d.epic)
		}
	}
	return list, nil
}

func (s *fakeEpicStore) get(_ context.Context, id int64) (epic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.epics {
		if d.ID == id {
			return d.epic, nil
		}
	}
	return epic{}, errEpicNotFound
}

func (s *fakeEpicStore) add(_ context.Context, userID int64, project, title, content string) (epic, error) {
	title, err := checkEpic(project, title, content)
	if err != nil {
		return epic{}, err
	}
	if !s.projects.active(project) {
		return epic{}, errUnknownProject(project)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	d := epic{ID: s.nextID, Project: project, Title: title, Content: content, Author: s.logins[userID], CreatedAt: time.Now().UTC()}
	s.epics = append(s.epics, fakeEpic{d, userID})
	return d, nil
}

func (s *fakeEpicStore) remove(_ context.Context, userID, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.epics, func(d fakeEpic) bool { return d.ID == id })
	switch {
	case i < 0:
		return errEpicNotFound
	case s.epics[i].userID != userID:
		return errNotEpicOwner
	}
	s.epics = slices.Delete(s.epics, i, i+1)
	return nil
}

func (s *fakeEpicStore) update(_ context.Context, userID, id int64, c epicChanges) (epic, error) {
	c, err := checkEpicChanges(c)
	if err != nil {
		return epic{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.epics, func(d fakeEpic) bool { return d.ID == id })
	switch {
	case i < 0:
		return epic{}, errEpicNotFound
	case s.epics[i].userID != userID:
		return epic{}, errNotEpicOwner
	}
	d := &s.epics[i].epic
	if c.Title != nil {
		d.Title = *c.Title
	}
	if c.Content != nil {
		d.Content = *c.Content
	}
	return *d, nil
}

// epicsApp is the app with alice (user 1) and bob (user 2) each holding an
// API key.
func epicsApp(t *testing.T) (h http.Handler, aliceKey, bobKey string) {
	t.Helper()
	logins := map[int64]string{1: "alice", 2: "bob"}
	projects := newFakeProjects(logins, "payments", "argo")
	epics := &fakeEpicStore{logins: logins, projects: projects}
	h = newHandler(testAuthConfig, nil, &fakeKeyStore{}, projects, nil, nil, epics, nil, nil)
	aliceKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 1, "alice", "token-a")), "ci")
	bobKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 2, "bob", "token-b")), "ci")
	return h, aliceKey, bobKey
}

func createEpic(t *testing.T, h http.Handler, key, title, content string) epic {
	t.Helper()
	body, err := json.Marshal(map[string]string{"project": "payments", "title": title, "content": content})
	require.NoError(t, err)
	rec := apiCall(t, h, http.MethodPost, "/api/epics", key, string(body))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var d epic
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &d))
	assert.Equal(t, "payments", d.Project)
	assert.Equal(t, "/api/epics/"+strconv.FormatInt(d.ID, 10), rec.Header().Get("Location"))
	return d
}

func TestEpicsAreReadableByEveryone(t *testing.T) {
	h, aliceKey, bobKey := epicsApp(t)

	rec := get(t, h, "/api/epics")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"epics":[]}`, rec.Body.String())

	first := createEpic(t, h, aliceKey, "  Use Postgres  ", "# Use Postgres\n\nBecause.")
	assert.Equal(t, "Use Postgres", first.Title, "the title should be trimmed")
	assert.Equal(t, "alice", first.Author)
	second := createEpic(t, h, bobKey, "Use Go", "We like Go.")
	assert.Equal(t, "bob", second.Author)

	// No API key needed to read, and everyone sees everyone's epics.
	var list struct{ Epics []epic }
	rec = get(t, h, "/api/epics")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Epics, 2)
	assert.Equal(t, []string{"Use Go", "Use Postgres"},
		[]string{list.Epics[0].Title, list.Epics[1].Title}, "newest first")

	rec = get(t, h, "/api/epics/"+strconv.FormatInt(first.ID, 10))
	require.Equal(t, http.StatusOK, rec.Code)
	var got epic
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, first, got)

	rec = get(t, h, "/api/epics?project=argo")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"epics":[]}`, rec.Body.String(), "only the project's epics")

	for _, path := range []string{"/api/epics/999", "/api/epics/abc"} {
		rec = get(t, h, path)
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
		assert.JSONEq(t, `{"error":"epic not found"}`, rec.Body.String(), path)
	}
}

func TestCreateEpicRequiresKey(t *testing.T) {
	h, _, _ := epicsApp(t)
	body := `{"project":"payments","title":"t","content":"c"}`

	assertUnauthorized(t, apiCall(t, h, http.MethodPost, "/api/epics", "", body))
	assertUnauthorized(t, apiCall(t, h, http.MethodPost, "/api/epics", "seq_wrong", body))
	assertUnauthorized(t, apiCall(t, h, http.MethodDelete, "/api/epics/1", "", ""))
	assertUnauthorized(t, apiCall(t, h, http.MethodPatch, "/api/epics/1", "", `{"title":"t"}`))
	assert.JSONEq(t, `{"epics":[]}`, get(t, h, "/api/epics").Body.String())
}

func TestCreateEpicValidation(t *testing.T) {
	h, key, _ := epicsApp(t)
	for body, want := range map[string]string{
		`{"project":"payments","title":" ","content":"c"}`:                                `{"error":"title is required"}`,
		`{"project":"payments","title":"t","content":" "}`:                                `{"error":"content is required"}`,
		`{"project":"payments","title":"` + strings.Repeat("a", 201) + `","content":"c"}`: `{"error":"title is longer than 200 bytes"}`,
		`{"title":"t","content":"c"}`:                                                     `{"error":"project is required"}`,
		`{"project":"nope","title":"t","content":"c"}`:                                    `{"error":"project \"nope\" not found"}`,
		`{"project":"payments","title":"t","content":"c","x":1}`:                          "",
	} {
		rec := apiCall(t, h, http.MethodPost, "/api/epics", key, body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		if want != "" {
			assert.JSONEq(t, want, rec.Body.String())
		}
	}
}

func TestOnlyCreatorDeletesEpic(t *testing.T) {
	h, aliceKey, bobKey := epicsApp(t)
	d := createEpic(t, h, bobKey, "Use Go", "We like Go.")
	path := "/api/epics/" + strconv.FormatInt(d.ID, 10)

	rec := apiCall(t, h, http.MethodDelete, path, aliceKey, "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, `{"error":"only the creator can change or delete an epic"}`, rec.Body.String())
	assert.Equal(t, http.StatusOK, get(t, h, path).Code, "a refused delete should keep the epic")

	assert.Equal(t, http.StatusNoContent, apiCall(t, h, http.MethodDelete, path, bobKey, "").Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, path).Code)
	assert.Equal(t, http.StatusNotFound, apiCall(t, h, http.MethodDelete, path, bobKey, "").Code)
}

func TestUpdateEpic(t *testing.T) {
	h, aliceKey, bobKey := epicsApp(t)
	d := createEpic(t, h, bobKey, "Use Go", "We like Go.")
	path := "/api/epics/" + strconv.FormatInt(d.ID, 10)

	rec := apiCall(t, h, http.MethodPatch, path, aliceKey, `{"title":"Mine now"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, `{"error":"only the creator can change or delete an epic"}`, rec.Body.String())

	rec = apiCall(t, h, http.MethodPatch, path, bobKey, `{"title":"  Use Go 1.24 "}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got epic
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

	for _, p := range []string{"/api/epics/999", "/api/epics/abc"} {
		rec = apiCall(t, h, http.MethodPatch, p, bobKey, `{"title":"t"}`)
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
	}
}

func TestEpicsWithoutDatabase(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, path := range []string{"/api/epics", "/api/epics/1"} {
		rec := get(t, h, path)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, path)
		assert.JSONEq(t, `{"error":"epics need a database"}`, rec.Body.String(), path)
	}
}
