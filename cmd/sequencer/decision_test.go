package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubServer records the last request it got and answers it with status and body.
type stubServer struct {
	*httptest.Server
	method, path, query, auth, contentType, body string
}

func newStubServer(t *testing.T, status int, body string) *stubServer {
	t.Helper()
	s := &stubServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.method, s.path, s.query, s.body = r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(b)
		s.auth, s.contentType = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s
}

// run runs the CLI with stdin and returns its stdout.
func run(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	return out.String(), err
}

const aDecision = `{"id":7,"project":"payments","title":"Use Postgres","content":"# Use Postgres\n\nBecause.","author":"alice","created_at":"2026-12-08T10:00:00Z"}`

func TestDecisionList(t *testing.T) {
	s := newStubServer(t, http.StatusOK, `{"decisions":[`+aDecision+`]}`)
	out, err := run(t, "", "decision", "ls", "--server", s.URL+"/")
	require.NoError(t, err)
	assert.Equal(t, "GET /api/decisions", s.method+" "+s.path)
	assert.Empty(t, s.auth, "listing should not need a key")
	assert.Contains(t, out, "ID   PROJECT    TITLE")
	assert.Regexp(t, `7\s+payments\s+Use Postgres\s+alice\s+2026-12-08`, out)

	_, err = run(t, "", "decision", "list", "--project", "a b", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/decisions?project=a+b", s.method+" "+s.path+"?"+s.query)
}

func TestDecisionGet(t *testing.T) {
	s := newStubServer(t, http.StatusOK, aDecision)
	out, err := run(t, "", "decision", "get", "7", "--server", s.URL)
	require.NoError(t, err)
	assert.Equal(t, "GET /api/decisions/7", s.method+" "+s.path)
	assert.Contains(t, out, "Title:   Use Postgres\nProject: payments\nAuthor:  alice\n")
	assert.Contains(t, out, "\n\n# Use Postgres\n\nBecause.\n")

	_, err = run(t, "", "decision", "get", "../keys", "--server", s.URL)
	require.EqualError(t, err, `invalid decision ID "../keys": must be a positive number`)
}

func TestDecisionCreate(t *testing.T) {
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
			s := newStubServer(t, http.StatusCreated, aDecision)
			args := append([]string{"decision", "create", "--project", "payments", "--title", "Use Postgres", "--server", s.URL, "--api-key", "seq_k"}, tc.args...)
			out, err := run(t, tc.stdin, args...)
			require.NoError(t, err)
			assert.Equal(t, "decision 7 created\n", out)
			assert.Equal(t, "POST /api/decisions", s.method+" "+s.path)
			assert.Equal(t, "Bearer seq_k", s.auth)
			assert.Equal(t, "application/json", s.contentType)
			var body map[string]string
			require.NoError(t, json.Unmarshal([]byte(s.body), &body))
			assert.Equal(t, map[string]string{"project": "payments", "title": "Use Postgres", "content": tc.wantContent}, body)
		})
	}
}

func TestDecisionCreateErrors(t *testing.T) {
	s := newStubServer(t, http.StatusBadRequest, `{"error":"content is required"}`)
	t.Setenv("SEQUENCER_API_KEY", "")
	t.Setenv("SEQUENCER_PROJECT", "")

	_, err := run(t, "x", "decision", "create", "--title", "t", "--server", s.URL)
	require.ErrorIs(t, err, errNoAPIKey)
	assert.Empty(t, s.method, "no request should be sent without a key")

	_, err = run(t, "x", "decision", "create", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.ErrorIs(t, err, errNoProject)
	assert.Empty(t, s.method, "no request should be sent without a project")

	_, err = run(t, "x", "decision", "create", "--server", s.URL, "--api-key", "k")
	require.ErrorContains(t, err, `required flag(s) "title" not set`)

	_, err = run(t, "", "decision", "create", "--project", "p", "--title", "t", "-f", "/does/not/exist.md", "--server", s.URL, "--api-key", "k")
	require.ErrorContains(t, err, "no such file")

	t.Setenv("SEQUENCER_PROJECT", "payments")
	_, err = run(t, " ", "decision", "create", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "server: content is required (HTTP 400)")
}

func TestDecisionDelete(t *testing.T) {
	s := newStubServer(t, http.StatusNoContent, "")
	t.Setenv("SEQUENCER_URL", s.URL)
	t.Setenv("SEQUENCER_API_KEY", "seq_env")
	out, err := run(t, "", "decision", "rm", "7")
	require.NoError(t, err)
	assert.Equal(t, "decision 7 deleted\n", out)
	assert.Equal(t, "DELETE /api/decisions/7", s.method+" "+s.path)
	assert.Equal(t, "Bearer seq_env", s.auth, "the key should come from the environment")

	forbidden := newStubServer(t, http.StatusForbidden, `{"error":"only the creator can delete a decision"}`)
	_, err = run(t, "", "decision", "delete", "7", "--server", forbidden.URL)
	require.EqualError(t, err, "server: only the creator can delete a decision (HTTP 403)")
}

func TestDecisionUpdate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "decision.md")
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
			s := newStubServer(t, http.StatusOK, aDecision)
			args := append([]string{"decision", "update", "7", "--server", s.URL, "--api-key", "seq_k"}, tc.args...)
			out, err := run(t, tc.stdin, args...)
			require.NoError(t, err)
			assert.Equal(t, "decision 7 updated\n", out)
			assert.Equal(t, "PATCH /api/decisions/7", s.method+" "+s.path)
			assert.Equal(t, "Bearer seq_k", s.auth)
			var body map[string]string
			require.NoError(t, json.Unmarshal([]byte(s.body), &body))
			assert.Equal(t, tc.want, body)
		})
	}
}

func TestDecisionUpdateErrors(t *testing.T) {
	s := newStubServer(t, http.StatusForbidden, `{"error":"only the creator can change or delete a decision"}`)
	t.Setenv("SEQUENCER_API_KEY", "")

	_, err := run(t, "", "decision", "update", "7", "--title", "t", "--server", s.URL)
	require.ErrorIs(t, err, errNoAPIKey)
	_, err = run(t, "", "decision", "update", "7", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "nothing to change: give --title or -f")
	_, err = run(t, "", "decision", "update", "x", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, `invalid decision ID "x": must be a positive number`)
	assert.Empty(t, s.method, "no request should be sent")

	_, err = run(t, "", "decision", "update", "7", "--title", "t", "--server", s.URL, "--api-key", "k")
	require.EqualError(t, err, "server: only the creator can change or delete a decision (HTTP 403)")
}
