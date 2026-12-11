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

const maxTitleLen = 200

// decision is a markdown document. Every user can read every decision; only
// its creator (Author) can delete it.
type decision struct {
	ID        int64     `json:"id"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

// decisionStore holds the decisions of all users.
type decisionStore interface {
	// list returns the decisions of project, or of every project when it
	// is "", newest first. Decisions of inactive projects are never listed.
	list(ctx context.Context, project string) ([]decision, error)
	// get returns errDecisionNotFound for an unknown id.
	get(ctx context.Context, id int64) (decision, error)
	// add creates a decision owned by userID, who must exist in users, in
	// the active project of that name.
	add(ctx context.Context, userID int64, project, title, content string) (decision, error)
	// remove deletes a decision of userID's. It returns errDecisionNotFound
	// for an unknown id and errNotDecisionOwner for another user's decision.
	remove(ctx context.Context, userID, id int64) error
	// update changes the title and content given in c of a decision of
	// userID's, with the errors of remove.
	update(ctx context.Context, userID, id int64, c decisionChanges) (decision, error)
}

var (
	errDecisionNotFound = errors.New("decision not found")
	errNotDecisionOwner = errors.New("only the creator can change or delete a decision")
)

// errInvalidDecision is a decision that cannot be created; its message is
// returned to the caller.
type errInvalidDecision struct{ msg string }

func (e errInvalidDecision) Error() string { return e.msg }

func checkDecision(project, title, content string) (string, error) {
	title = strings.TrimSpace(title)
	switch {
	case project == "":
		return "", errInvalidDecision{"project is required"}
	case title == "":
		return "", errInvalidDecision{"title is required"}
	case len(title) > maxTitleLen:
		return "", errInvalidDecision{fmt.Sprintf("title is longer than %d bytes", maxTitleLen)}
	case strings.TrimSpace(content) == "":
		return "", errInvalidDecision{"content is required"}
	}
	return title, nil
}

// decisionChanges are the fields an update sets; nil fields keep their value.
type decisionChanges struct {
	Title   *string `json:"title"`
	Content *string `json:"content"`
}

// checkDecisionChanges trims a new title and rejects blank fields and changes
// that set nothing.
func checkDecisionChanges(c decisionChanges) (decisionChanges, error) {
	if c.Title == nil && c.Content == nil {
		return c, errInvalidDecision{"nothing to update: give a title or content"}
	}
	if c.Title != nil {
		title := strings.TrimSpace(*c.Title)
		switch {
		case title == "":
			return c, errInvalidDecision{"title is required"}
		case len(title) > maxTitleLen:
			return c, errInvalidDecision{fmt.Sprintf("title is longer than %d bytes", maxTitleLen)}
		}
		c.Title = &title
	}
	if c.Content != nil && strings.TrimSpace(*c.Content) == "" {
		return c, errInvalidDecision{"content is required"}
	}
	return c, nil
}

// pgDecisionStore keeps decisions in the decisions table. Every change also records an
// event (see events.go) in the same statement.
type pgDecisionStore struct {
	pool *pgxpool.Pool
}

const selectDecisions = `SELECT d.id, p.name, d.title, d.content, u.login, d.created_at
	FROM decisions d JOIN users u ON u.id = d.user_id JOIN projects p ON p.id = d.project_id`

func scanDecision(row pgx.CollectableRow) (decision, error) {
	var d decision
	err := row.Scan(&d.ID, &d.Project, &d.Title, &d.Content, &d.Author, &d.CreatedAt)
	return d, err
}

func (s pgDecisionStore) list(ctx context.Context, project string) ([]decision, error) {
	rows, _ := s.pool.Query(ctx, selectDecisions+` WHERE p.active AND ($1 = '' OR p.name = $1)
		ORDER BY d.created_at DESC, d.id DESC`, project)
	return pgx.CollectRows(rows, scanDecision)
}

func (s pgDecisionStore) get(ctx context.Context, id int64) (decision, error) {
	rows, _ := s.pool.Query(ctx, selectDecisions+` WHERE d.id = $1`, id)
	d, err := pgx.CollectExactlyOneRow(rows, scanDecision)
	if errors.Is(err, pgx.ErrNoRows) {
		return decision{}, errDecisionNotFound
	}
	return d, err
}

func (s pgDecisionStore) add(ctx context.Context, userID int64, project, title, content string) (decision, error) {
	title, err := checkDecision(project, title, content)
	if err != nil {
		return decision{}, err
	}
	rows, _ := s.pool.Query(ctx,
		`WITH d AS (
			INSERT INTO decisions (user_id, project_id, title, content)
			SELECT $1, p.id, $3, $4 FROM projects p WHERE p.name = $2 AND p.active
			RETURNING id, user_id, project_id, title, content, created_at
		), e AS (
			INSERT INTO events (user_id, project_id, kind, action, item_id, title)
			SELECT user_id, project_id, 'decision', 'created', id, title FROM d
		)
		SELECT d.id, p.name, d.title, d.content, u.login, d.created_at
		FROM d JOIN users u ON u.id = d.user_id JOIN projects p ON p.id = d.project_id`,
		userID, project, title, content)
	d, err := pgx.CollectExactlyOneRow(rows, scanDecision)
	if errors.Is(err, pgx.ErrNoRows) {
		return decision{}, errUnknownProject(project)
	}
	return d, err
}

func (s pgDecisionStore) remove(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx,
		`WITH d AS (
			DELETE FROM decisions WHERE id = $1 AND user_id = $2
			RETURNING user_id, project_id, id, title
		)
		INSERT INTO events (user_id, project_id, kind, action, item_id, title)
		SELECT user_id, project_id, 'decision', 'deleted', id, title FROM d`,
		id, userID)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	return s.whyNotChanged(ctx, id)
}

func (s pgDecisionStore) update(ctx context.Context, userID, id int64, c decisionChanges) (decision, error) {
	c, err := checkDecisionChanges(c)
	if err != nil {
		return decision{}, err
	}
	rows, _ := s.pool.Query(ctx,
		`WITH d AS (
			UPDATE decisions SET title = COALESCE($3, title), content = COALESCE($4, content)
			WHERE id = $1 AND user_id = $2
			RETURNING id, user_id, project_id, title, content, created_at
		), e AS (
			INSERT INTO events (user_id, project_id, kind, action, item_id, title)
			SELECT user_id, project_id, 'decision', 'updated', id, title FROM d
		)
		SELECT d.id, p.name, d.title, d.content, u.login, d.created_at
		FROM d JOIN users u ON u.id = d.user_id JOIN projects p ON p.id = d.project_id`,
		id, userID, c.Title, c.Content)
	d, err := pgx.CollectExactlyOneRow(rows, scanDecision)
	if errors.Is(err, pgx.ErrNoRows) {
		return decision{}, s.whyNotChanged(ctx, id)
	}
	return d, err
}

// whyNotChanged tells why an update or remove of id by its creator matched
// no row: another user's decision, or none at all.
func (s pgDecisionStore) whyNotChanged(ctx context.Context, id int64) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM decisions WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errNotDecisionOwner
	}
	return errDecisionNotFound
}

// decisionsSection fills data with the selected project's decisions, for the
// list page, or with why they cannot be shown.
func decisionsSection(r *http.Request, decisions decisionStore, data *pageData) {
	switch {
	case decisions == nil:
		data.Error = "Decisions need a database (DATABASE_URL is not set)."
		return
	case data.Project == nil:
		data.Error = data.whyNoProject()
		return
	}
	list, err := decisions.list(r.Context(), data.Project.Name)
	if err != nil {
		log.Printf("listing decisions: %v", err)
		data.Error = "Could not load decisions, try again."
		return
	}
	data.Decisions = list
}

// registerDecisionPages adds the page showing one decision, /decisions/{id}.
// page returns the data every page gets; execute renders a template.
func registerDecisionPages(mux *http.ServeMux, decisions decisionStore,
	page func(r *http.Request, name string) pageData, execute func(http.ResponseWriter, string, pageData),
) {
	mux.HandleFunc("GET /decisions/{id}", func(w http.ResponseWriter, r *http.Request) {
		if decisions == nil {
			http.Error(w, "Decisions need a database (DATABASE_URL is not set).", http.StatusServiceUnavailable)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		d, err := decisions.get(r.Context(), id)
		switch {
		case errors.Is(err, errDecisionNotFound):
			http.NotFound(w, r)
		case err != nil:
			log.Printf("getting a decision: %v", err)
			http.Error(w, "Could not load the decision, try again.", http.StatusInternalServerError)
		default:
			// The list page's name keeps "Decisions" highlighted in the sidebar.
			data := page(r, "decisions.html")
			data.Decision = &d
			data.Content = renderMarkdown(d.Content)
			execute(w, "decision.tmpl", data)
		}
	})
}
