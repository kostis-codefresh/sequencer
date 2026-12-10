package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

const maxBodyBytes = 1 << 20

// apiUserKey is the request context key under which requireAPIKey stores the
// ID of the user owning the request's API key.
type apiUserKey struct{}

// apiUser returns the ID of the user whose API key authorized r, or 0 outside
// requireAPIKey.
func apiUser(r *http.Request) int64 {
	userID, _ := r.Context().Value(apiUserKey{}).(int64)
	return userID
}

// requireAPIKey rejects requests without a valid "Authorization: Bearer <key>" header.
// Every failure gets the same response so callers cannot tell which part was wrong.
// Without a key store (no database) every request gets a 503.
func requireAPIKey(keys keyStore, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if keys == nil {
			writeError(w, http.StatusServiceUnavailable, "API keys need a database")
			return
		}
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		var userID int64
		if strings.EqualFold(scheme, "Bearer") {
			var err error
			if userID, err = keys.user(r.Context(), token); err != nil {
				log.Printf("checking an API key: %v", err)
				writeError(w, http.StatusServiceUnavailable, "cannot check the API key, try again")
				return
			}
		}
		if userID == 0 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sequencer"`)
			writeError(w, http.StatusUnauthorized, "invalid or missing API key")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), apiUserKey{}, userID)))
	})
}

func newAPIHandler(tasks *taskStore, projects projectStore, decisions decisionStore, specs specStore, epics epicStore, changes changeStore) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/tasks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string][]task{"tasks": tasks.list()})
	})

	mux.HandleFunc("POST /api/tasks", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name string `json:"name"`
			User string `json:"user"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		t, err := tasks.add(req.Name, req.User)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		w.Header().Set("Location", "/api/tasks/"+strconv.Itoa(t.ID))
		writeJSON(w, http.StatusCreated, t)
	})

	mux.HandleFunc("DELETE /api/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || !tasks.remove(id) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/decisions", withDecisions(decisions, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Project string `json:"project"`
			Title   string `json:"title"`
			Content string `json:"content"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		d, err := decisions.add(r.Context(), apiUser(r), req.Project, req.Title, req.Content)
		var invalid errInvalidDecision
		var unknown errInvalidProject
		switch {
		case errors.As(err, &unknown):
			writeError(w, http.StatusBadRequest, unknown.Error())
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case err != nil:
			log.Printf("creating a decision: %v", err)
			writeError(w, http.StatusInternalServerError, "could not create the decision, try again")
		default:
			w.Header().Set("Location", "/api/decisions/"+strconv.FormatInt(d.ID, 10))
			writeJSON(w, http.StatusCreated, d)
		}
	}))

	mux.HandleFunc("PATCH /api/decisions/{id}", withDecisions(decisions, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errDecisionNotFound.Error())
			return
		}
		var c decisionChanges
		if !decodeJSON(w, r, &c) {
			return
		}
		d, err := decisions.update(r.Context(), apiUser(r), id, c)
		var invalid errInvalidDecision
		switch {
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case errors.Is(err, errDecisionNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNotDecisionOwner):
			writeError(w, http.StatusForbidden, err.Error())
		case err != nil:
			log.Printf("updating a decision: %v", err)
			writeError(w, http.StatusInternalServerError, "could not update the decision, try again")
		default:
			writeJSON(w, http.StatusOK, d)
		}
	}))

	mux.HandleFunc("DELETE /api/decisions/{id}", withDecisions(decisions, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errDecisionNotFound.Error())
			return
		}
		err = decisions.remove(r.Context(), apiUser(r), id)
		switch {
		case errors.Is(err, errDecisionNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNotDecisionOwner):
			writeError(w, http.StatusForbidden, err.Error())
		case err != nil:
			log.Printf("deleting a decision: %v", err)
			writeError(w, http.StatusInternalServerError, "could not delete the decision, try again")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))

	addProjectAPIRoutes(mux, projects)
	addSpecAPIRoutes(mux, specs)
	addEpicAPIRoutes(mux, epics)
	addChangeAPIRoutes(mux, changes)
	return mux
}

// registerPublicDecisionRoutes adds the decision routes that need no API key:
// every decision is readable by everyone. Their patterns are more specific
// than the "/api/" catch-all, so requireAPIKey never sees these requests.
func registerPublicDecisionRoutes(mux *http.ServeMux, decisions decisionStore) {
	mux.HandleFunc("GET /api/decisions", withDecisions(decisions, func(w http.ResponseWriter, r *http.Request) {
		list, err := decisions.list(r.Context(), r.FormValue("project"))
		if err != nil {
			log.Printf("listing decisions: %v", err)
			writeError(w, http.StatusInternalServerError, "could not list decisions, try again")
			return
		}
		writeJSON(w, http.StatusOK, map[string][]decision{"decisions": list})
	}))

	mux.HandleFunc("GET /api/decisions/{id}", withDecisions(decisions, func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusNotFound, errDecisionNotFound.Error())
			return
		}
		d, err := decisions.get(r.Context(), id)
		switch {
		case errors.Is(err, errDecisionNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case err != nil:
			log.Printf("getting a decision: %v", err)
			writeError(w, http.StatusInternalServerError, "could not get the decision, try again")
		default:
			writeJSON(w, http.StatusOK, d)
		}
	}))
}

// withDecisions answers 503 when there is no decision store (no database).
func withDecisions(decisions decisionStore, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if decisions == nil {
			writeError(w, http.StatusServiceUnavailable, "decisions need a database")
			return
		}
		next(w, r)
	}
}

// decodeJSON decodes r's JSON body into v. On failure it writes the error
// response and returns false.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writing JSON response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
