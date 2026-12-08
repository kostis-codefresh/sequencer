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
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

// decisionStore holds the decisions of all users.
type decisionStore interface {
	// list returns every decision, newest first.
	list(ctx context.Context) ([]decision, error)
	// get returns errDecisionNotFound for an unknown id.
	get(ctx context.Context, id int64) (decision, error)
	// add creates a decision owned by userID, who must exist in users.
	add(ctx context.Context, userID int64, title, content string) (decision, error)
	// remove deletes a decision of userID's. It returns errDecisionNotFound
	// for an unknown id and errNotDecisionOwner for another user's decision.
	remove(ctx context.Context, userID, id int64) error
}

var (
	errDecisionNotFound = errors.New("decision not found")
	errNotDecisionOwner = errors.New("only the creator can delete a decision")
)

// errInvalidDecision is a decision that cannot be created; its message is
// returned to the caller.
type errInvalidDecision struct{ msg string }

func (e errInvalidDecision) Error() string { return e.msg }

func checkDecision(title, content string) (string, error) {
	title = strings.TrimSpace(title)
	switch {
	case title == "":
		return "", errInvalidDecision{"title is required"}
	case len(title) > maxTitleLen:
		return "", errInvalidDecision{fmt.Sprintf("title is longer than %d bytes", maxTitleLen)}
	case strings.TrimSpace(content) == "":
		return "", errInvalidDecision{"content is required"}
	}
	return title, nil
}

// pgDecisionStore keeps decisions in the decisions table.
type pgDecisionStore struct {
	pool *pgxpool.Pool
}

const selectDecisions = `SELECT d.id, d.title, d.content, u.login, d.created_at
	FROM decisions d JOIN users u ON u.id = d.user_id`

func scanDecision(row pgx.CollectableRow) (decision, error) {
	var d decision
	err := row.Scan(&d.ID, &d.Title, &d.Content, &d.Author, &d.CreatedAt)
	return d, err
}

func (s pgDecisionStore) list(ctx context.Context) ([]decision, error) {
	rows, _ := s.pool.Query(ctx, selectDecisions+` ORDER BY d.created_at DESC, d.id DESC`)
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

func (s pgDecisionStore) add(ctx context.Context, userID int64, title, content string) (decision, error) {
	title, err := checkDecision(title, content)
	if err != nil {
		return decision{}, err
	}
	rows, _ := s.pool.Query(ctx,
		`WITH d AS (
			INSERT INTO decisions (user_id, title, content) VALUES ($1, $2, $3)
			RETURNING id, user_id, title, content, created_at
		)
		SELECT d.id, d.title, d.content, u.login, d.created_at FROM d JOIN users u ON u.id = d.user_id`,
		userID, title, content)
	return pgx.CollectExactlyOneRow(rows, scanDecision)
}

func (s pgDecisionStore) remove(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM decisions WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil || tag.RowsAffected() == 1 {
		return err
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM decisions WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errNotDecisionOwner
	}
	return errDecisionNotFound
}

// decisionsSection fills data with every decision, for the list page, or
// with why they cannot be shown.
func decisionsSection(r *http.Request, decisions decisionStore, data *pageData) {
	if decisions == nil {
		data.Error = "Decisions need a database (DATABASE_URL is not set)."
		return
	}
	list, err := decisions.list(r.Context())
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
