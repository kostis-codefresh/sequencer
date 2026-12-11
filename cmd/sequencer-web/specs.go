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

// spec is a markdown document. Every user can read every spec; only
// its creator (Author) can delete it. It belongs to at most one epic of its
// project (Epic, nil when unlinked).
type spec struct {
	ID        int64     `json:"id"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	Epic      *docRef   `json:"epic"`
}

// specStore holds the specs of all users.
type specStore interface {
	// list returns the specs of project, or of every project when it
	// is "", newest first. Specs of inactive projects are never listed.
	list(ctx context.Context, project string) ([]spec, error)
	// get returns errSpecNotFound for an unknown id.
	get(ctx context.Context, id int64) (spec, error)
	// add creates a spec owned by userID, who must exist in users, in
	// the active project of that name, in the epic epicID of that project
	// (none when 0).
	add(ctx context.Context, userID int64, project, title, content string, epicID int64) (spec, error)
	// remove deletes a spec of userID's. It returns errSpecNotFound
	// for an unknown id and errNotSpecOwner for another user's spec.
	remove(ctx context.Context, userID, id int64) error
	// update changes the fields given in c of a spec of userID's, with
	// the errors of remove and of add's epic.
	update(ctx context.Context, userID, id int64, c specChanges) (spec, error)
	// forEpic returns the specs of an epic, newest first.
	forEpic(ctx context.Context, epicID int64) ([]docRef, error)
}

var (
	errSpecNotFound = errors.New("spec not found")
	errNotSpecOwner = errors.New("only the creator can change or delete a spec")
)

// errInvalidSpec is a spec that cannot be created; its message is
// returned to the caller.
type errInvalidSpec struct{ msg string }

func (e errInvalidSpec) Error() string { return e.msg }

func errNoSpecEpic(id int64, project string) error {
	return errInvalidSpec{fmt.Sprintf("epic %d not found in project %q", id, project)}
}

func checkSpec(project, title, content string) (string, error) {
	title = strings.TrimSpace(title)
	switch {
	case project == "":
		return "", errInvalidSpec{"project is required"}
	case title == "":
		return "", errInvalidSpec{"title is required"}
	case len(title) > maxTitleLen:
		return "", errInvalidSpec{fmt.Sprintf("title is longer than %d bytes", maxTitleLen)}
	case strings.TrimSpace(content) == "":
		return "", errInvalidSpec{"content is required"}
	}
	return title, nil
}

// specChanges are the fields an update sets; nil fields keep their value.
// EpicID 0 unlinks the epic.
type specChanges struct {
	Title   *string `json:"title"`
	Content *string `json:"content"`
	EpicID  *int64  `json:"epic_id"`
}

// checkSpecChanges trims a new title and rejects blank fields and changes
// that set nothing.
func checkSpecChanges(c specChanges) (specChanges, error) {
	if c.Title == nil && c.Content == nil && c.EpicID == nil {
		return c, errInvalidSpec{"nothing to update: give a title, content or epic_id"}
	}
	if c.Title != nil {
		title := strings.TrimSpace(*c.Title)
		switch {
		case title == "":
			return c, errInvalidSpec{"title is required"}
		case len(title) > maxTitleLen:
			return c, errInvalidSpec{fmt.Sprintf("title is longer than %d bytes", maxTitleLen)}
		}
		c.Title = &title
	}
	if c.Content != nil && strings.TrimSpace(*c.Content) == "" {
		return c, errInvalidSpec{"content is required"}
	}
	return c, nil
}

// pgSpecStore keeps specs in the specs table. Every change also records an
// event (see events.go) in the same statement.
type pgSpecStore struct {
	pool *pgxpool.Pool
}

const selectSpecs = `SELECT d.id, p.name, d.title, d.content, u.login, d.created_at, e.id, e.title
	FROM specs d JOIN users u ON u.id = d.user_id JOIN projects p ON p.id = d.project_id
	LEFT JOIN epics e ON e.id = d.epic_id`

func scanSpec(row pgx.CollectableRow) (spec, error) {
	var d spec
	var epicID *int64
	var epicTitle *string
	err := row.Scan(&d.ID, &d.Project, &d.Title, &d.Content, &d.Author, &d.CreatedAt, &epicID, &epicTitle)
	if epicID != nil && epicTitle != nil {
		d.Epic = &docRef{ID: *epicID, Title: *epicTitle}
	}
	return d, err
}

func (s pgSpecStore) list(ctx context.Context, project string) ([]spec, error) {
	rows, _ := s.pool.Query(ctx, selectSpecs+` WHERE p.active AND ($1 = '' OR p.name = $1)
		ORDER BY d.created_at DESC, d.id DESC`, project)
	return pgx.CollectRows(rows, scanSpec)
}

func (s pgSpecStore) get(ctx context.Context, id int64) (spec, error) {
	rows, _ := s.pool.Query(ctx, selectSpecs+` WHERE d.id = $1`, id)
	d, err := pgx.CollectExactlyOneRow(rows, scanSpec)
	if errors.Is(err, pgx.ErrNoRows) {
		return spec{}, errSpecNotFound
	}
	return d, err
}

func (s pgSpecStore) add(ctx context.Context, userID int64, project, title, content string, epicID int64) (spec, error) {
	title, err := checkSpec(project, title, content)
	if err != nil {
		return spec{}, err
	}
	// The insert matches no row for an unknown project, or for an epic of
	// another project.
	rows, _ := s.pool.Query(ctx,
		`WITH d AS (
			INSERT INTO specs (user_id, project_id, epic_id, title, content)
			SELECT $1, p.id, NULLIF($5::bigint, 0), $3, $4 FROM projects p
			WHERE p.name = $2 AND p.active
				AND ($5 = 0 OR EXISTS (SELECT 1 FROM epics WHERE id = $5 AND project_id = p.id))
			RETURNING id, user_id, project_id, epic_id, title, content, created_at
		), e AS (
			INSERT INTO events (user_id, project_id, kind, action, item_id, title)
			SELECT user_id, project_id, 'spec', 'created', id, title FROM d
		)
		SELECT d.id, p.name, d.title, d.content, u.login, d.created_at, ep.id, ep.title
		FROM d JOIN users u ON u.id = d.user_id JOIN projects p ON p.id = d.project_id
		LEFT JOIN epics ep ON ep.id = d.epic_id`,
		userID, project, title, content, epicID)
	d, err := pgx.CollectExactlyOneRow(rows, scanSpec)
	if !errors.Is(err, pgx.ErrNoRows) {
		return d, err
	}
	var known bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE name = $1 AND active)`, project).Scan(&known); err != nil {
		return spec{}, err
	}
	if !known {
		return spec{}, errUnknownProject(project)
	}
	return spec{}, errNoSpecEpic(epicID, project)
}

func (s pgSpecStore) remove(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx,
		`WITH d AS (
			DELETE FROM specs WHERE id = $1 AND user_id = $2
			RETURNING user_id, project_id, id, title
		)
		INSERT INTO events (user_id, project_id, kind, action, item_id, title)
		SELECT user_id, project_id, 'spec', 'deleted', id, title FROM d`,
		id, userID)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	return s.whyNotChanged(ctx, userID, id, 0)
}

func (s pgSpecStore) update(ctx context.Context, userID, id int64, c specChanges) (spec, error) {
	c, err := checkSpecChanges(c)
	if err != nil {
		return spec{}, err
	}
	// The update matches no row for an epic of another project, as for
	// another user's spec.
	rows, _ := s.pool.Query(ctx,
		`WITH d AS (
			UPDATE specs SET title = COALESCE($3, title), content = COALESCE($4, content),
				epic_id = CASE WHEN $5::bigint IS NULL THEN epic_id ELSE NULLIF($5::bigint, 0) END
			WHERE id = $1 AND user_id = $2
				AND (COALESCE($5, 0) = 0 OR EXISTS (SELECT 1 FROM epics e WHERE e.id = $5 AND e.project_id = specs.project_id))
			RETURNING id, user_id, project_id, epic_id, title, content, created_at
		), e AS (
			INSERT INTO events (user_id, project_id, kind, action, item_id, title)
			SELECT user_id, project_id, 'spec', 'updated', id, title FROM d
		)
		SELECT d.id, p.name, d.title, d.content, u.login, d.created_at, ep.id, ep.title
		FROM d JOIN users u ON u.id = d.user_id JOIN projects p ON p.id = d.project_id
		LEFT JOIN epics ep ON ep.id = d.epic_id`,
		id, userID, c.Title, c.Content, c.EpicID)
	d, err := pgx.CollectExactlyOneRow(rows, scanSpec)
	if errors.Is(err, pgx.ErrNoRows) {
		var epicID int64
		if c.EpicID != nil {
			epicID = *c.EpicID
		}
		return spec{}, s.whyNotChanged(ctx, userID, id, epicID)
	}
	return d, err
}

// whyNotChanged tells why an update or remove of id by userID matched no row:
// another user's spec, none at all, or else the epic epicID of another project.
func (s pgSpecStore) whyNotChanged(ctx context.Context, userID, id, epicID int64) error {
	var owner int64
	var project string
	err := s.pool.QueryRow(ctx, `SELECT d.user_id, p.name FROM specs d JOIN projects p ON p.id = d.project_id
		WHERE d.id = $1`, id).Scan(&owner, &project)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return errSpecNotFound
	case err != nil:
		return err
	case owner != userID:
		return errNotSpecOwner
	}
	return errNoSpecEpic(epicID, project)
}

func (s pgSpecStore) forEpic(ctx context.Context, epicID int64) ([]docRef, error) {
	rows, _ := s.pool.Query(ctx, `SELECT id, title FROM specs WHERE epic_id = $1
		ORDER BY created_at DESC, id DESC`, epicID)
	return pgx.CollectRows(rows, scanDocRef)
}

// addSpecAPIRoutes adds the spec routes that need an API key.
func addSpecAPIRoutes(mux *http.ServeMux, specs specStore) {
	mux.HandleFunc("POST /api/specs", withSpecs(specs, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Project string `json:"project"`
			Title   string `json:"title"`
			Content string `json:"content"`
			EpicID  int64  `json:"epic_id"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		d, err := specs.add(r.Context(), apiUser(r), req.Project, req.Title, req.Content, req.EpicID)
		var invalid errInvalidSpec
		var unknown errInvalidProject
		switch {
		case errors.As(err, &unknown):
			writeError(w, http.StatusBadRequest, unknown.Error())
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case err != nil:
			log.Printf("creating a spec: %v", err)
			writeError(w, http.StatusInternalServerError, "could not create the spec, try again")
		default:
			w.Header().Set("Location", "/api/specs/"+strconv.FormatInt(d.ID, 10))
			writeJSON(w, http.StatusCreated, d)
		}
	}))

	mux.HandleFunc("PATCH /api/specs/{id}", withSpecs(specs, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errSpecNotFound.Error())
			return
		}
		var c specChanges
		if !decodeJSON(w, r, &c) {
			return
		}
		d, err := specs.update(r.Context(), apiUser(r), id, c)
		var invalid errInvalidSpec
		switch {
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case errors.Is(err, errSpecNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNotSpecOwner):
			writeError(w, http.StatusForbidden, err.Error())
		case err != nil:
			log.Printf("updating a spec: %v", err)
			writeError(w, http.StatusInternalServerError, "could not update the spec, try again")
		default:
			writeJSON(w, http.StatusOK, d)
		}
	}))

	mux.HandleFunc("DELETE /api/specs/{id}", withSpecs(specs, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errSpecNotFound.Error())
			return
		}
		err = specs.remove(r.Context(), apiUser(r), id)
		switch {
		case errors.Is(err, errSpecNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNotSpecOwner):
			writeError(w, http.StatusForbidden, err.Error())
		case err != nil:
			log.Printf("deleting a spec: %v", err)
			writeError(w, http.StatusInternalServerError, "could not delete the spec, try again")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
}

// registerPublicSpecRoutes adds the spec routes that need no API key:
// every spec is readable by everyone. Their patterns are more specific
// than the "/api/" catch-all, so requireAPIKey never sees these requests.
func registerPublicSpecRoutes(mux *http.ServeMux, specs specStore) {
	mux.HandleFunc("GET /api/specs", withSpecs(specs, func(w http.ResponseWriter, r *http.Request) {
		list, err := specs.list(r.Context(), r.FormValue("project"))
		if err != nil {
			log.Printf("listing specs: %v", err)
			writeError(w, http.StatusInternalServerError, "could not list specs, try again")
			return
		}
		writeJSON(w, http.StatusOK, map[string][]spec{"specs": list})
	}))

	mux.HandleFunc("GET /api/specs/{id}", withSpecs(specs, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errSpecNotFound.Error())
			return
		}
		d, err := specs.get(r.Context(), id)
		switch {
		case errors.Is(err, errSpecNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case err != nil:
			log.Printf("getting a spec: %v", err)
			writeError(w, http.StatusInternalServerError, "could not get the spec, try again")
		default:
			writeJSON(w, http.StatusOK, d)
		}
	}))
}

// withSpecs answers 503 when there is no spec store (no database).
func withSpecs(specs specStore, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if specs == nil {
			writeError(w, http.StatusServiceUnavailable, "specs need a database")
			return
		}
		next(w, r)
	}
}

// specsSection fills data with the selected project's specs, for the
// list page, or with why they cannot be shown.
func specsSection(r *http.Request, specs specStore, data *pageData) {
	switch {
	case specs == nil:
		data.Error = "Specs need a database (DATABASE_URL is not set)."
		return
	case data.Project == nil:
		data.Error = data.whyNoProject()
		return
	}
	list, err := specs.list(r.Context(), data.Project.Name)
	if err != nil {
		log.Printf("listing specs: %v", err)
		data.Error = "Could not load specs, try again."
		return
	}
	data.Specs = list
}

// registerSpecPages adds the page showing one spec, /specs/{id}.
// It lists the changes linked to the spec when changes is not nil.
// page returns the data every page gets; execute renders a template.
func registerSpecPages(mux *http.ServeMux, specs specStore, changes changeStore,
	page func(r *http.Request, name string) pageData, execute func(http.ResponseWriter, string, pageData),
) {
	mux.HandleFunc("GET /specs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if specs == nil {
			http.Error(w, "Specs need a database (DATABASE_URL is not set).", http.StatusServiceUnavailable)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		d, err := specs.get(r.Context(), id)
		var linked []docRef
		if err == nil && changes != nil {
			linked, err = changes.forSpec(r.Context(), id)
		}
		switch {
		case errors.Is(err, errSpecNotFound):
			http.NotFound(w, r)
		case err != nil:
			log.Printf("getting a spec: %v", err)
			http.Error(w, "Could not load the spec, try again.", http.StatusInternalServerError)
		default:
			// The list page's name keeps "Specs" highlighted in the sidebar.
			data := page(r, "specs.html")
			data.Spec = &d
			data.LinkedChanges = linked
			data.Content = renderMarkdown(d.Content)
			execute(w, "spec.tmpl", data)
		}
	})
}
