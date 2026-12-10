package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// epic is a markdown document. Every user can read every epic; only
// its creator (Author) can delete it.
type epic struct {
	ID        int64     `json:"id"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

// epicStore holds the epics of all users.
type epicStore interface {
	// list returns the epics of project, or of every project when it
	// is "", newest first. Epics of inactive projects are never listed.
	list(ctx context.Context, project string) ([]epic, error)
	// get returns errEpicNotFound for an unknown id.
	get(ctx context.Context, id int64) (epic, error)
	// add creates an epic owned by userID, who must exist in users, in
	// the active project of that name.
	add(ctx context.Context, userID int64, project, title, content string) (epic, error)
	// remove deletes an epic of userID's. It returns errEpicNotFound
	// for an unknown id and errNotEpicOwner for another user's epic.
	remove(ctx context.Context, userID, id int64) error
}

var (
	errEpicNotFound = errors.New("epic not found")
	errNotEpicOwner = errors.New("only the creator can delete an epic")
)

// errInvalidEpic is an epic that cannot be created; its message is
// returned to the caller.
type errInvalidEpic struct{ msg string }

func (e errInvalidEpic) Error() string { return e.msg }

func checkEpic(project, title, content string) (string, error) {
	title = strings.TrimSpace(title)
	switch {
	case project == "":
		return "", errInvalidEpic{"project is required"}
	case title == "":
		return "", errInvalidEpic{"title is required"}
	case len(title) > maxTitleLen:
		return "", errInvalidEpic{fmt.Sprintf("title is longer than %d bytes", maxTitleLen)}
	case strings.TrimSpace(content) == "":
		return "", errInvalidEpic{"content is required"}
	}
	return title, nil
}

// pgEpicStore keeps epics in the epics table.
type pgEpicStore struct {
	pool *pgxpool.Pool
}

const selectEpics = `SELECT d.id, p.name, d.title, d.content, u.login, d.created_at
	FROM epics d JOIN users u ON u.id = d.user_id JOIN projects p ON p.id = d.project_id`

func scanEpic(row pgx.CollectableRow) (epic, error) {
	var d epic
	err := row.Scan(&d.ID, &d.Project, &d.Title, &d.Content, &d.Author, &d.CreatedAt)
	return d, err
}

func (s pgEpicStore) list(ctx context.Context, project string) ([]epic, error) {
	rows, _ := s.pool.Query(ctx, selectEpics+` WHERE p.active AND ($1 = '' OR p.name = $1)
		ORDER BY d.created_at DESC, d.id DESC`, project)
	return pgx.CollectRows(rows, scanEpic)
}

func (s pgEpicStore) get(ctx context.Context, id int64) (epic, error) {
	rows, _ := s.pool.Query(ctx, selectEpics+` WHERE d.id = $1`, id)
	d, err := pgx.CollectExactlyOneRow(rows, scanEpic)
	if errors.Is(err, pgx.ErrNoRows) {
		return epic{}, errEpicNotFound
	}
	return d, err
}

func (s pgEpicStore) add(ctx context.Context, userID int64, project, title, content string) (epic, error) {
	title, err := checkEpic(project, title, content)
	if err != nil {
		return epic{}, err
	}
	rows, _ := s.pool.Query(ctx,
		`WITH d AS (
			INSERT INTO epics (user_id, project_id, title, content)
			SELECT $1, p.id, $3, $4 FROM projects p WHERE p.name = $2 AND p.active
			RETURNING id, user_id, project_id, title, content, created_at
		)
		SELECT d.id, p.name, d.title, d.content, u.login, d.created_at
		FROM d JOIN users u ON u.id = d.user_id JOIN projects p ON p.id = d.project_id`,
		userID, project, title, content)
	d, err := pgx.CollectExactlyOneRow(rows, scanEpic)
	if errors.Is(err, pgx.ErrNoRows) {
		return epic{}, errUnknownProject(project)
	}
	return d, err
}

func (s pgEpicStore) remove(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM epics WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM epics WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errNotEpicOwner
	}
	return errEpicNotFound
}

// addEpicAPIRoutes adds the epic routes that need an API key.
func addEpicAPIRoutes(mux *http.ServeMux, epics epicStore) {
	mux.HandleFunc("POST /api/epics", withEpics(epics, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Project string `json:"project"`
			Title   string `json:"title"`
			Content string `json:"content"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		d, err := epics.add(r.Context(), apiUser(r), req.Project, req.Title, req.Content)
		var invalid errInvalidEpic
		var unknown errInvalidProject
		switch {
		case errors.As(err, &unknown):
			writeError(w, http.StatusBadRequest, unknown.Error())
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case err != nil:
			log.Printf("creating an epic: %v", err)
			writeError(w, http.StatusInternalServerError, "could not create the epic, try again")
		default:
			w.Header().Set("Location", "/api/epics/"+strconv.FormatInt(d.ID, 10))
			writeJSON(w, http.StatusCreated, d)
		}
	}))

	mux.HandleFunc("DELETE /api/epics/{id}", withEpics(epics, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errEpicNotFound.Error())
			return
		}
		err = epics.remove(r.Context(), apiUser(r), id)
		switch {
		case errors.Is(err, errEpicNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNotEpicOwner):
			writeError(w, http.StatusForbidden, err.Error())
		case err != nil:
			log.Printf("deleting an epic: %v", err)
			writeError(w, http.StatusInternalServerError, "could not delete the epic, try again")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
}

// registerPublicEpicRoutes adds the epic routes that need no API key:
// every epic is readable by everyone. Their patterns are more specific
// than the "/api/" catch-all, so requireAPIKey never sees these requests.
func registerPublicEpicRoutes(mux *http.ServeMux, epics epicStore) {
	mux.HandleFunc("GET /api/epics", withEpics(epics, func(w http.ResponseWriter, r *http.Request) {
		list, err := epics.list(r.Context(), r.FormValue("project"))
		if err != nil {
			log.Printf("listing epics: %v", err)
			writeError(w, http.StatusInternalServerError, "could not list epics, try again")
			return
		}
		writeJSON(w, http.StatusOK, map[string][]epic{"epics": list})
	}))

	mux.HandleFunc("GET /api/epics/{id}", withEpics(epics, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errEpicNotFound.Error())
			return
		}
		d, err := epics.get(r.Context(), id)
		switch {
		case errors.Is(err, errEpicNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case err != nil:
			log.Printf("getting an epic: %v", err)
			writeError(w, http.StatusInternalServerError, "could not get the epic, try again")
		default:
			writeJSON(w, http.StatusOK, d)
		}
	}))
}

// withEpics answers 503 when there is no epic store (no database).
func withEpics(epics epicStore, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if epics == nil {
			writeError(w, http.StatusServiceUnavailable, "epics need a database")
			return
		}
		next(w, r)
	}
}

// epicsSection fills data with the selected project's epics, for the
// list page, or with why they cannot be shown.
func epicsSection(r *http.Request, epics epicStore, data *pageData) {
	switch {
	case epics == nil:
		data.Error = "Epics need a database (DATABASE_URL is not set)."
		return
	case data.Project == nil:
		data.Error = noProjects
		return
	}
	list, err := epics.list(r.Context(), data.Project.Name)
	if err != nil {
		log.Printf("listing epics: %v", err)
		data.Error = "Could not load epics, try again."
		return
	}
	data.Epics = list
}

// registerEpicPages adds the page showing one epic, /epics/{id}.
// page returns the data every page gets; execute renders a template.
func registerEpicPages(mux *http.ServeMux, epics epicStore,
	page func(r *http.Request, name string) pageData, execute func(http.ResponseWriter, string, pageData),
) {
	mux.HandleFunc("GET /epics/{id}", func(w http.ResponseWriter, r *http.Request) {
		if epics == nil {
			http.Error(w, "Epics need a database (DATABASE_URL is not set).", http.StatusServiceUnavailable)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		d, err := epics.get(r.Context(), id)
		switch {
		case errors.Is(err, errEpicNotFound):
			http.NotFound(w, r)
		case err != nil:
			log.Printf("getting an epic: %v", err)
			http.Error(w, "Could not load the epic, try again.", http.StatusInternalServerError)
		default:
			// The list page's name keeps "Epics" highlighted in the sidebar.
			data := page(r, "epics.html")
			data.Epic = &d
			data.Content = renderMarkdown(d.Content)
			execute(w, "epic.tmpl", data)
		}
	})
}
