package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kostis-codefresh/sequencer/ui"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

type pageData struct {
	Version string
	// Page is the rendered template's name; the sidebar highlights its link.
	Page    string
	Keys    []apiKey
	Tasks   []task
	KeyName string // create-key form input, kept after a failed submit
	NewKey  string // the token just created, shown this once
	Error   string
	// User is the logged-in GitHub login, or "". The navbar shows Login without it.
	User string
	// Projects are the navbar picker's choices, and Project the selected one
	// (nil without projects), whose items the list pages show.
	Projects []project
	Project  *project
	// ProjectsError says why Projects could not be loaded, so an empty list
	// with a database down is not shown as "no projects yet".
	ProjectsError string
	// The list pages' items.
	Decisions []decision
	Specs     []spec
	Epics     []epic
	Changes   []change
	// The Pulse page's history of the selected project.
	Events []event
	// The item a detail page shows, and its markdown rendered.
	Decision *decision
	Spec     *spec
	Epic     *epic
	Change   *change
	Content  template.HTML
	// LinkedChanges are the changes that reference the epic or spec shown,
	// and LinkedSpecs the specs of the epic shown.
	LinkedChanges []docRef
	LinkedSpecs   []docRef
	// The overview's APIs & Services box: databaseStatus's answer and GitHub's status.
	Database string
	GitHub   githubStatus
}

// link turns a project's free-text repo or website into an href: a value
// without a scheme, like "github.com/acme/x", gets "https://". html/template
// still filters the result, so a "javascript:" value never becomes a link.
func link(s string) string {
	if strings.Contains(s, "://") {
		return s
	}
	return "https://" + s
}

// healthStatus is the /health body. Besides liveness it says which OAuth
// settings are missing and which base URL GitHub redirects back to, the two
// things a login that does not work usually comes down to.
type healthStatus struct {
	Status                string   `json:"status"`
	GitHubClientIDSet     bool     `json:"github_client_id_set"`
	GitHubClientSecretSet bool     `json:"github_client_secret_set"`
	Missing               []string `json:"missing"`
	AppBaseURL            string   `json:"app_base_url"`
	GitHubAuth            bool     `json:"github_auth"`
}

// probeStatus is the /livez and /readyz body.
type probeStatus struct {
	Status   string `json:"status"`
	Database string `json:"database,omitempty"`
}

// databaseStatus pings db with a 2s timeout and returns "up", "down" or
// "not configured". The error goes to the log, not to the caller, so it
// cannot leak host names into a public response.
func databaseStatus(ctx context.Context, db pinger) string {
	if db == nil {
		return "not configured"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := db.Ping(ctx); err != nil {
		log.Printf("database ping: %v", err)
		return "down"
	}
	return "up"
}

func writeProbe(w http.ResponseWriter, code int, body probeStatus) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// newHandler serves the dashboard. The API keys page and its endpoints need a
// GitHub login; without the OAuth settings in cfg nobody can log in, so they
// are unreachable, unless cfg.AuthDisabled opens them to everyone. db and keys
// and the decision, spec, epic, change and event stores are nil when DATABASE_URL is not set;
// /readyz then reports the database as down, API keys can be neither created
// nor used, the decision, spec, epic and change routes answer 503, and the Pulse page
// (events) says it needs a database.
func newHandler(cfg authConfig, db pinger, keys keyStore, projects projectStore, decisions decisionStore, specs specStore, epics epicStore, changes changeStore, events eventStore) http.Handler {
	tmpl := template.Must(template.New("").Funcs(template.FuncMap{"link": link}).ParseFS(ui.Embedded, "*.html", "*.tmpl"))
	static := http.FileServerFS(ui.Embedded)
	tasks := newTaskStore()
	github := &githubStatusChecker{}

	execute := func(w http.ResponseWriter, name string, data pageData) {
		if err := tmpl.ExecuteTemplate(w, name, data); err != nil {
			log.Printf("rendering %s: %v", name, err)
		}
	}
	var auth *githubAuth
	if cfg.enabled() {
		auth = newGitHubAuth(cfg, execute)
	}
	// keysSection fills data with the user's keys, or with why they cannot
	// be shown, keeping an error already set. Every key handler goes through
	// it, so each user sees only their own keys.
	keysSection := func(r *http.Request, data *pageData) {
		userID, _ := auth.currentUser(r)
		switch {
		case keys == nil:
			data.Error = "API keys need a database (DATABASE_URL is not set)."
		case userID == 0:
			// GITHUB_AUTH=false lets anyone in, but a key needs an owner.
			data.Error = "Log in to manage API keys."
		default:
			list, err := keys.list(r.Context(), userID)
			if err != nil {
				log.Printf("listing API keys: %v", err)
				data.Error = cmp.Or(data.Error, "Could not load API keys, try again.")
			}
			data.Keys = list
		}
	}
	// page returns the data every page gets.
	page := func(r *http.Request, name string) pageData {
		data := pageData{
			Version: version,
			Page:    name,
			Tasks:   tasks.list(),
			User:    auth.current(r),
		}
		projectsSection(r, projects, &data)
		return data
	}
	render := func(w http.ResponseWriter, r *http.Request, name string) {
		// login.html is served only by GET /login, which fills in its data.
		if !strings.HasSuffix(name, ".html") || name == "login.html" || tmpl.Lookup(name) == nil {
			http.NotFound(w, r)
			return
		}
		data := page(r, name)
		switch name {
		case "api-keys.html":
			// Only the settings page shows keys; public pages never get them.
			keysSection(r, &data)
		case "decisions.html":
			decisionsSection(r, decisions, &data)
		case "specs.html":
			specsSection(r, specs, &data)
		case "epics.html":
			epicsSection(r, epics, &data)
		case "changes.html":
			changesSection(r, changes, &data)
		case "pulse.html":
			eventsSection(r, events, &data)
		}
		execute(w, name, data)
	}

	requireLogin := auth.requireLogin
	if cfg.AuthDisabled {
		requireLogin = func(next http.HandlerFunc) http.HandlerFunc { return next }
	}
	// keysRoute guards an API keys route. Its responses are never cached, so a
	// new token, shown only once, does not linger in a browser or proxy cache.
	keysRoute := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			requireLogin(next)(w, r)
		}
	}

	mux := http.NewServeMux()
	if auth != nil {
		auth.register(mux)
	} else {
		// The navbar always offers Login, so the page is always there, though
		// without an OAuth app its button leads nowhere.
		mux.HandleFunc("GET /login", loginPage(execute))
	}
	mux.Handle("GET /dashboard.css", static)
	mux.Handle("GET /img/", static)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		render(w, r, "index.html")
	})
	mux.HandleFunc("GET /{page}", func(w http.ResponseWriter, r *http.Request) {
		render(w, r, r.PathValue("page"))
	})
	mux.HandleFunc("GET /select-project", selectProject)
	registerDecisionPages(mux, decisions, page, execute)
	registerSpecPages(mux, specs, changes, page, execute)
	registerEpicPages(mux, epics, specs, changes, page, execute)
	registerChangePages(mux, changes, page, execute)
	mux.HandleFunc("GET /api-keys.html", keysRoute(func(w http.ResponseWriter, r *http.Request) {
		render(w, r, "api-keys.html")
	}))
	// Liveness only: it touches no store or external service. A missing OAuth
	// setting is reported, not failed on: the public pages work without it.
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(healthStatus{
			Status:                "ok",
			GitHubClientIDSet:     cfg.ClientID != "",
			GitHubClientSecretSet: cfg.ClientSecret != "",
			Missing:               cfg.missing(),
			AppBaseURL:            cfg.BaseURL,
			GitHubAuth:            !cfg.AuthDisabled,
		})
	})
	// Liveness: up whenever the process serves requests, even with the
	// database down, so a DB outage does not get the app restarted.
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) {
		writeProbe(w, http.StatusOK, probeStatus{Status: "up"})
	})
	// Readiness: up only when the database answers.
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		status := databaseStatus(r.Context(), db)
		if status != "up" {
			writeProbe(w, http.StatusServiceUnavailable, probeStatus{Status: "down", Database: status})
			return
		}
		writeProbe(w, http.StatusOK, probeStatus{Status: "up", Database: "up"})
	})
	// The overview's APIs & Services box, which htmx loads and refreshes.
	mux.HandleFunc("GET /services", func(w http.ResponseWriter, r *http.Request) {
		execute(w, "services-section", pageData{
			Database: databaseStatus(r.Context(), db),
			GitHub:   github.get(r.Context()),
		})
	})
	mux.HandleFunc("GET /debug", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		for _, row := range sysInfo() {
			_, _ = fmt.Fprintf(w, "%s: %s\n", row.Label, row.Value)
		}
	})

	// htmx endpoints: both reply with the re-rendered API keys section.
	// Validation errors use 200 because htmx does not swap 4xx responses by default.
	mux.HandleFunc("POST /api-keys", keysRoute(func(w http.ResponseWriter, r *http.Request) {
		var data pageData
		if userID, login := auth.currentUser(r); keys != nil && userID != 0 {
			token, err := keys.add(r.Context(), userID, login, r.FormValue("name"))
			var invalid errInvalidKey
			switch {
			case errors.As(err, &invalid):
				data.Error = invalid.Error()
			case err != nil:
				log.Printf("creating an API key: %v", err)
				data.Error = "Could not create the API key, try again."
			}
			if err != nil {
				data.KeyName = r.FormValue("name")
			}
			data.NewKey = token
		}
		keysSection(r, &data)
		execute(w, "api-keys-section", data)
	}))
	mux.HandleFunc("DELETE /api-keys", keysRoute(func(w http.ResponseWriter, r *http.Request) {
		var data pageData
		if userID, _ := auth.currentUser(r); keys != nil && userID != 0 {
			if err := keys.remove(r.Context(), userID, r.FormValue("name")); err != nil {
				log.Printf("deleting an API key: %v", err)
				data.Error = "Could not delete the API key, try again."
			}
		}
		keysSection(r, &data)
		execute(w, "api-keys-section", data)
	}))

	// htmx endpoint for the tasks page's polling refresh.
	mux.HandleFunc("GET /tasks/table", func(w http.ResponseWriter, _ *http.Request) {
		execute(w, "tasks-section", pageData{Tasks: tasks.list()})
	})

	// Every /api/ route requires an API key, except reading projects,
	// decisions, specs, epics and changes.
	registerPublicProjectRoutes(mux, projects)
	registerPublicDecisionRoutes(mux, decisions)
	registerPublicSpecRoutes(mux, specs)
	registerPublicEpicRoutes(mux, epics)
	registerPublicChangeRoutes(mux, changes)
	mux.Handle("/api/", requireAPIKey(keys, newAPIHandler(tasks, projects, decisions, specs, epics, changes)))
	return mux
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	cfg := authConfigFromEnv()
	if missing := cfg.missing(); len(missing) > 0 {
		log.Printf("%s not set: GitHub login is disabled, so the API keys page is unreachable", strings.Join(missing, " and "))
	}
	if cfg.AuthDisabled {
		log.Print("GITHUB_AUTH=false: the API keys page is open to everyone")
	}
	log.Printf("GitHub OAuth callback URL: %s/callback", cfg.BaseURL)
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           handlerFromEnv(cfg),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("listening on %s", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}

// handlerFromEnv is newHandler with the database of DATABASE_URL, if any. The
// interfaces are set only for a real pool: a nil *pgxpool.Pool in an interface
// would not compare equal to nil.
func handlerFromEnv(cfg authConfig) http.Handler {
	pool := dbFromEnv()
	if pool == nil {
		return newHandler(cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	}
	return newHandler(cfg, pool, pgKeyStore{pool: pool}, pgProjectStore{pool: pool}, pgDecisionStore{pool: pool}, pgSpecStore{pool: pool}, pgEpicStore{pool: pool}, pgChangeStore{pool: pool}, pgEventStore{pool: pool})
}

// dbFromEnv opens the pool for DATABASE_URL, or returns nil when it is unset.
// A database that is down is only logged: the app starts anyway and /readyz
// reports it.
func dbFromEnv() *pgxpool.Pool {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		log.Print("DATABASE_URL not set: /readyz reports the database as not configured, and API keys are unavailable")
		return nil
	}
	pool, err := openDB(url)
	if err != nil {
		log.Fatalf("DATABASE_URL: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		log.Printf("database not reachable yet, starting anyway: %v", err)
	} else {
		log.Print("database connected")
	}
	return pool
}
