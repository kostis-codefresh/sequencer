package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pageKind describes the list and detail pages of decisions, specs, epics or changes.
type pageKind struct {
	name  string // "decision"
	path  string // "decisions": /decisions.html lists, /decisions/{id} shows one
	title string // "Decisions"
	// app returns the app with the projects "payments" and "web" and an
	// empty store of the kind, and a function adding an item to that store
	// as alice, in "payments".
	app func(t *testing.T) (h http.Handler, add func(title, content string) int64)
}

var pageKinds = []pageKind{
	{"decision", "decisions", "Decisions", func(t *testing.T) (http.Handler, func(string, string) int64) {
		logins := map[int64]string{1: "alice"}
		projects := newFakeProjects(logins, "payments", "web")
		s := &fakeDecisionStore{logins: logins, projects: projects}
		return newHandler(testAuthConfig, nil, nil, projects, s, nil, nil, nil, nil), func(title, content string) int64 {
			d, err := s.add(context.Background(), 1, "payments", title, content)
			require.NoError(t, err)
			return d.ID
		}
	}},
	{"spec", "specs", "Specs", func(t *testing.T) (http.Handler, func(string, string) int64) {
		logins := map[int64]string{1: "alice"}
		projects := newFakeProjects(logins, "payments", "web")
		s := &fakeSpecStore{logins: logins, projects: projects}
		return newHandler(testAuthConfig, nil, nil, projects, nil, s, nil, nil, nil), func(title, content string) int64 {
			d, err := s.add(context.Background(), 1, "payments", title, content, 0)
			require.NoError(t, err)
			return d.ID
		}
	}},
	{"epic", "epics", "Epics", func(t *testing.T) (http.Handler, func(string, string) int64) {
		logins := map[int64]string{1: "alice"}
		projects := newFakeProjects(logins, "payments", "web")
		s := &fakeEpicStore{logins: logins, projects: projects}
		return newHandler(testAuthConfig, nil, nil, projects, nil, nil, s, nil, nil), func(title, content string) int64 {
			d, err := s.add(context.Background(), 1, "payments", title, content)
			require.NoError(t, err)
			return d.ID
		}
	}},
	{"change", "changes", "Changes", func(t *testing.T) (http.Handler, func(string, string) int64) {
		s := newChangesStores("payments", "web")
		return s.handler(), func(title, content string) int64 {
			d, err := s.changes.add(context.Background(), 1, "payments", title, content, 0, nil)
			require.NoError(t, err)
			return d.ID
		}
	}},
}

func activeLink(page string) string { return `nav-link-active" href="` + page + `"` }

func TestListPages(t *testing.T) {
	for _, k := range pageKinds {
		t.Run(k.name, func(t *testing.T) {
			h, add := k.app(t)
			listPage := "/" + k.path + ".html"

			body := get(t, h, listPage).Body.String()
			assert.Contains(t, body, "No "+k.path+" yet. Create one with <code>sequencer "+k.name+" create --project payments</code>.")

			first := add("First <one>", "a")
			second := add("Second", "b")
			rec := get(t, h, listPage)
			require.Equal(t, http.StatusOK, rec.Code)
			body = rec.Body.String()
			assert.NotContains(t, body, "{{")
			assert.Equal(t, 1, strings.Count(body, activeLink(k.path+".html")))
			firstLink := `<a class="stretched-link" href="` + k.path + "/" + strconv.FormatInt(first, 10) + `">First &lt;one&gt;</a>`
			secondLink := `<a class="stretched-link" href="` + k.path + "/" + strconv.FormatInt(second, 10) + `">Second</a>`
			assert.Contains(t, body, firstLink, "titles should be escaped")
			assert.Contains(t, body, secondLink)
			assert.Less(t, strings.Index(body, secondLink), strings.Index(body, firstLink), "newest first")
			assert.Contains(t, body, "<td>alice</td>")

			// Another project's page shows none of them.
			body = get(t, withCookie(h, &http.Cookie{Name: selectedProjectCookie, Value: "web"}), listPage).Body.String()
			assert.NotContains(t, body, secondLink)
			assert.Contains(t, body, "No "+k.path+" yet.")
		})
	}
}

func TestListPagesWithoutDatabase(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, k := range pageKinds {
		rec := get(t, h, "/"+k.path+".html")
		require.Equal(t, http.StatusOK, rec.Code, k.name)
		assert.Contains(t, rec.Body.String(), k.title+" need a database (DATABASE_URL is not set).", k.name)
	}
}

func TestDetailPages(t *testing.T) {
	const content = "# Heading\n\n**bold** and a [link](https://example.com)\n\n" +
		"<script>alert(1)</script>\n\n[bad](javascript:alert(1))\n\n| a | b |\n|---|---|\n| 1 | 2 |\n"
	for _, k := range pageKinds {
		t.Run(k.name, func(t *testing.T) {
			h, add := k.app(t)
			id := strconv.FormatInt(add("Use <Postgres>", content), 10)

			rec := get(t, h, "/"+k.path+"/"+id)
			require.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			assert.NotContains(t, body, "{{")
			assert.Contains(t, body, `<base href="/">`)
			assert.Contains(t, body, `<h4 class="mt-2 mb-1 fw-normal">Use &lt;Postgres&gt;</h4>`)
			assert.Contains(t, body, "#"+id+" · payments · alice · ")
			assert.Contains(t, body, "Sequencer version dev")
			assert.Contains(t, body, `<a class="small text-decoration-none" href="`+k.path+`.html">&larr; `+k.title+`</a>`)
			assert.Equal(t, 1, strings.Count(body, activeLink(k.path+".html")), "the sidebar should highlight the list page")

			assert.Contains(t, body, "<h1>Heading</h1>")
			assert.Contains(t, body, `<strong>bold</strong> and a <a href="https://example.com">link</a>`)
			assert.Contains(t, body, "<td>1</td>", "GFM tables should render")
			assert.NotContains(t, body, "<script>alert", "raw HTML must not pass through")
			assert.NotContains(t, body, "javascript:", "dangerous links must be dropped")

			for _, path := range []string{"/" + k.path + "/999", "/" + k.path + "/abc", "/" + k.name + ".tmpl"} {
				assert.Equal(t, http.StatusNotFound, get(t, h, path).Code, path)
			}
		})
	}
}

func TestLinkBoxes(t *testing.T) {
	s := newChangesStores("payments")
	h := s.handler()
	ctx := context.Background()
	epic, err := s.epics.add(ctx, 1, "payments", "Resilience <1>", "e")
	require.NoError(t, err)
	spec, err := s.specs.add(ctx, 1, "payments", "Retry policy", "s", epic.ID)
	require.NoError(t, err)
	other, err := s.specs.add(ctx, 1, "payments", "Unused", "s", 0)
	require.NoError(t, err)
	linked, err := s.changes.add(ctx, 1, "payments", "Add retries", "# Body", epic.ID, []int64{spec.ID})
	require.NoError(t, err)
	unlinked, err := s.changes.add(ctx, 1, "payments", "Lonely", "c", 0, nil)
	require.NoError(t, err)
	page := func(path string) string {
		t.Helper()
		rec := get(t, h, path)
		require.Equal(t, http.StatusOK, rec.Code, path)
		return rec.Body.String()
	}

	body := page("/changes/" + idStr(linked.ID))
	epicLink := `<a href="epics/` + idStr(epic.ID) + `">#` + idStr(epic.ID) + ` Resilience &lt;1&gt;</a>`
	specLink := `<a href="specs/` + idStr(spec.ID) + `">#` + idStr(spec.ID) + ` Retry policy</a>`
	assert.Contains(t, body, epicLink)
	assert.Contains(t, body, specLink)
	assert.NotContains(t, body, "Unused")
	assert.Less(t, strings.Index(body, specLink), strings.Index(body, "<h1>Body</h1>"), "the boxes come before the markdown")

	body = page("/changes/" + idStr(unlinked.ID))
	assert.Contains(t, body, "No epic")
	assert.Contains(t, body, "No specs")

	changeLink := `<a href="changes/` + idStr(linked.ID) + `">#` + idStr(linked.ID) + ` Add retries</a>`
	body = page("/epics/" + idStr(epic.ID))
	assert.Contains(t, body, changeLink)
	assert.NotContains(t, body, "Lonely")
	assert.Contains(t, body, specLink, "the epic page should list its specs")
	assert.NotContains(t, body, "Unused")
	body = page("/specs/" + idStr(spec.ID))
	assert.Contains(t, body, changeLink)
	assert.NotContains(t, body, "Lonely")
	assert.Contains(t, body, epicLink, "the spec page should show its epic")
	body = page("/specs/" + idStr(other.ID))
	assert.Contains(t, body, "No changes reference this spec.")
	assert.Contains(t, body, "No epic")

	// Without a change store the epic and spec pages still render.
	h = newHandler(testAuthConfig, nil, nil, s.projects, nil, s.specs, s.epics, nil, nil)
	rec := get(t, h, "/epics/"+idStr(epic.ID))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "No changes reference this epic.")

	// An epic without specs says so.
	lone, err := s.epics.add(ctx, 1, "payments", "Lone", "e")
	require.NoError(t, err)
	assert.Contains(t, page("/epics/"+idStr(lone.ID)), "No specs belong to this epic.")
}

func TestDetailPagesWithoutDatabase(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, k := range pageKinds {
		rec := get(t, h, "/"+k.path+"/1")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, k.name)
		assert.Contains(t, rec.Body.String(), k.title+" need a database", k.name)
	}
}

func TestProjectPicker(t *testing.T) {
	logins := map[int64]string{1: "alice"}
	projects := newFakeProjects(logins, "web", "payments")
	_, err := projects.update(context.Background(), 1, "web", projectChanges{Description: ptr("The <web> site")})
	require.NoError(t, err)
	h := newHandler(testAuthConfig, nil, nil, projects, nil, nil, nil, nil, nil)
	payments := `<a class="dropdown-item" href="/select-project?name=payments&amp;next=tasks.html">payments</a>`
	web := `href="/select-project?name=web&amp;next=tasks.html" title="The &lt;web&gt; site">web</a>`

	// Without a choice the first project, by name, is selected.
	body := get(t, h, "/tasks.html").Body.String()
	assert.Contains(t, body, `aria-expanded="false">payments</button>`)
	assert.Contains(t, body, `<a class="dropdown-item active" aria-current="true" href="/select-project?name=payments&amp;next=tasks.html">payments</a>`)
	assert.Contains(t, body, `<a class="dropdown-item" `+web)
	assert.Less(t, strings.Index(body, "name=payments"), strings.Index(body, "name=web"))

	body = get(t, withCookie(h, &http.Cookie{Name: selectedProjectCookie, Value: "web"}), "/tasks.html").Body.String()
	assert.Contains(t, body, `aria-expanded="false">web</button>`)
	assert.Contains(t, body, `<a class="dropdown-item active" aria-current="true" `+web)
	assert.Contains(t, body, payments)

	// A deleted project is no longer offered, nor selected.
	require.NoError(t, projects.remove(context.Background(), 1, "web"))
	body = get(t, withCookie(h, &http.Cookie{Name: selectedProjectCookie, Value: "web"}), "/tasks.html").Body.String()
	assert.Contains(t, body, `aria-expanded="false">payments</button>`)
	assert.NotContains(t, body, "name=web")
}

func TestPickerWithoutProjects(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, newFakeProjects(nil), nil, nil, &fakeEpicStore{projects: newFakeProjects(nil)}, nil, nil)
	body := get(t, h, "/epics.html").Body.String()
	assert.Contains(t, body, `aria-expanded="false">No projects</button>`)
	assert.Contains(t, body, "Create one with <code>sequencer project create</code>")
	h = newHandler(testAuthConfig, nil, nil, newFakeProjects(nil), &fakeDecisionStore{projects: newFakeProjects(nil)}, nil, nil, nil, nil)
	body = get(t, h, "/decisions.html").Body.String()
	assert.Contains(t, body, "No projects yet. Create one with: sequencer project create NAME")
}

func TestSelectProject(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil, nil)
	for target, want := range map[string]string{
		"/select-project?name=web&next=epics.html":          "/epics.html",
		"/select-project?name=web":                          "/",
		"/select-project?name=web&next=//evil.example.html": "/",
		"/select-project?name=web&next=a/b.html":            "/",
		"/select-project?name=web&next=https:x.html":        "/https:x.html",
	} {
		rec := get(t, h, target)
		assert.Equal(t, http.StatusSeeOther, rec.Code, target)
		assert.Equal(t, want, rec.Header().Get("Location"), target)
		cookies := rec.Result().Cookies()
		require.Len(t, cookies, 1, target)
		assert.Equal(t, selectedProjectCookie, cookies[0].Name)
		assert.Equal(t, "web", cookies[0].Value)
	}
}

func ptr[T any](v T) *T { return &v }

func TestOverviewProject(t *testing.T) {
	ctx := context.Background()
	projects := newFakeProjects(map[int64]string{1: "alice"})
	_, err := projects.add(ctx, 1, project{
		Name: "payments", Description: "Card <payments>", RepoURL: "github.com/acme/payments", Website: "https://pay.example.com",
	})
	require.NoError(t, err)
	_, err = projects.add(ctx, 1, project{Name: "web", Website: "javascript:alert(1)"})
	require.NoError(t, err)
	h := newHandler(testAuthConfig, nil, nil, projects, nil, nil, nil, nil, nil)

	body := get(t, h, "/").Body.String()
	assert.NotContains(t, body, "{{")
	assert.Contains(t, body, `<dd class="col-sm-8">payments</dd>`)
	assert.Contains(t, body, `<dt class="col-sm-4">Description</dt>
                        <dd class="col-sm-8">Card &lt;payments&gt;</dd>`)
	assert.Contains(t, body, `<a href="https://github.com/acme/payments" target="_blank" rel="noopener">github.com/acme/payments</a>`,
		"a repo without a scheme should link over https")
	assert.Contains(t, body, `<a href="https://pay.example.com" target="_blank" rel="noopener">https://pay.example.com</a>`)
	assert.Contains(t, body, `<dd class="col-sm-8">alice</dd>`)

	body = get(t, withCookie(h, &http.Cookie{Name: selectedProjectCookie, Value: "web"}), "/").Body.String()
	assert.Contains(t, body, `<dd class="col-sm-8">—</dd>`, "no repo")
	assert.NotContains(t, body, `href="javascript:`)

	body = get(t, newHandler(testAuthConfig, nil, nil, newFakeProjects(nil), nil, nil, nil, nil, nil), "/").Body.String()
	assert.Contains(t, body, "No projects yet. Create one with <code>sequencer project create</code>.")
}

// failingProjects is a project store whose database is down.
type failingProjects struct{ projectStore }

func (failingProjects) list(context.Context) ([]project, error) {
	return nil, errors.New("connection refused")
}

// Without projects because the database is unset or down, no page may say
// that none exist and suggest creating one.
func TestProjectsUnavailable(t *testing.T) {
	testCases := []struct {
		name     string
		projects projectStore
		want     string
	}{
		{"no database", nil, "Projects need a database (DATABASE_URL is not set)."},
		{"database down", failingProjects{}, "Could not load projects: the database is unavailable."},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandler(testAuthConfig, nil, nil, tc.projects, &fakeDecisionStore{projects: newFakeProjects(nil)}, nil, nil, nil, nil)
			for _, path := range []string{"/", "/decisions.html"} {
				body := get(t, h, path).Body.String()
				assert.Contains(t, body, `aria-expanded="false">Projects unavailable</button>`, path)
				assert.Contains(t, body, tc.want, path)
				assert.NotContains(t, body, "sequencer project create", path)
			}
		})
	}
}
