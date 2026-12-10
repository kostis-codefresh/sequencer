package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// apiClient calls the sequencer server's JSON API.
type apiClient struct {
	server string
	apiKey string
	http   *http.Client
}

func newAPIClient(opts *options) *apiClient {
	return &apiClient{
		server: strings.TrimRight(opts.server, "/"),
		apiKey: opts.apiKey,
		http:   &http.Client{Timeout: 30 * time.Second},
	}
}

// do sends body (if not nil) as JSON to path and decodes a JSON response into
// out (if not nil). A non-2xx response becomes an error carrying the server's
// {"error": ...} message.
func (c *apiClient) do(method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.server+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct{ Error string }
		if json.NewDecoder(resp.Body).Decode(&e) != nil || e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("server: %s (HTTP %d)", e.Error, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// readContent reads the markdown from file, or from stdin when file is "" or "-".
func readContent(stdin io.Reader, file string) (string, error) {
	var b []byte
	var err error
	if file == "" || file == "-" {
		b, err = io.ReadAll(stdin)
	} else {
		b, err = os.ReadFile(file)
	}
	return string(b), err
}

var errNoAPIKey = errors.New("an API key is required: set SEQUENCER_API_KEY or pass --api-key")

var errNoProject = errors.New("a project is required: set SEQUENCER_PROJECT or pass --project")
