package main

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// event is one entry of a project's history, shown on the Pulse page: Author
// created, updated or deleted (Action) a project, decision, spec, epic or change
// (Kind). The stores record events as they change their tables.
type event struct {
	ID     int64
	Kind   string // "project", "decision", "spec", "epic" or "change"
	Action string // "created", "updated" or "deleted"
	ItemID int64
	// Title is the item's title, or the project's name, when the event happened.
	Title string
	// Project is the project's current name.
	Project   string
	Author    string
	CreatedAt time.Time
	// Live tells whether the item still exists.
	Live bool
}

// Href is the page of the event's item, or "" when the item is gone. A
// project has no page of its own: its link selects it and opens the overview.
func (e event) Href() string {
	if e.Action == "deleted" || !e.Live {
		return ""
	}
	if e.Kind == "project" {
		return "/select-project?name=" + url.QueryEscape(e.Project) + "&next=index.html"
	}
	return e.Kind + "s/" + strconv.FormatInt(e.ItemID, 10)
}

// eventStore reads the events of all projects.
type eventStore interface {
	// list returns the newest maxEvents events of the active project of that
	// name, newest first.
	list(ctx context.Context, project string) ([]event, error)
}

// maxEvents is how many events the Pulse page shows.
const maxEvents = 200

// pgEventStore reads the events table.
type pgEventStore struct {
	pool *pgxpool.Pool
}

func (s pgEventStore) list(ctx context.Context, project string) ([]event, error) {
	rows, _ := s.pool.Query(ctx,
		`SELECT e.id, e.kind, e.action, e.item_id, e.title, p.name, u.login, e.created_at,
			CASE e.kind
				WHEN 'decision' THEN EXISTS (SELECT 1 FROM decisions WHERE id = e.item_id)
				WHEN 'spec' THEN EXISTS (SELECT 1 FROM specs WHERE id = e.item_id)
				WHEN 'epic' THEN EXISTS (SELECT 1 FROM epics WHERE id = e.item_id)
				WHEN 'change' THEN EXISTS (SELECT 1 FROM changes WHERE id = e.item_id)
				ELSE p.active
			END
		FROM events e JOIN users u ON u.id = e.user_id JOIN projects p ON p.id = e.project_id
		WHERE p.active AND p.name = $1
		ORDER BY e.created_at DESC, e.id DESC
		LIMIT $2`, project, maxEvents)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (event, error) {
		var e event
		err := row.Scan(&e.ID, &e.Kind, &e.Action, &e.ItemID, &e.Title, &e.Project, &e.Author, &e.CreatedAt, &e.Live)
		return e, err
	})
}

// eventsSection fills data with the selected project's events, for the Pulse
// page, or with why they cannot be shown.
func eventsSection(r *http.Request, events eventStore, data *pageData) {
	switch {
	case events == nil:
		data.Error = "Pulse needs a database (DATABASE_URL is not set)."
		return
	case data.Project == nil:
		data.Error = data.whyNoProject()
		return
	}
	list, err := events.list(r.Context(), data.Project.Name)
	if err != nil {
		log.Printf("listing events: %v", err)
		data.Error = "Could not load the project's activity, try again."
		return
	}
	data.Events = list
}
