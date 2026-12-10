package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const aEpic = `{"id":7,"project":"payments","title":"Use Postgres","content":"# Use Postgres\n\nBecause.","author":"alice","created_at":"2026-12-08T10:00:00Z"}`

func TestEpicList(t *testing.T) {
	s := newStubServer(t, http.StatusOK, `{"epics":[`+aEpic+`]}`)
	out, err := run(t, "", "epic", "ls", "--server", s.URL+"/")
	require.NoError(t, err)
	assert.Equal(t, "GET /api/epics", s.method+" "+s.path)
	assert.Empty(t, s.auth, "listing should not need a key")
	assert.Contains(t, out, "ID   PROJECT    TITLE")
	assert.Regexp(t, `7\s+payments\s+Use Postgres\s+alice\s+2026-12-08`, out)

	_, err = run(t, "", "epic", "list", "--project", "a b", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/epics?project=a+b", s.method+" "+s.path+"?"+s.query)
}

func TestEpicGet(t *testing.T) {
	s := newStubServer(t, http.StatusOK, aEpic)
	out, err := run(t, "", "epic", "get", "7", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/epics/7", s.method+" "+s.path)
	assert.Contains(t, out, "Title:   Use Postgres\nProject: payments\nAuthor:  alice\n")
	assert.Contains(t, out, "\n\n# Use Postgres\n\nBecause.\n")

	_, err = run(t, "", "epic", "get", "../keys", "--server", s.URL)
	require.EqualError(t, err, `invalid epic ID "../keys": must be a positive number`)
}

func TestEpicCreate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "adr.md")
	require.NoError(t, os.WriteFile(file, []byte("# From file\n"), 0o600))

	for name, tc := range map[string]struct {
		stdin       string
		args        []string
		wantContent string
	}{
		"file":            {"ignored", []string{"-f", file}, "# From file\n"},
		"stdin":           {"# From stdin\n", nil, "# From stdin\n"},
		"stdin with -f -": {"# From stdin\n", []string{"--filename", "-"}, "# From stdin\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStubServer(t, http.StatusCreated, aEpic)
			args := append([]string{"epic", "create", "--project", "payments", "--title", "Use Postgres", "--server", s.URL, "--api-key", "seq_k"}, tc.args...)
			out, err := run(t, tc.stdin, args...)
			require.NoError(t, err)
			assert.Equal(t, "epic 7 created\n", out)
			assert.Equal(t, "POST /api/epics", s.method+" "+s.path)
			assert.Equal(t, "Bearer seq_k", s.auth)
			assert.Equal(t, "application/json", s.contentType)
			var body map[string]string
			require.NoError(t, json.Unmarshal([]byte(s.body), &body))
			assert.Equal(t, map[string]string{"project": "payments", "title": "Use Postgres", "content": tc.wantContent}, body)
		})
	}
}

func TestEpicCreateErrors(t *testing.T) {
	s := newStubServer(t, http.StatusBadRequest, `{"error":"content is required"}`)
	t.Setenv("SEQUENCER_API_KEY", "")
	t.Setenv("SEQUENCER_PROJECT", "")

	_, err := run(t, "x", "epic", "create", "--title", "t", "--server", s.URL)
	require.ErrorIs(t, err, errNoAPIKey)
	assert.Empty(t, s.method, "no request should be sent without a key")

	_, err = run(t, "x", "epic", "create", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.ErrorIs(t, err, errNoProject)
	assert.Empty(t, s.method, "no request should be sent without a project")

	_, err = run(t, "x", "epic", "create", "--server", s.URL, "--api-key", "k")
	require.ErrorContains(t, err, `required flag(s) "title" not set`)

	_, err = run(t, "", "epic", "create", "--project", "p", "--title", "t", "-f", "/does/not/exist.md", "--server", s.URL, "--api-key", "k")
	require.ErrorContains(t, err, "no such file")

	t.Setenv("SEQUENCER_PROJECT", "payments")
	_, err = run(t, " ", "epic", "create", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "server: content is required (HTTP 400)")
}

func TestEpicDelete(t *testing.T) {
	s := newStubServer(t, http.StatusNoContent, "")
	t.Setenv("SEQUENCER_URL", s.URL)
	t.Setenv("SEQUENCER_API_KEY", "seq_env")
	out, err := run(t, "", "epic", "rm", "7")
	require.NoError(t, err)
	assert.Equal(t, "epic 7 deleted\n", out)
	assert.Equal(t, "DELETE /api/epics/7", s.method+" "+s.path)
	assert.Equal(t, "Bearer seq_env", s.auth, "the key should come from the environment")

	forbidden := newStubServer(t, http.StatusForbidden, `{"error":"only the creator can delete an epic"}`)
	_, err = run(t, "", "epic", "delete", "7", "--server", forbidden.URL)
	require.EqualError(t, err, "server: only the creator can delete an epic (HTTP 403)")
}

func TestEpicUpdate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "epic.md")
	require.NoError(t, os.WriteFile(file, []byte("# From file\n"), 0o600))

	for name, tc := range map[string]struct {
		stdin string
		args  []string
		want  map[string]string
	}{
		"title only":      {"ignored", []string{"--title", "New"}, map[string]string{"title": "New"}},
		"file":            {"ignored", []string{"-f", file}, map[string]string{"content": "# From file\n"}},
		"stdin and title": {"# From stdin\n", []string{"--title", "New", "-f", "-"}, map[string]string{"title": "New", "content": "# From stdin\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStubServer(t, http.StatusOK, aEpic)
			args := append([]string{"epic", "update", "7", "--server", s.URL, "--api-key", "seq_k"}, tc.args...)
			out, err := run(t, tc.stdin, args...)
			require.NoError(t, err)
			assert.Equal(t, "epic 7 updated\n", out)
			assert.Equal(t, "PATCH /api/epics/7", s.method+" "+s.path)
			assert.Equal(t, "Bearer seq_k", s.auth)
			var body map[string]string
			require.NoError(t, json.Unmarshal([]byte(s.body), &body))
			assert.Equal(t, tc.want, body)
		})
	}
}

func TestEpicUpdateErrors(t *testing.T) {
	s := newStubServer(t, http.StatusForbidden, `{"error":"only the creator can change or delete an epic"}`)
	t.Setenv("SEQUENCER_API_KEY", "")

	_, err := run(t, "", "epic", "update", "7", "--title", "t", "--server", s.URL)
	require.ErrorIs(t, err, errNoAPIKey)
	_, err = run(t, "", "epic", "update", "7", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "nothing to change: give --title or -f")
	_, err = run(t, "", "epic", "update", "x", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, `invalid epic ID "x": must be a positive number`)
	assert.Empty(t, s.method, "no request should be sent")

	_, err = run(t, "", "epic", "update", "7", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "server: only the creator can change or delete an epic (HTTP 403)")
}
