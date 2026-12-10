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

// fakeSpecStore is an in-memory specStore with the same rules as
// pgSpecStore. logins maps user IDs to the logins shown as authors.
type fakeSpecStore struct {
	mu       sync.Mutex
	logins   map[int64]string
	projects *fakeProjectStore
	specs    []fakeSpec
	nextID   int64
}

type fakeSpec struct {
	spec
	userID int64
}

func (s *fakeSpecStore) list(_ context.Context, project string) ([]spec, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []spec{}
	for _, d := range slices.Backward(s.specs) {
		if (project == "" || d.Project == project) && s.projects.active(d.Project) {
			list = append(list, d.spec)
		}
	}
	return list, nil
}

func (s *fakeSpecStore) get(_ context.Context, id int64) (spec, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.specs {
		if d.ID == id {
			return d.spec, nil
		}
	}
	return spec{}, errSpecNotFound
}

func (s *fakeSpecStore) add(_ context.Context, userID int64, project, title, content string) (spec, error) {
	title, err := checkSpec(project, title, content)
	if err != nil {
		return spec{}, err
	}
	if !s.projects.active(project) {
		return spec{}, errUnknownProject(project)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	d := spec{ID: s.nextID, Project: project, Title: title, Content: content, Author: s.logins[userID], CreatedAt: time.Now().UTC()}
	s.specs = append(s.specs, fakeSpec{d, userID})
	return d, nil
}

func (s *fakeSpecStore) remove(_ context.Context, userID, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.specs, func(d fakeSpec) bool { return d.ID == id })
	switch {
	case i < 0:
		return errSpecNotFound
	case s.specs[i].userID != userID:
		return errNotSpecOwner
	}
	s.specs = slices.Delete(s.specs, i, i+1)
	return nil
}

func (s *fakeSpecStore) update(_ context.Context, userID, id int64, c specChanges) (spec, error) {
	c, err := checkSpecChanges(c)
	if err != nil {
		return spec{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.specs, func(d fakeSpec) bool { return d.ID == id })
	switch {
	case i < 0:
		return spec{}, errSpecNotFound
	case s.specs[i].userID != userID:
		return spec{}, errNotSpecOwner
	}
	d := &s.specs[i].spec
	if c.Title != nil {
		d.Title = *c.Title
	}
	if c.Content != nil {
		d.Content = *c.Content
	}
	return *d, nil
}

// specsApp is the app with alice (user 1) and bob (user 2) each holding an
// API key.
func specsApp(t *testing.T) (h http.Handler, aliceKey, bobKey string) {
	t.Helper()
	logins := map[int64]string{1: "alice", 2: "bob"}
	projects := newFakeProjects(logins, "payments", "argo")
	specs := &fakeSpecStore{logins: logins, projects: projects}
	h = newHandler(testAuthConfig, nil, &fakeKeyStore{}, projects, nil, specs, nil, nil)
	aliceKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 1, "alice", "token-a")), "ci")
	bobKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 2, "bob", "token-b")), "ci")
	return h, aliceKey, bobKey
}

func createSpec(t *testing.T, h http.Handler, key, title, content string) spec {
	t.Helper()
	body, err := json.Marshal(map[string]string{"project": "payments", "title": title, "content": content})
	require.NoError(t, err)
	rec := apiCall(t, h, http.MethodPost, "/api/specs", key, string(body))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var d spec
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &d))
	assert.Equal(t, "payments", d.Project)
	assert.Equal(t, "/api/specs/"+strconv.FormatInt(d.ID, 10), rec.Header().Get("Location"))
	return d
}

func TestSpecsAreReadableByEveryone(t *testing.T) {
	h, aliceKey, bobKey := specsApp(t)

	rec := get(t, h, "/api/specs")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"specs":[]}`, rec.Body.String())

	first := createSpec(t, h, aliceKey, "  Use Postgres  ", "# Use Postgres\n\nBecause.")
	assert.Equal(t, "Use Postgres", first.Title, "the title should be trimmed")
	assert.Equal(t, "alice", first.Author)
	second := createSpec(t, h, bobKey, "Use Go", "We like Go.")
	assert.Equal(t, "bob", second.Author)

	// No API key needed to read, and everyone sees everyone's specs.
	var list struct{ Specs []spec }
	rec = get(t, h, "/api/specs")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Specs, 2)
	assert.Equal(t, []string{"Use Go", "Use Postgres"},
		[]string{list.Specs[0].Title, list.Specs[1].Title}, "newest first")

	rec = get(t, h, "/api/specs/"+strconv.FormatInt(first.ID, 10))
	require.Equal(t, http.StatusOK, rec.Code)
	var got spec
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, first, got)

	rec = get(t, h, "/api/specs?project=argo")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"specs":[]}`, rec.Body.String(), "only the project's specs")

	for _, path := range []string{"/api/specs/999", "/api/specs/abc"} {
		rec = get(t, h, path)
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
		assert.JSONEq(t, `{"error":"spec not found"}`, rec.Body.String(), path)
	}
}

func TestCreateSpecRequiresKey(t *testing.T) {
	h, _, _ := specsApp(t)
	body := `{"project":"payments","title":"t","content":"c"}`

	assertUnauthorized(t, apiCall(t, h, http.MethodPost, "/api/specs", "", body))
	assertUnauthorized(t, apiCall(t, h, http.MethodPost, "/api/specs", "seq_wrong", body))
	assertUnauthorized(t, apiCall(t, h, http.MethodDelete, "/api/specs/1", "", ""))
	assertUnauthorized(t, apiCall(t, h, http.MethodPatch, "/api/specs/1", "", `{"title":"t"}`))
	assert.JSONEq(t, `{"specs":[]}`, get(t, h, "/api/specs").Body.String())
}

func TestCreateSpecValidation(t *testing.T) {
	h, key, _ := specsApp(t)
	for body, want := range map[string]string{
		`{"project":"payments","title":" ","content":"c"}`:                                `{"error":"title is required"}`,
		`{"project":"payments","title":"t","content":" "}`:                                `{"error":"content is required"}`,
		`{"project":"payments","title":"` + strings.Repeat("a", 201) + `","content":"c"}`: `{"error":"title is longer than 200 bytes"}`,
		`{"title":"t","content":"c"}`:                                                     `{"error":"project is required"}`,
		`{"project":"nope","title":"t","content":"c"}`:                                    `{"error":"project \"nope\" not found"}`,
		`{"project":"payments","title":"t","content":"c","x":1}`:                          "",
	} {
		rec := apiCall(t, h, http.MethodPost, "/api/specs", key, body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		if want != "" {
			assert.JSONEq(t, want, rec.Body.String())
		}
	}
}

func TestOnlyCreatorDeletesSpec(t *testing.T) {
	h, aliceKey, bobKey := specsApp(t)
	d := createSpec(t, h, bobKey, "Use Go", "We like Go.")
	path := "/api/specs/" + strconv.FormatInt(d.ID, 10)

	rec := apiCall(t, h, http.MethodDelete, path, aliceKey, "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, `{"error":"only the creator can change or delete a spec"}`, rec.Body.String())
	assert.Equal(t, http.StatusOK, get(t, h, path).Code, "a refused delete should keep the spec")

	assert.Equal(t, http.StatusNoContent, apiCall(t, h, http.MethodDelete, path, bobKey, "").Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, path).Code)
	assert.Equal(t, http.StatusNotFound, apiCall(t, h, http.MethodDelete, path, bobKey, "").Code)
}

func TestUpdateSpec(t *testing.T) {
	h, aliceKey, bobKey := specsApp(t)
	d := createSpec(t, h, bobKey, "Use Go", "We like Go.")
	path := "/api/specs/" + strconv.FormatInt(d.ID, 10)

	rec := apiCall(t, h, http.MethodPatch, path, aliceKey, `{"title":"Mine now"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, `{"error":"only the creator can change or delete a spec"}`, rec.Body.String())

	rec = apiCall(t, h, http.MethodPatch, path, bobKey, `{"title":"  Use Go 1.24 "}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got spec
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

	for _, p := range []string{"/api/specs/999", "/api/specs/abc"} {
		rec = apiCall(t, h, http.MethodPatch, p, bobKey, `{"title":"t"}`)
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
	}
}

func TestSpecsWithoutDatabase(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil)
	for _, path := range []string{"/api/specs", "/api/specs/1"} {
		rec := get(t, h, path)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, path)
		assert.JSONEq(t, `{"error":"specs need a database"}`, rec.Body.String(), path)
	}
}

// TestSpecsDecisionsAndEpicsAreSeparate: each kind has its own store and
// routes, so an item created as one kind is not found as another.
func TestSpecsDecisionsAndEpicsAreSeparate(t *testing.T) {
	logins := map[int64]string{1: "alice"}
	projects := newFakeProjects(logins, "payments")
	h := newHandler(testAuthConfig, nil, &fakeKeyStore{}, projects, &fakeDecisionStore{logins: logins, projects: projects},
		&fakeSpecStore{logins: logins, projects: projects}, &fakeEpicStore{logins: logins, projects: projects}, nil)
	key := newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 1, "alice", "token-a")), "ci")

	d := createSpec(t, h, key, "A spec", "s")
	path := strconv.FormatInt(d.ID, 10)
	assert.Equal(t, http.StatusOK, get(t, h, "/api/specs/"+path).Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, "/api/decisions/"+path).Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, "/api/epics/"+path).Code)
	assert.JSONEq(t, `{"decisions":[]}`, get(t, h, "/api/decisions").Body.String())
	assert.JSONEq(t, `{"epics":[]}`, get(t, h, "/api/epics").Body.String())
}
