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

// fakeChangeStore is an in-memory changeStore with the same rules as
// pgChangeStore. logins maps user IDs to the logins shown as authors. It
// reads epics and specs to check and show the links; a link to a deleted
// epic or spec is not shown, as the foreign keys do in Postgres.
type fakeChangeStore struct {
	mu       sync.Mutex
	logins   map[int64]string
	projects *fakeProjectStore
	epics    *fakeEpicStore
	specs    *fakeSpecStore
	changes  []fakeChange
	nextID   int64
}

type fakeChange struct {
	change
	userID  int64
	epicID  int64
	specIDs []int64
}

// resolve fills in the epic and specs of c.
func (s *fakeChangeStore) resolve(c fakeChange) change {
	d := c.change
	d.Epic, d.Specs = nil, []docRef{}
	if e, err := s.epics.get(context.Background(), c.epicID); err == nil {
		d.Epic = &docRef{ID: e.ID, Title: e.Title}
	}
	ids := slices.Sorted(slices.Values(c.specIDs))
	for _, id := range ids {
		if sp, err := s.specs.get(context.Background(), id); err == nil {
			d.Specs = append(d.Specs, docRef{ID: sp.ID, Title: sp.Title})
		}
	}
	return d
}

func (s *fakeChangeStore) checkLinks(project string, epicID int64, specIDs []int64) error {
	if epicID != 0 {
		if e, err := s.epics.get(context.Background(), epicID); err != nil || e.Project != project {
			return errNoEpic(epicID, project)
		}
	}
	for _, id := range specIDs {
		if sp, err := s.specs.get(context.Background(), id); err != nil || sp.Project != project {
			return errNoSpec(id, project)
		}
	}
	return nil
}

func (s *fakeChangeStore) list(_ context.Context, project string) ([]change, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []change{}
	for _, d := range slices.Backward(s.changes) {
		if (project == "" || d.Project == project) && s.projects.active(d.Project) {
			list = append(list, s.resolve(d))
		}
	}
	return list, nil
}

func (s *fakeChangeStore) get(_ context.Context, id int64) (change, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.changes {
		if d.ID == id {
			return s.resolve(d), nil
		}
	}
	return change{}, errChangeNotFound
}

func (s *fakeChangeStore) add(_ context.Context, userID int64, project, title, content string, epicID int64, specIDs []int64) (change, error) {
	title, err := checkChange(project, title, content)
	if err != nil {
		return change{}, err
	}
	if !s.projects.active(project) {
		return change{}, errUnknownProject(project)
	}
	specIDs = uniqueIDs(specIDs)
	if err := s.checkLinks(project, epicID, specIDs); err != nil {
		return change{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	d := fakeChange{
		change:  change{ID: s.nextID, Project: project, Title: title, Content: content, Author: s.logins[userID], CreatedAt: time.Now().UTC()},
		userID:  userID,
		epicID:  epicID,
		specIDs: specIDs,
	}
	s.changes = append(s.changes, d)
	return s.resolve(d), nil
}

func (s *fakeChangeStore) remove(_ context.Context, userID, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.changes, func(d fakeChange) bool { return d.ID == id })
	switch {
	case i < 0:
		return errChangeNotFound
	case s.changes[i].userID != userID:
		return errNotChangeOwner
	}
	s.changes = slices.Delete(s.changes, i, i+1)
	return nil
}

func (s *fakeChangeStore) update(_ context.Context, userID, id int64, c changeChanges) (change, error) {
	c, err := checkChangeChanges(c)
	if err != nil {
		return change{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.changes, func(d fakeChange) bool { return d.ID == id })
	switch {
	case i < 0:
		return change{}, errChangeNotFound
	case s.changes[i].userID != userID:
		return change{}, errNotChangeOwner
	}
	d := &s.changes[i]
	var epicID int64
	if c.EpicID != nil {
		epicID = *c.EpicID
	}
	var specIDs []int64
	if c.SpecIDs != nil {
		specIDs = *c.SpecIDs
	}
	if err := s.checkLinks(d.Project, epicID, specIDs); err != nil {
		return change{}, err
	}
	if c.Title != nil {
		d.Title = *c.Title
	}
	if c.Content != nil {
		d.Content = *c.Content
	}
	if c.EpicID != nil {
		d.epicID = epicID
	}
	if c.SpecIDs != nil {
		d.specIDs = specIDs
	}
	return s.resolve(*d), nil
}

func (s *fakeChangeStore) forEpic(_ context.Context, epicID int64) ([]docRef, error) {
	return s.linked(func(d fakeChange) bool { return d.epicID == epicID }), nil
}

func (s *fakeChangeStore) forSpec(_ context.Context, specID int64) ([]docRef, error) {
	return s.linked(func(d fakeChange) bool { return slices.Contains(d.specIDs, specID) }), nil
}

func (s *fakeChangeStore) linked(match func(fakeChange) bool) []docRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	refs := []docRef{}
	for _, d := range slices.Backward(s.changes) {
		if match(d) {
			refs = append(refs, docRef{ID: d.ID, Title: d.Title})
		}
	}
	return refs
}

// changesStores are the stores of a changes app: the projects given, and
// empty epic, spec and change stores, for alice (user 1) and bob (user 2).
type changesStores struct {
	projects *fakeProjectStore
	epics    *fakeEpicStore
	specs    *fakeSpecStore
	changes  *fakeChangeStore
}

func newChangesStores(projectNames ...string) changesStores {
	logins := map[int64]string{1: "alice", 2: "bob"}
	projects := newFakeProjects(logins, projectNames...)
	epics := &fakeEpicStore{logins: logins, projects: projects}
	specs := &fakeSpecStore{logins: logins, projects: projects, epics: epics}
	return changesStores{projects, epics, specs,
		&fakeChangeStore{logins: logins, projects: projects, epics: epics, specs: specs}}
}

func (s changesStores) handler() http.Handler {
	return newHandler(testAuthConfig, nil, &fakeKeyStore{}, s.projects, nil, s.specs, s.epics, s.changes, nil)
}

// changesApp is the app with alice and bob each holding an API key.
func changesApp(t *testing.T) (h http.Handler, s changesStores, aliceKey, bobKey string) {
	t.Helper()
	s = newChangesStores("payments", "argo")
	h = s.handler()
	aliceKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 1, "alice", "token-a")), "ci")
	bobKey = newKey(t, withCookie(h, sessionCookie(t, testAuthConfig, 2, "bob", "token-b")), "ci")
	return h, s, aliceKey, bobKey
}

func createChange(t *testing.T, h http.Handler, key, title, content string) change {
	t.Helper()
	body, err := json.Marshal(map[string]string{"project": "payments", "title": title, "content": content})
	require.NoError(t, err)
	return postChange(t, h, key, string(body))
}

func postChange(t *testing.T, h http.Handler, key, body string) change {
	t.Helper()
	rec := apiCall(t, h, http.MethodPost, "/api/changes", key, body)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var d change
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &d))
	assert.Equal(t, "/api/changes/"+strconv.FormatInt(d.ID, 10), rec.Header().Get("Location"))
	return d
}

func TestChangesAreReadableByEveryone(t *testing.T) {
	h, _, aliceKey, bobKey := changesApp(t)

	rec := get(t, h, "/api/changes")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"changes":[]}`, rec.Body.String())

	first := createChange(t, h, aliceKey, "  Add retries  ", "# Retries\n\nBecause.")
	assert.Equal(t, "Add retries", first.Title, "the title should be trimmed")
	assert.Equal(t, "alice", first.Author)
	assert.Equal(t, "payments", first.Project)
	assert.Nil(t, first.Epic)
	assert.Empty(t, first.Specs)
	second := createChange(t, h, bobKey, "Drop v1", "Old API.")
	assert.Equal(t, "bob", second.Author)

	var list struct{ Changes []change }
	rec = get(t, h, "/api/changes")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Changes, 2)
	assert.Equal(t, []string{"Drop v1", "Add retries"},
		[]string{list.Changes[0].Title, list.Changes[1].Title}, "newest first")

	rec = get(t, h, "/api/changes/"+strconv.FormatInt(first.ID, 10))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"epic":null`)
	assert.Contains(t, rec.Body.String(), `"specs":[]`)
	var got change
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, first, got)

	rec = get(t, h, "/api/changes?project=argo")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"changes":[]}`, rec.Body.String(), "only the project's changes")

	for _, path := range []string{"/api/changes/999", "/api/changes/abc"} {
		rec = get(t, h, path)
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
		assert.JSONEq(t, `{"error":"change not found"}`, rec.Body.String(), path)
	}
}

func TestCreateChangeRequiresKey(t *testing.T) {
	h, _, _, _ := changesApp(t)
	body := `{"project":"payments","title":"t","content":"c"}`

	assertUnauthorized(t, apiCall(t, h, http.MethodPost, "/api/changes", "", body))
	assertUnauthorized(t, apiCall(t, h, http.MethodPost, "/api/changes", "seq_wrong", body))
	assertUnauthorized(t, apiCall(t, h, http.MethodDelete, "/api/changes/1", "", ""))
	assertUnauthorized(t, apiCall(t, h, http.MethodPatch, "/api/changes/1", "", `{"title":"t"}`))
	assert.JSONEq(t, `{"changes":[]}`, get(t, h, "/api/changes").Body.String())
}

func TestCreateChangeValidation(t *testing.T) {
	h, _, key, _ := changesApp(t)
	for body, want := range map[string]string{
		`{"project":"payments","title":" ","content":"c"}`:                                `{"error":"title is required"}`,
		`{"project":"payments","title":"t","content":" "}`:                                `{"error":"content is required"}`,
		`{"project":"payments","title":"` + strings.Repeat("a", 201) + `","content":"c"}`: `{"error":"title is longer than 200 bytes"}`,
		`{"title":"t","content":"c"}`:                                                     `{"error":"project is required"}`,
		`{"project":"nope","title":"t","content":"c"}`:                                    `{"error":"project \"nope\" not found"}`,
		`{"project":"payments","title":"t","content":"c","epic_id":9}`:                    `{"error":"epic 9 not found in project \"payments\""}`,
		`{"project":"payments","title":"t","content":"c","spec_ids":[9]}`:                 `{"error":"spec 9 not found in project \"payments\""}`,
		`{"project":"payments","title":"t","content":"c","x":1}`:                          "",
	} {
		rec := apiCall(t, h, http.MethodPost, "/api/changes", key, body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		if want != "" {
			assert.JSONEq(t, want, rec.Body.String())
		}
	}
}

func TestChangeLinks(t *testing.T) {
	h, s, aliceKey, bobKey := changesApp(t)
	ctx := context.Background()
	epic, err := s.epics.add(ctx, 1, "payments", "Resilience", "e")
	require.NoError(t, err)
	spec1, err := s.specs.add(ctx, 1, "payments", "Retry policy", "s", 0)
	require.NoError(t, err)
	spec2, err := s.specs.add(ctx, 2, "payments", "Timeouts", "s", 0)
	require.NoError(t, err)
	otherEpic, err := s.epics.add(ctx, 1, "argo", "Other", "e")
	require.NoError(t, err)
	otherSpec, err := s.specs.add(ctx, 1, "argo", "Other", "s", 0)
	require.NoError(t, err)

	// Anyone may link to anyone's epic and specs, repeated ids count once.
	d := postChange(t, h, bobKey, `{"project":"payments","title":"Add retries","content":"c","epic_id":`+
		idStr(epic.ID)+`,"spec_ids":[`+idStr(spec2.ID)+`,`+idStr(spec1.ID)+`,`+idStr(spec2.ID)+`]}`)
	assert.Equal(t, &docRef{epic.ID, "Resilience"}, d.Epic)
	assert.Equal(t, []docRef{{spec1.ID, "Retry policy"}, {spec2.ID, "Timeouts"}}, d.Specs)

	// Links stay inside the change's project.
	for body, want := range map[string]string{
		`{"project":"payments","title":"t","content":"c","epic_id":` + idStr(otherEpic.ID) + `}`:    `epic ` + idStr(otherEpic.ID) + ` not found in project \"payments\"`,
		`{"project":"payments","title":"t","content":"c","spec_ids":[` + idStr(otherSpec.ID) + `]}`: `spec ` + idStr(otherSpec.ID) + ` not found in project \"payments\"`,
	} {
		rec := apiCall(t, h, http.MethodPost, "/api/changes", aliceKey, body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		assert.JSONEq(t, `{"error":"`+want+`"}`, rec.Body.String(), body)
	}

	path := "/api/changes/" + idStr(d.ID)
	patch := func(body string) change {
		t.Helper()
		rec := apiCall(t, h, http.MethodPatch, path, bobKey, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var got change
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		return got
	}

	got := patch(`{"title":"Add retries v2"}`)
	assert.Equal(t, &docRef{epic.ID, "Resilience"}, got.Epic, "links not given should be kept")
	assert.Len(t, got.Specs, 2)

	got = patch(`{"spec_ids":[` + idStr(spec1.ID) + `]}`)
	assert.Equal(t, []docRef{{spec1.ID, "Retry policy"}}, got.Specs, "spec_ids should replace the links")
	assert.NotNil(t, got.Epic)

	got = patch(`{"epic_id":0,"spec_ids":[]}`)
	assert.Nil(t, got.Epic, "epic_id 0 should unlink the epic")
	assert.Empty(t, got.Specs, "an empty spec_ids should unlink every spec")

	rec := apiCall(t, h, http.MethodPatch, path, bobKey, `{"epic_id":`+idStr(otherEpic.ID)+`}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = apiCall(t, h, http.MethodPatch, path, bobKey, `{"spec_ids":[`+idStr(otherSpec.ID)+`]}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestOnlyCreatorDeletesChange(t *testing.T) {
	h, _, aliceKey, bobKey := changesApp(t)
	d := createChange(t, h, bobKey, "Drop v1", "Old API.")
	path := "/api/changes/" + idStr(d.ID)

	rec := apiCall(t, h, http.MethodDelete, path, aliceKey, "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, `{"error":"only the creator can change or delete a change"}`, rec.Body.String())
	assert.Equal(t, http.StatusOK, get(t, h, path).Code, "a refused delete should keep the change")

	assert.Equal(t, http.StatusNoContent, apiCall(t, h, http.MethodDelete, path, bobKey, "").Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, path).Code)
	assert.Equal(t, http.StatusNotFound, apiCall(t, h, http.MethodDelete, path, bobKey, "").Code)
}

func TestUpdateChange(t *testing.T) {
	h, _, aliceKey, bobKey := changesApp(t)
	d := createChange(t, h, bobKey, "Drop v1", "Old API.")
	path := "/api/changes/" + idStr(d.ID)

	rec := apiCall(t, h, http.MethodPatch, path, aliceKey, `{"title":"Mine now"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.JSONEq(t, `{"error":"only the creator can change or delete a change"}`, rec.Body.String())

	rec = apiCall(t, h, http.MethodPatch, path, bobKey, `{"title":"  Drop v1 API "}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got change
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "Drop v1 API", got.Title, "the title should be trimmed")
	assert.Equal(t, "Old API.", got.Content, "content not given should be kept")

	for body, want := range map[string]string{
		`{}`:                 `{"error":"nothing to update: give a title, content, epic_id or spec_ids"}`,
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

	for _, p := range []string{"/api/changes/999", "/api/changes/abc"} {
		rec = apiCall(t, h, http.MethodPatch, p, bobKey, `{"title":"t"}`)
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
	}
}

func TestChangesWithoutDatabase(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, path := range []string{"/api/changes", "/api/changes/1"} {
		rec := get(t, h, path)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, path)
		assert.JSONEq(t, `{"error":"changes need a database"}`, rec.Body.String(), path)
	}
}

func idStr(n int64) string { return strconv.FormatInt(n, 10) }
