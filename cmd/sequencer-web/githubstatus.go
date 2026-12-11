package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"
)

// githubStatusURL is GitHub's public status API. Tests point it elsewhere.
var githubStatusURL = "https://www.githubstatus.com/api/v2/status.json"

// githubStatusTTL is how long a status is reused, so the overview's polling
// makes at most one call to githubstatus.com per minute, whatever the traffic.
const githubStatusTTL = time.Minute

// githubStatus is GitHub's overall status: Indicator is "none", "minor",
// "major" or "critical", or "" when githubstatus.com could not be reached.
type githubStatus struct {
	Indicator   string `json:"indicator"`
	Description string `json:"description"`
}

// Class is the Bootstrap text colour the overview shows the status in.
func (s githubStatus) Class() string {
	switch s.Indicator {
	case "none":
		return "text-success"
	case "minor":
		return "text-warning"
	case "major", "critical":
		return "text-danger"
	default:
		return "text-muted"
	}
}

// githubStatusChecker caches the last status fetched for githubStatusTTL.
type githubStatusChecker struct {
	mu      sync.Mutex
	status  githubStatus
	fetched time.Time
}

func (c *githubStatusChecker) get(ctx context.Context) githubStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.fetched.IsZero() && time.Since(c.fetched) < githubStatusTTL {
		return c.status
	}
	// The lock is held while fetching, so callers wait for one fetch instead
	// of all calling GitHub. A browser that leaves must not cancel it: the
	// result is cached for everyone.
	status, err := fetchGitHubStatus(context.WithoutCancel(ctx))
	if err != nil {
		log.Printf("fetching GitHub status: %v", err)
		status = githubStatus{Description: "Status unavailable"}
	}
	c.status, c.fetched = status, time.Now()
	return status
}

func fetchGitHubStatus(ctx context.Context) (githubStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, githubStatusURL, nil)
	if err != nil {
		return githubStatus{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return githubStatus{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return githubStatus{}, fmt.Errorf("unexpected status %s", resp.Status)
	}
	var body struct {
		Status githubStatus `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return githubStatus{}, err
	}
	if body.Status.Indicator == "" {
		return githubStatus{}, fmt.Errorf("no status indicator in the response")
	}
	return body.Status, nil
}
