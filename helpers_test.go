package teamsbot_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Jeckerson/teamsbot"
)

var testApp = teamsbot.App{ID: "app-1", Type: teamsbot.MultiTenant}

// fixture is one activity of testdata/activities, byte for byte.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "activities", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// decode reads an activity the way the handler does.
func decode(t *testing.T, body []byte) *teamsbot.Activity {
	t.Helper()
	var act teamsbot.Activity
	if err := json.Unmarshal(body, &act); err != nil {
		t.Fatalf("decode the activity: %v", err)
	}
	return &act
}

// decodeMap is decode for an activity built in the test.
func decodeMap(t *testing.T, activity map[string]any) *teamsbot.Activity {
	t.Helper()
	body, err := json.Marshal(activity)
	if err != nil {
		t.Fatal(err)
	}
	return decode(t, body)
}

// logBuffer collects log lines as JSON.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func newLogger() (*slog.Logger, *logBuffer) {
	buf := &logBuffer{}
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

// only returns the one line whose message contains text, and fails when there
// is none or there are several.
func (l *logBuffer) only(t *testing.T, text string) map[string]any {
	t.Helper()
	var found []map[string]any
	for line := range strings.Lines(l.String()) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("a log line is not JSON: %q", line)
		}
		if msg, _ := record["msg"].(string); strings.Contains(msg, text) {
			found = append(found, record)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d log lines contain %q, want 1:\n%s", len(found), text, l.String())
	}
	return found[0]
}

// network is an http.RoundTripper that answers from a function and records every
// request, so a test can tell "refused" from "sent and failed".
type network struct {
	mu       sync.Mutex
	requests []*http.Request
	respond  func(r *http.Request) (*http.Response, error)
}

func (n *network) RoundTrip(r *http.Request) (*http.Response, error) {
	n.mu.Lock()
	n.requests = append(n.requests, r)
	n.mu.Unlock()
	return n.respond(r)
}

func (n *network) seen() []*http.Request {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]*http.Request(nil), n.requests...)
}

func (n *network) client() *http.Client { return &http.Client{Transport: n} }

// response is an answer with the given status and body.
func response(r *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Request: r, Header: http.Header{},
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)),
	}
}

// redirect is an answer that points somewhere else.
func redirect(r *http.Request, to string) *http.Response {
	resp := response(r, http.StatusTemporaryRedirect, "")
	resp.Header.Set("Location", to)
	return resp
}

func answering(status int, body string) *network {
	return &network{respond: func(r *http.Request) (*http.Response, error) { return response(r, status, body), nil }}
}
