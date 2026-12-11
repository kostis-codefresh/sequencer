package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// project groups decisions, specs and epics. Every user can read every
// project; only its creator (Author) can change or delete it. Description,
// RepoURL and Website are optional free text.
type project struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	RepoURL     string    `json:"repo_url"`
	Website     string    `json:"website"`
	Author      string    `json:"author"`
	CreatedAt   time.Time `json:"created_at"`
}

// projectChanges are the fields an update sets; nil fields keep their value.
type projectChanges struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	RepoURL     *string `json:"repo_url"`
	Website     *string `json:"website"`
}

// projectStore holds the projects of all users. Deleted projects are only
// marked inactive: no method returns them, and their names can be reused.
type projectStore interface {
	// list returns every active project, by name.
	list(ctx context.Context) ([]project, error)
	// get returns errProjectNotFound for an unknown name.
	get(ctx context.Context, name string) (project, error)
	// add creates a project owned by userID, who must exist in users, from
	// p's Name, Description, RepoURL and Website.
	add(ctx context.Context, userID int64, p project) (project, error)
	// update changes a project of userID's. It returns errProjectNotFound
	// for an unknown name and errNotProjectOwner for another user's project.
	update(ctx context.Context, userID int64, name string, c projectChanges) (project, error)
	// remove marks a project of userID's inactive, with the errors of update.
	remove(ctx context.Context, userID int64, name string) error
}

var (
	errProjectNotFound = errors.New("project not found")
	errNotProjectOwner = errors.New("only the creator can change or delete a project")
)

// errInvalidProject is a project that cannot be created or changed; its
// message is returned to the caller.
type errInvalidProject struct{ msg string }

func (e errInvalidProject) Error() string { return e.msg }

// projectName is what a name may be: it appears in URLs and CLI arguments.
var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

func checkProjectName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !projectName.MatchString(name) {
		return "", errInvalidProject{"name must be 1-63 lowercase letters, digits, '.', '_' or '-', starting with a letter or digit"}
	}
	return name, nil
}

func errProjectExists(name string) error {
	return errInvalidProject{fmt.Sprintf("a project named %q already exists", name)}
}

// trimChanges trims c's fields and checks a new name.
func trimChanges(c projectChanges) (projectChanges, error) {
	if c.Name != nil {
		name, err := checkProjectName(*c.Name)
		if err != nil {
			return c, err
		}
		c.Name = &name
	}
	for _, f := range []**string{&c.Description, &c.RepoURL, &c.Website} {
		if *f != nil {
			s := strings.TrimSpace(**f)
			*f = &s
		}
	}
	return c, nil
}

// pgProjectStore keeps projects in the projects table. Every change also
// records an event (see events.go) in the same statement.
type pgProjectStore struct {
	pool *pgxpool.Pool
}

const projectColumns = `p.id, p.name, p.description, p.repo_url, p.website, u.login, p.created_at`

const selectProjects = `SELECT ` + projectColumns + `
	FROM projects p JOIN users u ON u.id = p.user_id WHERE p.active`

func scanProject(row pgx.CollectableRow) (project, error) {
	var p project
	err := row.Scan(&p.ID, &p.Name, &p.Description, &p.RepoURL, &p.Website, &p.Author, &p.CreatedAt)
	return p, err
}

// isDuplicateName tells whether err is a clash with another active project's name.
func isDuplicateName(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "projects_active_name"
}

func (s pgProjectStore) list(ctx context.Context) ([]project, error) {
	rows, _ := s.pool.Query(ctx, selectProjects+` ORDER BY p.name`)
	return pgx.CollectRows(rows, scanProject)
}

func (s pgProjectStore) get(ctx context.Context, name string) (project, error) {
	rows, _ := s.pool.Query(ctx, selectProjects+` AND p.name = $1`, name)
	p, err := pgx.CollectExactlyOneRow(rows, scanProject)
	if errors.Is(err, pgx.ErrNoRows) {
		return project{}, errProjectNotFound
	}
	return p, err
}

func (s pgProjectStore) add(ctx context.Context, userID int64, p project) (project, error) {
	name, err := checkProjectName(p.Name)
	if err != nil {
		return project{}, err
	}
	rows, _ := s.pool.Query(ctx,
		`WITH p AS (
			INSERT INTO projects (user_id, name, description, repo_url, website) VALUES ($1, $2, $3, $4, $5)
			RETURNING *
		), e AS (
			INSERT INTO events (user_id, project_id, kind, action, item_id, title)
			SELECT user_id, id, 'project', 'created', id, name FROM p
		)
		SELECT `+projectColumns+` FROM p JOIN users u ON u.id = p.user_id`,
		userID, name, strings.TrimSpace(p.Description), strings.TrimSpace(p.RepoURL), strings.TrimSpace(p.Website))
	created, err := pgx.CollectExactlyOneRow(rows, scanProject)
	if isDuplicateName(err) {
		return project{}, errProjectExists(name)
	}
	return created, err
}

func (s pgProjectStore) update(ctx context.Context, userID int64, name string, c projectChanges) (project, error) {
	c, err := trimChanges(c)
	if err != nil {
		return project{}, err
	}
	rows, _ := s.pool.Query(ctx,
		`WITH p AS (
			UPDATE projects SET
				name = COALESCE($3, name),
				description = COALESCE($4, description),
				repo_url = COALESCE($5, repo_url),
				website = COALESCE($6, website)
			WHERE name = $1 AND active AND user_id = $2
			RETURNING *
		), e AS (
			INSERT INTO events (user_id, project_id, kind, action, item_id, title)
			SELECT user_id, id, 'project', 'updated', id, name FROM p
		)
		SELECT `+projectColumns+` FROM p JOIN users u ON u.id = p.user_id`,
		name, userID, c.Name, c.Description, c.RepoURL, c.Website)
	p, err := pgx.CollectExactlyOneRow(rows, scanProject)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return project{}, s.whyNotChanged(ctx, name)
	case isDuplicateName(err):
		return project{}, errProjectExists(*c.Name)
	}
	return p, err
}

func (s pgProjectStore) remove(ctx context.Context, userID int64, name string) error {
	tag, err := s.pool.Exec(ctx,
		`WITH p AS (
			UPDATE projects SET active = false WHERE name = $1 AND active AND user_id = $2
			RETURNING user_id, id, name
		)
		INSERT INTO events (user_id, project_id, kind, action, item_id, title)
		SELECT user_id, id, 'project', 'deleted', id, name FROM p`,
		name, userID)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	return s.whyNotChanged(ctx, name)
}

// whyNotChanged tells why an update or remove of name by its creator
// matched no row: another user's project, or none at all.
func (s pgProjectStore) whyNotChanged(ctx context.Context, name string) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE name = $1 AND active)`, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errNotProjectOwner
	}
	return errProjectNotFound
}

// addProjectAPIRoutes adds the project routes that need an API key.
func addProjectAPIRoutes(mux *http.ServeMux, projects projectStore) {
	mux.HandleFunc("POST /api/projects", withProjects(projects, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			RepoURL     string `json:"repo_url"`
			Website     string `json:"website"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		p, err := projects.add(r.Context(), apiUser(r), project{
			Name: req.Name, Description: req.Description, RepoURL: req.RepoURL, Website: req.Website,
		})
		var invalid errInvalidProject
		switch {
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case err != nil:
			log.Printf("creating a project: %v", err)
			writeError(w, http.StatusInternalServerError, "could not create the project, try again")
		default:
			w.Header().Set("Location", "/api/projects/"+p.Name)
			writeJSON(w, http.StatusCreated, p)
		}
	}))

	mux.HandleFunc("PATCH /api/projects/{name}", withProjects(projects, func(w http.ResponseWriter, r *http.Request) {
		var c projectChanges
		if !decodeJSON(w, r, &c) {
			return
		}
		p, err := projects.update(r.Context(), apiUser(r), r.PathValue("name"), c)
		var invalid errInvalidProject
		switch {
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case errors.Is(err, errProjectNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNotProjectOwner):
			writeError(w, http.StatusForbidden, err.Error())
		case err != nil:
			log.Printf("updating a project: %v", err)
			writeError(w, http.StatusInternalServerError, "could not update the project, try again")
		default:
			writeJSON(w, http.StatusOK, p)
		}
	}))

	mux.HandleFunc("DELETE /api/projects/{name}", withProjects(projects, func(w http.ResponseWriter, r *http.Request) {
		err := projects.remove(r.Context(), apiUser(r), r.PathValue("name"))
		switch {
		case errors.Is(err, errProjectNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNotProjectOwner):
			writeError(w, http.StatusForbidden, err.Error())
		case err != nil:
			log.Printf("deleting a project: %v", err)
			writeError(w, http.StatusInternalServerError, "could not delete the project, try again")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
}

// registerPublicProjectRoutes adds the project routes that need no API key:
// every project is readable by everyone. Their patterns are more specific
// than the "/api/" catch-all, so requireAPIKey never sees these requests.
func registerPublicProjectRoutes(mux *http.ServeMux, projects projectStore) {
	mux.HandleFunc("GET /api/projects", withProjects(projects, func(w http.ResponseWriter, r *http.Request) {
		list, err := projects.list(r.Context())
		if err != nil {
			log.Printf("listing projects: %v", err)
			writeError(w, http.StatusInternalServerError, "could not list projects, try again")
			return
		}
		writeJSON(w, http.StatusOK, map[string][]project{"projects": list})
	}))

	mux.HandleFunc("GET /api/projects/{name}", withProjects(projects, func(w http.ResponseWriter, r *http.Request) {
		p, err := projects.get(r.Context(), r.PathValue("name"))
		switch {
		case errors.Is(err, errProjectNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case err != nil:
			log.Printf("getting a project: %v", err)
			writeError(w, http.StatusInternalServerError, "could not get the project, try again")
		default:
			writeJSON(w, http.StatusOK, p)
		}
	}))
}

// withProjects answers 503 when there is no project store (no database).
func withProjects(projects projectStore, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if projects == nil {
			writeError(w, http.StatusServiceUnavailable, "projects need a database")
			return
		}
		next(w, r)
	}
}

// errUnknownProject is what adding a document to a project that does not
// exist, or is inactive, returns.
func errUnknownProject(name string) error {
	return errInvalidProject{fmt.Sprintf("project %q not found", name)}
}

// noProjects is what the list pages show when no project exists yet.
const noProjects = "No projects yet. Create one with: sequencer project create NAME"

// whyNoProject says why a page has no selected project: projects could not
// be loaded, or none exist.
func (d *pageData) whyNoProject() string {
	return cmp.Or(d.ProjectsError, noProjects)
}

const selectedProjectCookie = "sequencer-project"

// projectsSection fills data with the active projects, for the navbar
// picker, and with the selected one: the cookie's, else the first.
func projectsSection(r *http.Request, projects projectStore, data *pageData) {
	if projects == nil {
		data.ProjectsError = "Projects need a database (DATABASE_URL is not set)."
		return
	}
	list, err := projects.list(r.Context())
	if err != nil {
		log.Printf("listing projects: %v", err)
		data.ProjectsError = "Could not load projects: the database is unavailable."
		return
	}
	data.Projects = list
	if len(list) == 0 {
		return
	}
	data.Project = &list[0]
	if c, err := r.Cookie(selectedProjectCookie); err == nil {
		for i := range list {
			if list[i].Name == c.Value {
				data.Project = &list[i]
			}
		}
	}
}

// selectProject handles the picker's links, /select-project?name=X&next=Y:
// it remembers project X in a cookie and goes back to page Y, which must be
// a page name like "epics.html", so the redirect cannot leave the site.
func selectProject(w http.ResponseWriter, r *http.Request) {
	if name := r.FormValue("name"); name != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     selectedProjectCookie,
			Value:    name,
			Path:     "/",
			MaxAge:   365 * 24 * 60 * 60,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
	}
	next := r.FormValue("next")
	if !strings.HasSuffix(next, ".html") || strings.ContainsAny(next, `/\`) {
		next = ""
	}
	http.Redirect(w, r, "/"+next, http.StatusSeeOther)
}
