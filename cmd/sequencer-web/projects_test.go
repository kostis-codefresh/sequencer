package main

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProjectStore is an in-memory projectStore with the same rules as
// pgProjectStore. logins maps user IDs to the logins shown as authors.
type fakeProjectStore struct {
	mu       sync.Mutex
	logins   map[int64]string
	projects []fakeProject
	nextID   int64
}

type fakeProject struct {
	project
	userID int64
	active bool
}

// newFakeProjects returns a store holding the named projects, created by
// user 1.
func newFakeProjects(logins map[int64]string, names ...string) *fakeProjectStore {
	s := &fakeProjectStore{logins: logins}
	for _, name := range names {
		if _, err := s.add(context.Background(), 1, project{Name: name}); err != nil {
			panic(err)
		}
	}
	return s
}

// find returns the index of the active project name, or -1. s.mu must be held.
func (s *fakeProjectStore) find(name string) int {
	return slices.IndexFunc(s.projects, func(p fakeProject) bool { return p.active && p.Name == name })
}

// active tells whether name is an active project; the fake document stores
// use it.
func (s *fakeProjectStore) active(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.find(name) >= 0
}

func (s *fakeProjectStore) list(context.Context) ([]project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []project{}
	for _, p := range s.projects {
		if p.active {
			list = append(list, p.project)
		}
	}
	slices.SortFunc(list, func(a, b project) int { return cmp.Compare(a.Name, b.Name) })
	return list, nil
}

func (s *fakeProjectStore) get(_ context.Context, name string) (project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.find(name); i >= 0 {
		return s.projects[i].project, nil
	}
	return project{}, errProjectNotFound
}

func (s *fakeProjectStore) add(_ context.Context, userID int64, p project) (project, error) {
	name, err := checkProjectName(p.Name)
	if err != nil {
		return project{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.find(name) >= 0 {
		return project{}, errProjectExists(name)
	}
	s.nextID++
	created := project{
		ID: s.nextID, Name: name, Description: strings.TrimSpace(p.Description),
		RepoURL: strings.TrimSpace(p.RepoURL), Website: strings.TrimSpace(p.Website),
		Author: s.logins[userID], CreatedAt: time.Now().UTC(),
	}
	s.projects = append(s.projects, fakeProject{created, userID, true})
	return created, nil
}

// owned returns the index of userID's active project name, or an error.
// s.mu must be held.
func (s *fakeProjectStore) owned(userID int64, name string) (int, error) {
	i := s.find(name)
	switch {
	case i < 0:
		return i, errProjectNotFound
	case s.projects[i].userID != userID:
		return i, errNotProjectOwner
	}
	return i, nil
}

func (s *fakeProjectStore) update(_ context.Context, userID int64, name string, c projectChanges) (project, error) {
	c, err := trimChanges(c)
	if err != nil {
		return project{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.owned(userID, name)
	if err != nil {
		return project{}, err
	}
	p := &s.projects[i].project
	if c.Name != nil && *c.Name != p.Name {
		if s.find(*c.Name) >= 0 {
			return project{}, errProjectExists(*c.Name)
		}
		p.Name = *c.Name
	}
	for _, f := range []struct{ to, from *string }{
		{&p.Description, c.Description}, {&p.RepoURL, c.RepoURL}, {&p.Website, c.Website},
	} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	return *p, nil
}

func (s *fakeProjectStore) remove(_ context.Context, userID int64, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.owned(userID, name)
	if err == nil {
		s.projects[i].active = false
	}
	return err
}

// projectsApp is the app with alice (user 1) and bob (user 2) each holding an
// API key, and no projects.
func projectsApp(t *testing.T) (h http.Handler, aliceKey, bobKey string) {
	t.Helper()
	projects := newFakeProjects(map[int64]string{1: "alice", 2: "bob"})
	h = newHandler(testAuthConfig, nil, &fakeKeyStore{}, projects, nil, nil, nil, nil, nil)
	aliceKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 1, "alice", "token-a")), "ci")
	bobKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 2, "bob", "token-b")), "ci")
	return h, aliceKey, bobKey
}

func createProject(t *testing.T, h http.Handler, key, body string) project {
	t.Helper()
	rec := apiCall(t, h, http.MethodPost, "/api/projects", key, body)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var p project
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
	assert.Equal(t, "/api/projects/"+p.Name, rec.Header().Get("Location"))
	return p
}

func TestProjectsAreReadableByEveryone(t *testing.T) {
	h, aliceKey, bobKey := projectsApp(t)

	rec := get(t, h, "/api/projects")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"projects":[]}`, rec.Body.String())

	payments := createProject(t, h, aliceKey,
		`{"name":" payments ","description":" Card payments ","repo_url":"github.com/acme/payments","website":"pay.example.com"}`)
	assert.Equal(t, "payments", payments.Name)
	assert.Equal(t, "Card payments", payments.Description)
	assert.Equal(t, "github.com/acme/payments", payments.RepoURL, "free text, not checked")
	assert.Equal(t, "pay.example.com", payments.Website)
	assert.Equal(t, "alice", payments.Author)
	argo := createProject(t, h, bobKey, `{"name":"argo"}`)
	assert.Empty(t, argo.Description, "the other fields are optional")
	assert.Equal(t, "bob", argo.Author)

	var list struct{ Projects []project }
	rec = get(t, h, "/api/projects")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.Equal(t, []project{argo, payments}, list.Projects, "by name")

	rec = get(t, h, "/api/projects/payments")
	require.Equal(t, http.StatusOK, rec.Code)
	var got project
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, payments, got)

	rec = get(t, h, "/api/projects/nope")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.JSONEq(t, `{"error":"project not found"}`, rec.Body.String())
}

func TestChangingProjectsRequiresKey(t *testing.T) {
	h, _, _ := projectsApp(t)
	assertUnauthorized(t, apiCall(t, h, http.MethodPost, "/api/projects", "", `{"name":"p"}`))
	assertUnauthorized(t, apiCall(t, h, http.MethodPatch, "/api/projects/p", "seq_wrong", `{}`))
	assertUnauthorized(t, apiCall(t, h, http.MethodDelete, "/api/projects/p", "", ""))
	assert.JSONEq(t, `{"projects":[]}`, get(t, h, "/api/projects").Body.String())
}

func TestCreateProjectValidation(t *testing.T) {
	h, key, _ := projectsApp(t)
	createProject(t, h, key, `{"name":"payments"}`)
	const badName = `{"error":"name must be 1-63 lowercase letters, digits, '.', '_' or '-', starting with a letter or digit"}`
	for body, want := range map[string]string{
		`{"name":" "}`:        badName,
		`{"name":"Payments"}`: badName,
		`{"name":"a/b"}`:      badName,
		`{"name":"-a"}`:       badName,
		`{"name":"` + strings.Repeat("a", 64) + `"}`: badName,
		`{"name":"payments"}`:                        `{"error":"a project named \"payments\" already exists"}`,
		`{"name":"p","x":1}`:                         "",
	} {
		rec := apiCall(t, h, http.MethodPost, "/api/projects", key, body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		if want != "" {
			assert.JSONEq(t, want, rec.Body.String(), body)
		}
	}
}

func TestOnlyCreatorUpdatesProject(t *testing.T) {
	h, aliceKey, bobKey := projectsApp(t)
	createProject(t, h, aliceKey, `{"name":"payments","description":"d","website":"w"}`)
	createProject(t, h, aliceKey, `{"name":"argo"}`)

	rec := apiCall(t, h, http.MethodPatch, "/api/projects/payments", bobKey, `{"description":"mine"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, `{"error":"only the creator can change or delete a project"}`, rec.Body.String())
	assert.Equal(t, http.StatusNotFound, apiCall(t, h, http.MethodPatch, "/api/projects/nope", aliceKey, `{}`).Code)

	rec = apiCall(t, h, http.MethodPatch, "/api/projects/payments", aliceKey, `{"name":"argo"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.JSONEq(t, `{"error":"a project named \"argo\" already exists"}`, rec.Body.String())

	// Only the fields sent change.
	rec = apiCall(t, h, http.MethodPatch, "/api/projects/payments", aliceKey,
		`{"name":"billing","repo_url":" git@example.com:acme/billing.git ","website":""}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var p project
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
	assert.Equal(t, "billing", p.Name)
	assert.Equal(t, "d", p.Description)
	assert.Equal(t, "git@example.com:acme/billing.git", p.RepoURL)
	assert.Empty(t, p.Website)
	assert.Equal(t, http.StatusNotFound, get(t, h, "/api/projects/payments").Code)
	assert.Equal(t, http.StatusOK, get(t, h, "/api/projects/billing").Code)
}

func TestDeletedProjectIsHidden(t *testing.T) {
	h, aliceKey, bobKey := projectsApp(t)
	createProject(t, h, aliceKey, `{"name":"payments"}`)

	rec := apiCall(t, h, http.MethodDelete, "/api/projects/payments", bobKey, "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, http.StatusOK, get(t, h, "/api/projects/payments").Code, "a refused delete should keep the project")

	assert.Equal(t, http.StatusNoContent, apiCall(t, h, http.MethodDelete, "/api/projects/payments", aliceKey, "").Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, "/api/projects/payments").Code)
	assert.JSONEq(t, `{"projects":[]}`, get(t, h, "/api/projects").Body.String())
	assert.Equal(t, http.StatusNotFound, apiCall(t, h, http.MethodDelete, "/api/projects/payments", aliceKey, "").Code)

	// The name is free again.
	createProject(t, h, bobKey, `{"name":"payments"}`)
}

func TestProjectsWithoutDatabase(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, path := range []string{"/api/projects", "/api/projects/p"} {
		rec := get(t, h, path)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, path)
		assert.JSONEq(t, `{"error":"projects need a database"}`, rec.Body.String(), path)
	}
}
