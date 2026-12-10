package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const aChange = `{"id":7,"project":"payments","title":"Add retries","content":"# Retries\n\nBecause.","author":"alice","created_at":"2026-12-08T10:00:00Z",` +
	`"epic":{"id":3,"title":"Resilience"},"specs":[{"id":4,"title":"Retry policy"},{"id":5,"title":"Timeouts"}]}`

func TestChangeList(t *testing.T) {
	s := newStubServer(t, http.StatusOK, `{"changes":[`+aChange+`]}`)
	out, err := run(t, "", "change", "ls", "--server", s.URL+"/")
	require.NoError(t, err)
	assert.Equal(t, "GET /api/changes", s.method+" "+s.path)
	assert.Empty(t, s.auth, "listing should not need a key")
	assert.Regexp(t, `7\s+payments\s+Add retries\s+alice\s+2026-12-08`, out)

	_, err = run(t, "", "change", "list", "--project", "a b", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/changes?project=a+b", s.method+" "+s.path+"?"+s.query)
}

func TestChangeGet(t *testing.T) {
	s := newStubServer(t, http.StatusOK, aChange)
	out, err := run(t, "", "change", "get", "7", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/changes/7", s.method+" "+s.path)
	assert.Contains(t, out, "Title:   Add retries\nProject: payments\nAuthor:  alice\n")
	assert.Contains(t, out, "Epic:    #3 Resilience\nSpecs:   #4 Retry policy, #5 Timeouts\n\n# Retries\n\nBecause.\n")

	unlinked := newStubServer(t, http.StatusOK, `{"id":8,"title":"t","content":"c","epic":null,"specs":[]}`)
	out, err = run(t, "", "change", "get", "8", "--server", unlinked.URL)
	require.NoError(t, err)
	assert.Contains(t, out, "Epic:    -\nSpecs:   -\n")

	_, err = run(t, "", "change", "get", "../keys", "--server", s.URL)
	require.EqualError(t, err, `invalid change ID "../keys": must be a positive number`)
}

func TestChangeCreate(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no links":   {nil, `{"project":"payments","title":"Add retries","content":"# Retries\n"}`},
		"with links": {[]string{"--epic", "3", "--spec", "4", "--spec", "5"}, `{"project":"payments","title":"Add retries","content":"# Retries\n","epic_id":3,"spec_ids":[4,5]}`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStubServer(t, http.StatusCreated, aChange)
			args := append([]string{"change", "create", "--project", "payments", "--title", "Add retries", "--server", s.URL, "--api-key", "seq_k"}, tc.args...)
			out, err := run(t, "# Retries\n", args...)
			require.NoError(t, err)
			assert.Equal(t, "change 7 created\n", out)
			assert.Equal(t, "POST /api/changes", s.method+" "+s.path)
			assert.Equal(t, "Bearer seq_k", s.auth)
			assert.JSONEq(t, tc.want, s.body)
		})
	}
}

func TestChangeCreateErrors(t *testing.T) {
	s := newStubServer(t, http.StatusBadRequest, `{"error":"epic 3 not found in project \"payments\""}`)
	t.Setenv("SEQUENCER_API_KEY", "")
	t.Setenv("SEQUENCER_PROJECT", "")

	_, err := run(t, "x", "change", "create", "--title", "t", "--server", s.URL)
	require.ErrorIs(t, err, errNoAPIKey)
	_, err = run(t, "x", "change", "create", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.ErrorIs(t, err, errNoProject)
	_, err = run(t, "x", "change", "create", "--title", "t", "--spec", "x", "--project", "p", "--server", s.URL, "--api-key", "k")
	require.ErrorContains(t, err, `invalid argument "x" for "--spec"`)
	assert.Empty(t, s.method, "no request should be sent")

	_, err = run(t, "x", "change", "create", "--project", "payments", "--title", "t", "--epic", "3", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, `server: epic 3 not found in project "payments" (HTTP 400)`)
}

func TestChangeUpdate(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"title only":   {[]string{"--title", "New"}, `{"title":"New"}`},
		"links":        {[]string{"--epic", "3", "--spec", "4,5"}, `{"epic_id":3,"spec_ids":[4,5]}`},
		"unlink":       {[]string{"--no-epic", "--no-specs"}, `{"epic_id":0,"spec_ids":[]}`},
		"stdin and -f": {[]string{"-f", "-"}, `{"content":"# From stdin\n"}`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStubServer(t, http.StatusOK, aChange)
			args := append([]string{"change", "update", "7", "--server", s.URL, "--api-key", "seq_k"}, tc.args...)
			out, err := run(t, "# From stdin\n", args...)
			require.NoError(t, err)
			assert.Equal(t, "change 7 updated\n", out)
			assert.Equal(t, "PATCH /api/changes/7", s.method+" "+s.path)
			assert.JSONEq(t, tc.want, s.body)
		})
	}
}

func TestChangeUpdateErrors(t *testing.T) {
	s := newStubServer(t, http.StatusForbidden, `{"error":"only the creator can change or delete a change"}`)
	t.Setenv("SEQUENCER_API_KEY", "")

	_, err := run(t, "", "change", "update", "7", "--title", "t", "--server", s.URL)
	require.ErrorIs(t, err, errNoAPIKey)
	_, err = run(t, "", "change", "update", "7", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "nothing to change: give --title, -f, --epic, --no-epic, --spec or --no-specs")
	_, err = run(t, "", "change", "update", "7", "--epic", "3", "--no-epic", "--server", s.URL, "--api-key", "k")
	require.ErrorContains(t, err, "none of the others can be")
	_, err = run(t, "", "change", "update", "x", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, `invalid change ID "x": must be a positive number`)
	assert.Empty(t, s.method, "no request should be sent")

	_, err = run(t, "", "change", "update", "7", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "server: only the creator can change or delete a change (HTTP 403)")
}

func TestChangeDelete(t *testing.T) {
	s := newStubServer(t, http.StatusNoContent, "")
	out, err := run(t, "", "change", "rm", "7", "--server", s.URL, "--api-key", "seq_k")
	require.NoError(t, err)
	assert.Equal(t, "change 7 deleted\n", out)
	assert.Equal(t, "DELETE /api/changes/7", s.method+" "+s.path)
}
