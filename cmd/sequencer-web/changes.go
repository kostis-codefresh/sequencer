package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// docRef points to a linked document: a change's epic or specs, or the
// changes that reference an epic or a spec.
type docRef struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// change is a markdown document. Every user can read every change; only
// its creator (Author) can change or delete it. It belongs to at most one
// epic (Epic, nil when unlinked) and links to any number of specs, all of
// its own project.
type change struct {
	ID        int64     `json:"id"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	Epic      *docRef   `json:"epic"`
	Specs     []docRef  `json:"specs"`
}

// changeStore holds the changes of all users.
type changeStore interface {
	// list returns the changes of project, or of every project when it
	// is "", newest first. Changes of inactive projects are never listed.
	list(ctx context.Context, project string) ([]change, error)
	// get returns errChangeNotFound for an unknown id.
	get(ctx context.Context, id int64) (change, error)
	// add creates a change owned by userID, who must exist in users, in
	// the active project of that name, linked to the epic epicID (none
	// when 0) and to the specs specIDs, which must belong to that project.
	add(ctx context.Context, userID int64, project, title, content string, epicID int64, specIDs []int64) (change, error)
	// remove deletes a change of userID's. It returns errChangeNotFound
	// for an unknown id and errNotChangeOwner for another user's change.
	remove(ctx context.Context, userID, id int64) error
	// update changes the fields given in c of a change of userID's, with
	// the errors of remove and of add's links.
	update(ctx context.Context, userID, id int64, c changeChanges) (change, error)
	// forEpic returns the changes linked to an epic, newest first.
	forEpic(ctx context.Context, epicID int64) ([]docRef, error)
	// forSpec returns the changes linked to a spec, newest first.
	forSpec(ctx context.Context, specID int64) ([]docRef, error)
}

var (
	errChangeNotFound = errors.New("change not found")
	errNotChangeOwner = errors.New("only the creator can change or delete a change")
)

// errInvalidChange is a change that cannot be created or updated; its
// message is returned to the caller.
type errInvalidChange struct{ msg string }

func (e errInvalidChange) Error() string { return e.msg }

func errNoEpic(id int64, project string) error {
	return errInvalidChange{fmt.Sprintf("epic %d not found in project %q", id, project)}
}

func errNoSpec(id int64, project string) error {
	return errInvalidChange{fmt.Sprintf("spec %d not found in project %q", id, project)}
}

// uniqueIDs drops repeated ids, keeping the first of each.
func uniqueIDs(ids []int64) []int64 {
	out := []int64{}
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func checkChange(project, title, content string) (string, error) {
	title = strings.TrimSpace(title)
	switch {
	case project == "":
		return "", errInvalidChange{"project is required"}
	case title == "":
		return "", errInvalidChange{"title is required"}
	case len(title) > maxTitleLen:
		return "", errInvalidChange{fmt.Sprintf("title is longer than %d bytes", maxTitleLen)}
	case strings.TrimSpace(content) == "":
		return "", errInvalidChange{"content is required"}
	}
	return title, nil
}

// changeChanges are the fields an update sets; nil fields keep their value.
// EpicID 0 unlinks the epic, and SpecIDs replaces every spec link (an empty
// list removes them all).
type changeChanges struct {
	Title   *string  `json:"title"`
	Content *string  `json:"content"`
	EpicID  *int64   `json:"epic_id"`
	SpecIDs *[]int64 `json:"spec_ids"`
}

// checkChangeChanges trims a new title, removes repeated spec ids and rejects
// blank fields and changes that set nothing.
func checkChangeChanges(c changeChanges) (changeChanges, error) {
	if c.Title == nil && c.Content == nil && c.EpicID == nil && c.SpecIDs == nil {
		return c, errInvalidChange{"nothing to update: give a title, content, epic_id or spec_ids"}
	}
	if c.Title != nil {
		title := strings.TrimSpace(*c.Title)
		switch {
		case title == "":
			return c, errInvalidChange{"title is required"}
		case len(title) > maxTitleLen:
			return c, errInvalidChange{fmt.Sprintf("title is longer than %d bytes", maxTitleLen)}
		}
		c.Title = &title
	}
	if c.Content != nil && strings.TrimSpace(*c.Content) == "" {
		return c, errInvalidChange{"content is required"}
	}
	if c.SpecIDs != nil {
		ids := uniqueIDs(*c.SpecIDs)
		c.SpecIDs = &ids
	}
	return c, nil
}

// pgChangeStore keeps changes in the changes table, and their spec links in
// change_specs. Every change also records an event (see events.go) in the
// same statement or transaction.
type pgChangeStore struct {
	pool *pgxpool.Pool
}

// querier is a pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// selectChanges reads changes with their epic and their specs, the specs as
// a JSON array of docRefs.
const selectChanges = `SELECT d.id, p.name, d.title, d.content, u.login, d.created_at, e.id, e.title,
		COALESCE((SELECT json_agg(json_build_object('id', s.id, 'title', s.title) ORDER BY s.id)
			FROM change_specs cs JOIN specs s ON s.id = cs.spec_id WHERE cs.change_id = d.id), '[]')
	FROM changes d JOIN users u ON u.id = d.user_id JOIN projects p ON p.id = d.project_id
	LEFT JOIN epics e ON e.id = d.epic_id`

func scanChange(row pgx.CollectableRow) (change, error) {
	var d change
	var epicID *int64
	var epicTitle *string
	err := row.Scan(&d.ID, &d.Project, &d.Title, &d.Content, &d.Author, &d.CreatedAt, &epicID, &epicTitle, &d.Specs)
	if epicID != nil && epicTitle != nil {
		d.Epic = &docRef{ID: *epicID, Title: *epicTitle}
	}
	return d, err
}

func scanDocRef(row pgx.CollectableRow) (docRef, error) {
	var d docRef
	err := row.Scan(&d.ID, &d.Title)
	return d, err
}

func (s pgChangeStore) list(ctx context.Context, project string) ([]change, error) {
	rows, _ := s.pool.Query(ctx, selectChanges+` WHERE p.active AND ($1 = '' OR p.name = $1)
		ORDER BY d.created_at DESC, d.id DESC`, project)
	return pgx.CollectRows(rows, scanChange)
}

func (s pgChangeStore) get(ctx context.Context, id int64) (change, error) {
	return getChange(ctx, s.pool, id)
}

func getChange(ctx context.Context, q querier, id int64) (change, error) {
	rows, _ := q.Query(ctx, selectChanges+` WHERE d.id = $1`, id)
	d, err := pgx.CollectExactlyOneRow(rows, scanChange)
	if errors.Is(err, pgx.ErrNoRows) {
		return change{}, errChangeNotFound
	}
	return d, err
}

// checkLinks tells whether the epic epicID (unless 0) and the specs specIDs
// belong to the project projectID, named project.
func checkLinks(ctx context.Context, tx pgx.Tx, projectID int64, project string, epicID int64, specIDs []int64) error {
	if epicID != 0 {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM epics WHERE id = $1 AND project_id = $2)`,
			epicID, projectID).Scan(&ok)
		if err != nil {
			return err
		}
		if !ok {
			return errNoEpic(epicID, project)
		}
	}
	if len(specIDs) == 0 {
		return nil
	}
	rows, _ := tx.Query(ctx, `SELECT id FROM specs WHERE id = ANY($1) AND project_id = $2`, specIDs, projectID)
	found, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range specIDs {
		if !slices.Contains(found, id) {
			return errNoSpec(id, project)
		}
	}
	return nil
}

// linkSpecs replaces the spec links of the change id with specIDs.
func linkSpecs(ctx context.Context, tx pgx.Tx, id int64, specIDs []int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM change_specs WHERE change_id = $1`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO change_specs (change_id, spec_id) SELECT $1, unnest($2::bigint[])`, id, specIDs)
	return err
}

func (s pgChangeStore) add(ctx context.Context, userID int64, project, title, content string, epicID int64, specIDs []int64) (change, error) {
	title, err := checkChange(project, title, content)
	if err != nil {
		return change{}, err
	}
	specIDs = uniqueIDs(specIDs)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return change{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var projectID int64
	err = tx.QueryRow(ctx, `SELECT id FROM projects WHERE name = $1 AND active`, project).Scan(&projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return change{}, errUnknownProject(project)
	}
	if err != nil {
		return change{}, err
	}
	if err := checkLinks(ctx, tx, projectID, project, epicID, specIDs); err != nil {
		return change{}, err
	}
	var id int64
	err = tx.QueryRow(ctx,
		`WITH d AS (
			INSERT INTO changes (user_id, project_id, epic_id, title, content)
			VALUES ($1, $2, NULLIF($3::bigint, 0), $4, $5)
			RETURNING id, user_id, project_id, title
		), e AS (
			INSERT INTO events (user_id, project_id, kind, action, item_id, title)
			SELECT user_id, project_id, 'change', 'created', id, title FROM d
		)
		SELECT id FROM d`,
		userID, projectID, epicID, title, content).Scan(&id)
	if err != nil {
		return change{}, err
	}
	if err := linkSpecs(ctx, tx, id, specIDs); err != nil {
		return change{}, err
	}
	d, err := getChange(ctx, tx, id)
	if err != nil {
		return change{}, err
	}
	return d, tx.Commit(ctx)
}

func (s pgChangeStore) remove(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx,
		`WITH d AS (
			DELETE FROM changes WHERE id = $1 AND user_id = $2
			RETURNING user_id, project_id, id, title
		)
		INSERT INTO events (user_id, project_id, kind, action, item_id, title)
		SELECT user_id, project_id, 'change', 'deleted', id, title FROM d`,
		id, userID)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM changes WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errNotChangeOwner
	}
	return errChangeNotFound
}

func (s pgChangeStore) update(ctx context.Context, userID, id int64, c changeChanges) (change, error) {
	c, err := checkChangeChanges(c)
	if err != nil {
		return change{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return change{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var owner, projectID int64
	var project string
	err = tx.QueryRow(ctx,
		`SELECT d.user_id, d.project_id, p.name FROM changes d JOIN projects p ON p.id = d.project_id
		WHERE d.id = $1 FOR UPDATE OF d`, id).Scan(&owner, &projectID, &project)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return change{}, errChangeNotFound
	case err != nil:
		return change{}, err
	case owner != userID:
		return change{}, errNotChangeOwner
	}
	var epicID int64
	if c.EpicID != nil {
		epicID = *c.EpicID
	}
	var specIDs []int64
	if c.SpecIDs != nil {
		specIDs = *c.SpecIDs
	}
	if err := checkLinks(ctx, tx, projectID, project, epicID, specIDs); err != nil {
		return change{}, err
	}
	_, err = tx.Exec(ctx,
		`WITH d AS (
			UPDATE changes SET title = COALESCE($2, title), content = COALESCE($3, content),
				epic_id = CASE WHEN $4::bigint IS NULL THEN epic_id ELSE NULLIF($4::bigint, 0) END
			WHERE id = $1
			RETURNING id, user_id, project_id, title
		)
		INSERT INTO events (user_id, project_id, kind, action, item_id, title)
		SELECT user_id, project_id, 'change', 'updated', id, title FROM d`,
		id, c.Title, c.Content, c.EpicID)
	if err != nil {
		return change{}, err
	}
	if c.SpecIDs != nil {
		if err := linkSpecs(ctx, tx, id, specIDs); err != nil {
			return change{}, err
		}
	}
	d, err := getChange(ctx, tx, id)
	if err != nil {
		return change{}, err
	}
	return d, tx.Commit(ctx)
}

func (s pgChangeStore) forEpic(ctx context.Context, epicID int64) ([]docRef, error) {
	rows, _ := s.pool.Query(ctx, `SELECT id, title FROM changes WHERE epic_id = $1
		ORDER BY created_at DESC, id DESC`, epicID)
	return pgx.CollectRows(rows, scanDocRef)
}

func (s pgChangeStore) forSpec(ctx context.Context, specID int64) ([]docRef, error) {
	rows, _ := s.pool.Query(ctx, `SELECT d.id, d.title FROM changes d JOIN change_specs cs ON cs.change_id = d.id
		WHERE cs.spec_id = $1 ORDER BY d.created_at DESC, d.id DESC`, specID)
	return pgx.CollectRows(rows, scanDocRef)
}

// addChangeAPIRoutes adds the change routes that need an API key.
func addChangeAPIRoutes(mux *http.ServeMux, changes changeStore) {
	mux.HandleFunc("POST /api/changes", withChanges(changes, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Project string  `json:"project"`
			Title   string  `json:"title"`
			Content string  `json:"content"`
			EpicID  int64   `json:"epic_id"`
			SpecIDs []int64 `json:"spec_ids"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		d, err := changes.add(r.Context(), apiUser(r), req.Project, req.Title, req.Content, req.EpicID, req.SpecIDs)
		var invalid errInvalidChange
		var unknown errInvalidProject
		switch {
		case errors.As(err, &unknown):
			writeError(w, http.StatusBadRequest, unknown.Error())
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case err != nil:
			log.Printf("creating a change: %v", err)
			writeError(w, http.StatusInternalServerError, "could not create the change, try again")
		default:
			w.Header().Set("Location", "/api/changes/"+strconv.FormatInt(d.ID, 10))
			writeJSON(w, http.StatusCreated, d)
		}
	}))

	mux.HandleFunc("PATCH /api/changes/{id}", withChanges(changes, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errChangeNotFound.Error())
			return
		}
		var c changeChanges
		if !decodeJSON(w, r, &c) {
			return
		}
		d, err := changes.update(r.Context(), apiUser(r), id, c)
		var invalid errInvalidChange
		switch {
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case errors.Is(err, errChangeNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNotChangeOwner):
			writeError(w, http.StatusForbidden, err.Error())
		case err != nil:
			log.Printf("updating a change: %v", err)
			writeError(w, http.StatusInternalServerError, "could not update the change, try again")
		default:
			writeJSON(w, http.StatusOK, d)
		}
	}))

	mux.HandleFunc("DELETE /api/changes/{id}", withChanges(changes, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errChangeNotFound.Error())
			return
		}
		err = changes.remove(r.Context(), apiUser(r), id)
		switch {
		case errors.Is(err, errChangeNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNotChangeOwner):
			writeError(w, http.StatusForbidden, err.Error())
		case err != nil:
			log.Printf("deleting a change: %v", err)
			writeError(w, http.StatusInternalServerError, "could not delete the change, try again")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
}

// registerPublicChangeRoutes adds the change routes that need no API key:
// every change is readable by everyone. Their patterns are more specific
// than the "/api/" catch-all, so requireAPIKey never sees these requests.
func registerPublicChangeRoutes(mux *http.ServeMux, changes changeStore) {
	mux.HandleFunc("GET /api/changes", withChanges(changes, func(w http.ResponseWriter, r *http.Request) {
		list, err := changes.list(r.Context(), r.FormValue("project"))
		if err != nil {
			log.Printf("listing changes: %v", err)
			writeError(w, http.StatusInternalServerError, "could not list changes, try again")
			return
		}
		writeJSON(w, http.StatusOK, map[string][]change{"changes": list})
	}))

	mux.HandleFunc("GET /api/changes/{id}", withChanges(changes, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errChangeNotFound.Error())
			return
		}
		d, err := changes.get(r.Context(), id)
		switch {
		case errors.Is(err, errChangeNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case err != nil:
			log.Printf("getting a change: %v", err)
			writeError(w, http.StatusInternalServerError, "could not get the change, try again")
		default:
			writeJSON(w, http.StatusOK, d)
		}
	}))
}

// withChanges answers 503 when there is no change store (no database).
func withChanges(changes changeStore, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if changes == nil {
			writeError(w, http.StatusServiceUnavailable, "changes need a database")
			return
		}
		next(w, r)
	}
}

// changesSection fills data with the selected project's changes, for the
// list page, or with why they cannot be shown.
func changesSection(r *http.Request, changes changeStore, data *pageData) {
	switch {
	case changes == nil:
		data.Error = "Changes need a database (DATABASE_URL is not set)."
		return
	case data.Project == nil:
		data.Error = data.whyNoProject()
		return
	}
	list, err := changes.list(r.Context(), data.Project.Name)
	if err != nil {
		log.Printf("listing changes: %v", err)
		data.Error = "Could not load changes, try again."
		return
	}
	data.Changes = list
}

// registerChangePages adds the page showing one change, /changes/{id}.
// page returns the data every page gets; execute renders a template.
func registerChangePages(mux *http.ServeMux, changes changeStore,
	page func(r *http.Request, name string) pageData, execute func(http.ResponseWriter, string, pageData),
) {
	mux.HandleFunc("GET /changes/{id}", func(w http.ResponseWriter, r *http.Request) {
		if changes == nil {
			http.Error(w, "Changes need a database (DATABASE_URL is not set).", http.StatusServiceUnavailable)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		d, err := changes.get(r.Context(), id)
		switch {
		case errors.Is(err, errChangeNotFound):
			http.NotFound(w, r)
		case err != nil:
			log.Printf("getting a change: %v", err)
			http.Error(w, "Could not load the change, try again.", http.StatusInternalServerError)
		default:
			// The list page's name keeps "Changes" highlighted in the sidebar.
			data := page(r, "changes.html")
			data.Change = &d
			data.Content = renderMarkdown(d.Content)
			execute(w, "change.tmpl", data)
		}
	})
}
