package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeEventStore returns events, keyed by project name, as they are.
type fakeEventStore struct {
	events map[string][]event
	err    error
}

func (s fakeEventStore) list(_ context.Context, project string) ([]event, error) {
	return s.events[project], s.err
}

func TestEventHref(t *testing.T) {
	for _, tc := range []struct {
		e    event
		want string
	}{
		{event{Kind: "spec", Action: "created", ItemID: 7, Live: true}, "specs/7"},
		{event{Kind: "decision", Action: "updated", ItemID: 3, Live: true}, "decisions/3"},
		{event{Kind: "epic", Action: "created", ItemID: 4, Live: true}, "epics/4"},
		{event{Kind: "change", Action: "updated", ItemID: 5, Live: true}, "changes/5"},
		{event{Kind: "spec", Action: "created", ItemID: 7}, ""},
		{event{Kind: "spec", Action: "deleted", ItemID: 7, Live: true}, ""},
		{event{Kind: "project", Action: "updated", Project: "pay ments", Live: true}, "/select-project?name=pay+ments&next=index.html"},
	} {
		assert.Equal(t, tc.want, tc.e.Href(), "%+v", tc.e)
	}
}

func TestPulsePage(t *testing.T) {
	at := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	events := fakeEventStore{events: map[string][]event{"payments": {
		{ID: 5, Kind: "spec", Action: "deleted", ItemID: 8, Title: "Gone spec", Project: "payments", Author: "bob", CreatedAt: at},
		{ID: 4, Kind: "spec", Action: "created", ItemID: 8, Title: "Gone spec", Project: "payments", Author: "bob", CreatedAt: at},
		{ID: 3, Kind: "spec", Action: "updated", ItemID: 7, Title: "Use <Go>", Project: "payments", Author: "alice", CreatedAt: at, Live: true},
		{ID: 1, Kind: "project", Action: "created", ItemID: 1, Title: "payments", Project: "payments", Author: "alice", CreatedAt: at, Live: true},
	}}}
	h := newHandler(testAuthConfig, nil, nil, newFakeProjects(nil, "payments", "web"), nil, nil, nil, nil, events)

	rec := get(t, h, "/pulse.html")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.NotContains(t, body, "{{")
	assert.Equal(t, 1, strings.Count(body, activeLink("pulse.html")))
	specLink := `<a class="stretched-link" href="specs/7">Use &lt;Go&gt;</a>`
	projectLink := `<a class="stretched-link" href="/select-project?name=payments&amp;next=index.html">payments</a>`
	assert.Contains(t, body, specLink, "titles should be escaped")
	assert.Contains(t, body, projectLink)
	assert.Contains(t, body, "<td>Gone spec</td>", "a deleted item has no link")
	assert.Equal(t, 2, strings.Count(body, `<tr class="row-link">`), "only rows with a link are clickable")
	assert.Contains(t, body, "<td>10 Dec 2026 09:30 UTC</td>")
	assert.Contains(t, body, `">deleted</span>`)
	assert.Less(t, strings.Index(body, "Gone spec"), strings.Index(body, specLink), "in the store's order")

	body = get(t, withCookie(h, &http.Cookie{Name: selectedProjectCookie, Value: "web"}), "/pulse.html").Body.String()
	assert.NotContains(t, body, specLink)
	assert.Contains(t, body, "No activity yet.")
}

func TestPulsePageErrors(t *testing.T) {
	body := get(t, newHandler(testAuthConfig, nil, nil, nil, nil, nil, nil, nil, nil), "/pulse.html").Body.String()
	assert.Contains(t, body, "Pulse needs a database (DATABASE_URL is not set).")

	h := newHandler(testAuthConfig, nil, nil, newFakeProjects(nil), nil, nil, nil, nil, fakeEventStore{})
	assert.Contains(t, get(t, h, "/pulse.html").Body.String(), "No projects yet.")

	h = newHandler(testAuthConfig, nil, nil, newFakeProjects(nil, "payments"), nil, nil, nil, nil, fakeEventStore{err: errors.New("boom")})
	body = get(t, h, "/pulse.html").Body.String()
	assert.Contains(t, body, "Could not load the project&#39;s activity, try again.")
	assert.NotContains(t, body, "boom")
}
