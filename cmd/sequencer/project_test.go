package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const aProject = `{"id":3,"name":"payments","description":"Card payments","repo_url":"github.com/acme/payments",` +
	`"website":"","author":"alice","created_at":"2026-12-08T10:00:00Z"}`

func TestProjectList(t *testing.T) {
	s := newStubServer(t, http.StatusOK, `{"projects":[`+aProject+`]}`)
	out, err := run(t, "", "project", "ls", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/projects", s.method+" "+s.path)
	assert.Empty(t, s.auth, "listing should not need a key")
	assert.Contains(t, out, "NAME       DESCRIPTION")
	assert.Regexp(t, `payments\s+Card payments\s+alice\s+2026-12-08`, out)
}

func TestProjectGet(t *testing.T) {
	s := newStubServer(t, http.StatusOK, aProject)
	out, err := run(t, "", "project", "get", "payments", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/projects/payments", s.method+" "+s.path)
	assert.Contains(t, out, "Name:        payments\nDescription: Card payments\n"+
		"Repository:  github.com/acme/payments\nWebsite:     \nAuthor:      alice\n")

	_, err = run(t, "", "project", "get", "../keys", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "/api/projects/..%2Fkeys", s.path, "the name should stay one path segment")
}

func TestProjectCreate(t *testing.T) {
	s := newStubServer(t, http.StatusCreated, aProject)
	out, err := run(t, "", "project", "create", "payments", "--description", "Card payments",
		"--repo", "github.com/acme/payments", "--server", s.URL, "--api-key", "seq_k")
	require.NoError(t, err)
	assert.Equal(t, "project payments created\n", out)
	assert.Equal(t, "POST /api/projects", s.method+" "+s.path)
	assert.Equal(t, "Bearer seq_k", s.auth)
	var body map[string]string
	require.NoError(t, json.Unmarshal([]byte(s.body), &body))
	assert.Equal(t, map[string]string{
		"name": "payments", "description": "Card payments", "repo_url": "github.com/acme/payments", "website": "",
	}, body)
}

func TestProjectUpdate(t *testing.T) {
	s := newStubServer(t, http.StatusOK, `{"name":"billing"}`)
	out, err := run(t, "", "project", "update", "payments", "--name", "billing", "--website", "",
		"--server", s.URL, "--api-key", "seq_k")
	require.NoError(t, err)
	assert.Equal(t, "project billing updated\n", out)
	assert.Equal(t, "PATCH /api/projects/payments", s.method+" "+s.path)
	var body map[string]string
	require.NoError(t, json.Unmarshal([]byte(s.body), &body))
	assert.Equal(t, map[string]string{"name": "billing", "website": ""}, body, "only the flags given should be sent")

	_, err = run(t, "", "project", "update", "payments", "--server", s.URL, "--api-key", "seq_k")
	require.EqualError(t, err, "nothing to change: give at least one of --name, --description, --repo or --website")
}

func TestProjectNeedsKey(t *testing.T) {
	s := newStubServer(t, http.StatusOK, aProject)
	t.Setenv("SEQUENCER_API_KEY", "")
	for _, args := range [][]string{
		{"project", "create", "p"},
		{"project", "update", "p", "--description", "d"},
		{"project", "delete", "p"},
	} {
		_, err := run(t, "", append(args, "--server", s.URL)...)
		require.ErrorIs(t, err, errNoAPIKey, args)
	}
	assert.Empty(t, s.method, "no request should be sent without a key")
}

func TestProjectDelete(t *testing.T) {
	s := newStubServer(t, http.StatusNoContent, "")
	out, err := run(t, "", "project", "rm", "payments", "--server", s.URL, "--api-key", "seq_k")
	require.NoError(t, err)
	assert.Equal(t, "project payments deleted\n", out)
	assert.Equal(t, "DELETE /api/projects/payments", s.method+" "+s.path)

	forbidden := newStubServer(t, http.StatusForbidden, `{"error":"only the creator can change or delete a project"}`)
	_, err = run(t, "", "project", "delete", "payments", "--server", forbidden.URL, "--api-key", "seq_k")
	require.EqualError(t, err, "server: only the creator can change or delete a project (HTTP 403)")
}
