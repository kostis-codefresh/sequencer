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
// its creator (Author) can delete it.
type spec struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

// specStore holds the specs of all users.
type specStore interface {
	// list returns every spec, newest first.
	list(ctx context.Context) ([]spec, error)
	// get returns errSpecNotFound for an unknown id.
	get(ctx context.Context, id int64) (spec, error)
	// add creates a spec owned by userID, who must exist in users.
	add(ctx context.Context, userID int64, title, content string) (spec, error)
	// remove deletes a spec of userID's. It returns errSpecNotFound
	// for an unknown id and errNotSpecOwner for another user's spec.
	remove(ctx context.Context, userID, id int64) error
}

var (
	errSpecNotFound = errors.New("spec not found")
	errNotSpecOwner = errors.New("only the creator can delete a spec")
)

// errInvalidSpec is a spec that cannot be created; its message is
// returned to the caller.
type errInvalidSpec struct{ msg string }

func (e errInvalidSpec) Error() string { return e.msg }

func checkSpec(title, content string) (string, error) {
	title = strings.TrimSpace(title)
	switch {
	case title == "":
		return "", errInvalidSpec{"title is required"}
	case len(title) > maxTitleLen:
		return "", errInvalidSpec{fmt.Sprintf("title is longer than %d bytes", maxTitleLen)}
	case strings.TrimSpace(content) == "":
		return "", errInvalidSpec{"content is required"}
	}
	return title, nil
}

// pgSpecStore keeps specs in the specs table.
type pgSpecStore struct {
	pool *pgxpool.Pool
}

const selectSpecs = `SELECT d.id, d.title, d.content, u.login, d.created_at
	FROM specs d JOIN users u ON u.id = d.user_id`

func scanSpec(row pgx.CollectableRow) (spec, error) {
	var d spec
	err := row.Scan(&d.ID, &d.Title, &d.Content, &d.Author, &d.CreatedAt)
	return d, err
}

func (s pgSpecStore) list(ctx context.Context) ([]spec, error) {
	rows, _ := s.pool.Query(ctx, selectSpecs+` ORDER BY d.created_at DESC, d.id DESC`)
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

func (s pgSpecStore) add(ctx context.Context, userID int64, title, content string) (spec, error) {
	title, err := checkSpec(title, content)
	if err != nil {
		return spec{}, err
	}
	rows, _ := s.pool.Query(ctx,
		`WITH d AS (
			INSERT INTO specs (user_id, title, content) VALUES ($1, $2, $3)
			RETURNING id, user_id, title, content, created_at
		)
		SELECT d.id, d.title, d.content, u.login, d.created_at FROM d JOIN users u ON u.id = d.user_id`,
		userID, title, content)
	return pgx.CollectExactlyOneRow(rows, scanSpec)
}

func (s pgSpecStore) remove(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM specs WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM specs WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errNotSpecOwner
	}
	return errSpecNotFound
}

// addSpecAPIRoutes adds the spec routes that need an API key.
func addSpecAPIRoutes(mux *http.ServeMux, specs specStore) {
	mux.HandleFunc("POST /api/specs", withSpecs(specs, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Title   string `json:"title"`
			Content string `json:"content"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		d, err := specs.add(r.Context(), apiUser(r), req.Title, req.Content)
		var invalid errInvalidSpec
		switch {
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
		list, err := specs.list(r.Context())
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

// specsSection fills data with every spec, for the list page, or
// with why they cannot be shown.
func specsSection(r *http.Request, specs specStore, data *pageData) {
	if specs == nil {
		data.Error = "Specs need a database (DATABASE_URL is not set)."
		return
	}
	list, err := specs.list(r.Context())
	if err != nil {
		log.Printf("listing specs: %v", err)
		data.Error = "Could not load specs, try again."
		return
	}
	data.Specs = list
}

// registerSpecPages adds the page showing one spec, /specs/{id}.
// page returns the data every page gets; execute renders a template.
func registerSpecPages(mux *http.ServeMux, specs specStore,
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
			data.Content = renderMarkdown(d.Content)
			execute(w, "spec.tmpl", data)
		}
	})
}
