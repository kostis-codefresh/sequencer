package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pageKind describes the list and detail pages of decisions, specs or epics.
type pageKind struct {
	name  string // "decision"
	path  string // "decisions": /decisions.html lists, /decisions/{id} shows one
	title string // "Decisions"
	// app returns the app with an empty store of the kind, and a function
	// adding an item to that store as alice.
	app func(t *testing.T) (h http.Handler, add func(title, content string) int64)
}

var pageKinds = []pageKind{
	{"decision", "decisions", "Decisions", func(t *testing.T) (http.Handler, func(string, string) int64) {
		s := &fakeDecisionStore{logins: map[int64]string{1: "alice"}}
		return newHandler(testAuthConfig, nil, nil, s, nil, nil), func(title, content string) int64 {
			d, err := s.add(context.Background(), 1, title, content)
			require.NoError(t, err)
			return d.ID
		}
	}},
	{"spec", "specs", "Specs", func(t *testing.T) (http.Handler, func(string, string) int64) {
		s := &fakeSpecStore{logins: map[int64]string{1: "alice"}}
		return newHandler(testAuthConfig, nil, nil, nil, s, nil), func(title, content string) int64 {
			d, err := s.add(context.Background(), 1, title, content)
			require.NoError(t, err)
			return d.ID
		}
	}},
	{"epic", "epics", "Epics", func(t *testing.T) (http.Handler, func(string, string) int64) {
		s := &fakeEpicStore{logins: map[int64]string{1: "alice"}}
		return newHandler(testAuthConfig, nil, nil, nil, nil, s), func(title, content string) int64 {
			d, err := s.add(context.Background(), 1, title, content)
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
			assert.Contains(t, body, "No "+k.path+" yet. Create one with <code>sequencer "+k.name+" create</code>.")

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
		})
	}
}

func TestListPagesWithoutDatabase(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil)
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
			assert.Contains(t, body, "#"+id+" · alice · ")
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

func TestDetailPagesWithoutDatabase(t *testing.T) {
	h := newHandler(testAuthConfig, nil, nil, nil, nil, nil)
	for _, k := range pageKinds {
		rec := get(t, h, "/"+k.path+"/1")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, k.name)
		assert.Contains(t, rec.Body.String(), k.title+" need a database", k.name)
	}
}
