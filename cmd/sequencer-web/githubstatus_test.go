package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubGitHubStatus points githubStatusURL at a server that answers with code
// and body, and returns how many times it was called.
func stubGitHubStatus(t *testing.T, code int, body string) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	old := githubStatusURL
	githubStatusURL = srv.URL
	t.Cleanup(func() { githubStatusURL = old })
	return &calls
}

func TestOverviewServicesBox(t *testing.T) {
	body := get(t, loggedInHandler(t), "/").Body.String()
	assert.Contains(t, body, `hx-get="/services"`)
	assert.NotContains(t, body, "Critical Pull Requests")
	assert.NotContains(t, body, "All systems operational")
}

func TestServicesDatabase(t *testing.T) {
	stubGitHubStatus(t, http.StatusOK, `{"status":{"indicator":"none","description":"All Systems Operational"}}`)
	testCases := []struct {
		name string
		db   pinger
		want string
	}{
		{"up", fakeDB{}, `<span class="text-success">●</span> <span class="fw-medium">Database</span> <span class="text-success">Up</span>`},
		{"down", fakeDB{err: errors.New("connection refused")}, `<span class="text-danger">●</span> <span class="fw-medium">Database</span> <span class="text-danger">Down</span>`},
		{"not configured", nil, `<span class="text-danger">●</span> <span class="fw-medium">Database</span> <span class="text-danger">Not configured</span>`},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := get(t, newHandler(testAuthConfig, tc.db, nil, nil, nil, nil, nil, nil, nil), "/services")
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.want)
		})
	}
}

func TestServicesGitHub(t *testing.T) {
	testCases := []struct {
		name string
		code int
		body string
		want string
	}{
		{"operational", http.StatusOK, `{"status":{"indicator":"none","description":"All Systems Operational"}}`, `class="text-success" href="https://www.githubstatus.com" target="_blank" rel="noopener">All Systems Operational</a>`},
		{"minor", http.StatusOK, `{"status":{"indicator":"minor","description":"Minor Service Outage"}}`, `class="text-warning" href="https://www.githubstatus.com" target="_blank" rel="noopener">Minor Service Outage</a>`},
		{"major", http.StatusOK, `{"status":{"indicator":"major","description":"Partial System Outage"}}`, `class="text-danger" href="https://www.githubstatus.com" target="_blank" rel="noopener">Partial System Outage</a>`},
		{"server error", http.StatusInternalServerError, ``, `class="text-muted" href="https://www.githubstatus.com" target="_blank" rel="noopener">Status unavailable</a>`},
		{"bad body", http.StatusOK, `{}`, `>Status unavailable</a>`},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			stubGitHubStatus(t, tc.code, tc.body)
			rec := get(t, newHandler(testAuthConfig, fakeDB{}, nil, nil, nil, nil, nil, nil, nil), "/services")
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.want)
		})
	}
}

func TestServicesGitHubCached(t *testing.T) {
	calls := stubGitHubStatus(t, http.StatusOK, `{"status":{"indicator":"none","description":"All Systems Operational"}}`)
	h := newHandler(testAuthConfig, fakeDB{}, nil, nil, nil, nil, nil, nil, nil)
	get(t, h, "/services")
	get(t, h, "/services")
	assert.Equal(t, int32(1), calls.Load())
}
