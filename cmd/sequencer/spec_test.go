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

const aSpec = `{"id":7,"project":"payments","title":"Use Postgres","content":"# Use Postgres\n\nBecause.","author":"alice","created_at":"2026-12-08T10:00:00Z"}`

func TestSpecList(t *testing.T) {
	s := newStubServer(t, http.StatusOK, `{"specs":[`+aSpec+`]}`)
	out, err := run(t, "", "spec", "ls", "--server", s.URL+"/")
	require.NoError(t, err)
	assert.Equal(t, "GET /api/specs", s.method+" "+s.path)
	assert.Empty(t, s.auth, "listing should not need a key")
	assert.Contains(t, out, "ID   PROJECT    TITLE")
	assert.Regexp(t, `7\s+payments\s+Use Postgres\s+alice\s+2026-12-08`, out)

	_, err = run(t, "", "spec", "list", "--project", "a b", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/specs?project=a+b", s.method+" "+s.path+"?"+s.query)
}

func TestSpecGet(t *testing.T) {
	s := newStubServer(t, http.StatusOK, aSpec)
	out, err := run(t, "", "spec", "get", "7", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/specs/7", s.method+" "+s.path)
	assert.Contains(t, out, "Title:   Use Postgres\nProject: payments\nAuthor:  alice\n")
	assert.Contains(t, out, "\n\n# Use Postgres\n\nBecause.\n")

	_, err = run(t, "", "spec", "get", "../keys", "--server", s.URL)
	require.EqualError(t, err, `invalid spec ID "../keys": must be a positive number`)
}

func TestSpecCreate(t *testing.T) {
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
			s := newStubServer(t, http.StatusCreated, aSpec)
			args := append([]string{"spec", "create", "--project", "payments", "--title", "Use Postgres", "--server", s.URL, "--api-key", "seq_k"}, tc.args...)
			out, err := run(t, tc.stdin, args...)
			require.NoError(t, err)
			assert.Equal(t, "spec 7 created\n", out)
			assert.Equal(t, "POST /api/specs", s.method+" "+s.path)
			assert.Equal(t, "Bearer seq_k", s.auth)
			assert.Equal(t, "application/json", s.contentType)
			var body map[string]string
			require.NoError(t, json.Unmarshal([]byte(s.body), &body))
			assert.Equal(t, map[string]string{"project": "payments", "title": "Use Postgres", "content": tc.wantContent}, body)
		})
	}
}

func TestSpecCreateErrors(t *testing.T) {
	s := newStubServer(t, http.StatusBadRequest, `{"error":"content is required"}`)
	t.Setenv("SEQUENCER_API_KEY", "")
	t.Setenv("SEQUENCER_PROJECT", "")

	_, err := run(t, "x", "spec", "create", "--title", "t", "--server", s.URL)
	require.ErrorIs(t, err, errNoAPIKey)
	assert.Empty(t, s.method, "no request should be sent without a key")

	_, err = run(t, "x", "spec", "create", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.ErrorIs(t, err, errNoProject)
	assert.Empty(t, s.method, "no request should be sent without a project")

	_, err = run(t, "x", "spec", "create", "--server", s.URL, "--api-key", "k")
	require.ErrorContains(t, err, `required flag(s) "title" not set`)

	_, err = run(t, "", "spec", "create", "--project", "p", "--title", "t", "-f", "/does/not/exist.md", "--server", s.URL, "--api-key", "k")
	require.ErrorContains(t, err, "no such file")

	t.Setenv("SEQUENCER_PROJECT", "payments")
	_, err = run(t, " ", "spec", "create", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "server: content is required (HTTP 400)")
}

func TestSpecDelete(t *testing.T) {
	s := newStubServer(t, http.StatusNoContent, "")
	t.Setenv("SEQUENCER_URL", s.URL)
	t.Setenv("SEQUENCER_API_KEY", "seq_env")
	out, err := run(t, "", "spec", "rm", "7")
	require.NoError(t, err)
	assert.Equal(t, "spec 7 deleted\n", out)
	assert.Equal(t, "DELETE /api/specs/7", s.method+" "+s.path)
	assert.Equal(t, "Bearer seq_env", s.auth, "the key should come from the environment")

	forbidden := newStubServer(t, http.StatusForbidden, `{"error":"only the creator can delete a spec"}`)
	_, err = run(t, "", "spec", "delete", "7", "--server", forbidden.URL)
	require.EqualError(t, err, "server: only the creator can delete a spec (HTTP 403)")
}

func TestSpecUpdate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "spec.md")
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
			s := newStubServer(t, http.StatusOK, aSpec)
			args := append([]string{"spec", "update", "7", "--server", s.URL, "--api-key", "seq_k"}, tc.args...)
			out, err := run(t, tc.stdin, args...)
			require.NoError(t, err)
			assert.Equal(t, "spec 7 updated\n", out)
			assert.Equal(t, "PATCH /api/specs/7", s.method+" "+s.path)
			assert.Equal(t, "Bearer seq_k", s.auth)
			var body map[string]string
			require.NoError(t, json.Unmarshal([]byte(s.body), &body))
			assert.Equal(t, tc.want, body)
		})
	}
}

func TestSpecUpdateErrors(t *testing.T) {
	s := newStubServer(t, http.StatusForbidden, `{"error":"only the creator can change or delete a spec"}`)
	t.Setenv("SEQUENCER_API_KEY", "")

	_, err := run(t, "", "spec", "update", "7", "--title", "t", "--server", s.URL)
	require.ErrorIs(t, err, errNoAPIKey)
	_, err = run(t, "", "spec", "update", "7", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "nothing to change: give --title, -f, --epic or --no-epic")
	_, err = run(t, "", "spec", "update", "x", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, `invalid spec ID "x": must be a positive number`)
	assert.Empty(t, s.method, "no request should be sent")

	_, err = run(t, "", "spec", "update", "7", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "server: only the creator can change or delete a spec (HTTP 403)")
}

func TestSpecEpic(t *testing.T) {
	s := newStubServer(t, http.StatusOK, `{"id":7,"title":"t","content":"c","epic":{"id":3,"title":"Resilience"}}`)
	out, err := run(t, "", "spec", "get", "7", "--server", s.URL)
	require.NoError(t, err)
	assert.Contains(t, out, "Epic:    #3 Resilience\n")
	out, err = run(t, "", "spec", "get", "7", "--server", newStubServer(t, http.StatusOK, aSpec).URL)
	require.NoError(t, err)
	assert.Contains(t, out, "Epic:    -\n")

	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"create":    {[]string{"create", "--project", "payments", "--title", "t", "--epic", "3"}, `{"project":"payments","title":"t","content":"c","epic_id":3}`},
		"relink":    {[]string{"update", "7", "--epic", "4"}, `{"epic_id":4}`},
		"unlink":    {[]string{"update", "7", "--no-epic"}, `{"epic_id":0}`},
		"title too": {[]string{"update", "7", "--title", "New", "--epic", "4"}, `{"title":"New","epic_id":4}`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStubServer(t, http.StatusOK, aSpec)
			args := append(append([]string{"spec"}, tc.args...), "--server", s.URL, "--api-key", "k")
			_, err := run(t, "c", args...)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, s.body)
		})
	}

	_, err = run(t, "", "spec", "update", "7", "--epic", "3", "--no-epic", "--server", s.URL, "--api-key", "k")
	require.ErrorContains(t, err, "none of the others can be")
}
