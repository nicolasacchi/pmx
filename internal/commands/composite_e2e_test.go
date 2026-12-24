package commands

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nicolasacchi/pmx/internal/client"
)

// runWithHandler drives the real root command against h and returns its stdout,
// its stderr and the query each path received.
func runWithHandler(t *testing.T, h http.HandlerFunc, args ...string) (stdout, stderr string, queries map[string]url.Values, err error) {
	t.Helper()
	var mu sync.Mutex
	queries = map[string]url.Values{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries[r.URL.Path] = r.URL.Query()
		mu.Unlock()
		h(w, r)
	}))
	defer srv.Close()
	t.Setenv("POSTMARK_API_BASE_URL", srv.URL)
	t.Setenv("POSTMARK_SERVER_TOKEN", "srv-tok")
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	outFile, errFile := filepath.Join(dir, "out"), filepath.Join(dir, "err")
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, _ = os.Create(outFile)
	os.Stderr, _ = os.Create(errFile)
	resetFlags(rootCmd)
	rootCmd.SetArgs(args)
	err = rootCmd.Execute()
	_ = os.Stdout.Close()
	_ = os.Stderr.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	o, _ := os.ReadFile(outFile)
	e, _ := os.ReadFile(errFile)
	return string(o), string(e), queries, err
}

func rejectToken(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = io.WriteString(w, `{"ErrorCode":10,"Message":"Bad or missing API token."}`)
}

func emptyLists(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, `{"TotalCount":0,"Messages":[],"Bounces":[]}`)
}

func TestCompositeCommandsFailWhenEveryProbeFails(t *testing.T) {
	for _, args := range [][]string{{"otp", "a@example.com"}, {"overview"}} {
		stdout, _, _, err := runWithHandler(t, rejectToken, args...)
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.ExitCode() != 2 {
			t.Errorf("%v: err = %v, want an API error with exit code 2", args, err)
		}
		// main prints the error JSON itself: a second document would break stdout.
		if stdout != "" {
			t.Errorf("%v: printed a result as well: %q", args, stdout)
		}
	}
}

func TestCompositeCommandsKeepPartialResults(t *testing.T) {
	for _, args := range [][]string{{"otp", "a@example.com"}, {"overview"}} {
		stdout, _, _, err := runWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/bounces" {
				rejectToken(w, r)
				return
			}
			emptyLists(w, r)
		}, args...)
		if err != nil {
			t.Errorf("%v: one failed probe must not fail the command: %v", args, err)
		}
		if !strings.Contains(stdout, `bounces_error"`) {
			t.Errorf("%v: failed probe not reported: %q", args, stdout)
		}
	}
}

func TestOtpReportsUnreadableTimeline(t *testing.T) {
	stdout, _, _, err := runWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/messages/outbound":
			_, _ = io.WriteString(w, `{"TotalCount":1,"Messages":[{"MessageID":"m1"}]}`)
		case "/messages/outbound/m1/details":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"ErrorCode":701,"Message":"This message was not found."}`)
		default:
			emptyLists(w, r)
		}
	}, "otp", "a@example.com")
	if err != nil {
		t.Fatalf("an unreadable timeline must not fail the command: %v", err)
	}
	var out struct {
		MessageCount      int    `json:"message_count"`
		LatestEventsError string `json:"latest_events_error"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout is not one JSON document: %v: %q", err, stdout)
	}
	if out.MessageCount != 1 || !strings.Contains(out.LatestEventsError, "This message was not found.") {
		t.Errorf("message_count = %d, latest_events_error = %q", out.MessageCount, out.LatestEventsError)
	}
}

func TestOtpRejectsInvalidDatesBeforeAnyRequest(t *testing.T) {
	for _, flag := range []string{"--from", "--to"} {
		_, _, queries, err := runWithHandler(t, emptyLists, "otp", "a@example.com", flag, "garbage")
		if err == nil || !strings.Contains(err.Error(), "cannot parse time") {
			t.Errorf("%s garbage: err = %v, want a parse error", flag, err)
		}
		if len(queries) != 0 {
			t.Errorf("%s garbage: requests were sent: %v", flag, queries)
		}
	}
}

func TestOtpDatesApplyToMessagesOnly(t *testing.T) {
	_, _, queries, err := runWithHandler(t, emptyLists, "otp", "a@example.com", "--from", "2026-01-02", "--to", "2026-01-05")
	if err != nil {
		t.Fatal(err)
	}
	m := queries["/messages/outbound"]
	if m.Get("fromdate") != "2026-01-02" || m.Get("todate") != "2026-01-05" {
		t.Errorf("messages query = %v", m)
	}
	b := queries["/bounces"]
	if b.Has("fromdate") || b.Has("todate") {
		t.Errorf("bounces must not be date-filtered: %v", b)
	}
}

func TestOtpLimit(t *testing.T) {
	for _, tc := range []struct {
		limit, count string
		note         bool
	}{{"20", "20", false}, {"0", "50", false}, {"-1", "50", false}, {"50", "50", false}, {"100", "50", true}} {
		_, stderr, queries, err := runWithHandler(t, emptyLists, "otp", "a@example.com", "--limit", tc.limit)
		if err != nil {
			t.Fatal(err)
		}
		if got := queries["/messages/outbound"].Get("count"); got != tc.count {
			t.Errorf("--limit %s: count = %s, want %s", tc.limit, got, tc.count)
		}
		if strings.Contains(stderr, "lowered to 50") != tc.note {
			t.Errorf("--limit %s: stderr = %q", tc.limit, stderr)
		}
	}
}

func TestOverviewReportsTotalInactiveBounces(t *testing.T) {
	stdout, stderr, _, err := runWithHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bounces" {
			_, _ = io.WriteString(w, `{"TotalCount":123,"Bounces":[{"ID":1}]}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}, "overview")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		InactiveBounces int `json:"inactive_bounces"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || got.InactiveBounces != 123 {
		t.Errorf("inactive_bounces = %d (%v), want 123", got.InactiveBounces, err)
	}
	if strings.Contains(stderr, "of 123") {
		t.Errorf("a page note for a count is noise: %q", stderr)
	}
}
