package commands

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nicolasacchi/pmx/internal/client"
)

// runFake runs a command against a fake Postmark that answers a stream lookup
// with streamStatus and streamBody, and everything else with body. It returns
// stdout, stderr and the request URIs.
func runFake(t *testing.T, body string, streamStatus int, streamBody string, args ...string) (stdout, stderr string, asked []string, err error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		if strings.HasPrefix(r.URL.Path, "/message-streams/") && !strings.HasSuffix(r.URL.Path, "/dump") {
			w.WriteHeader(streamStatus)
			_, _ = io.WriteString(w, streamBody)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	stdout, stderr, err = runCaptured(t, srv.URL, args...)
	return stdout, stderr, asked, err
}

// runAt runs a command that must succeed against url and returns its stdout.
func runAt(t *testing.T, url string, args ...string) string {
	t.Helper()
	out, stderr, err := runCaptured(t, url, args...)
	if err != nil {
		t.Fatalf("%v: %v %s", args, err, stderr)
	}
	return out
}

func runCaptured(t *testing.T, url string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("POSTMARK_API_BASE_URL", url)
	t.Setenv("POSTMARK_SERVER_TOKEN", "srv-tok")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDECODE", "")

	dir := t.TempDir()
	outFile, errFile := filepath.Join(dir, "out"), filepath.Join(dir, "err")
	oldOut, oldErr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	if os.Stdout, err = os.Create(outFile); err != nil {
		t.Fatal(err)
	}
	defer func(f *os.File) { _ = f.Close() }(os.Stdout)
	if os.Stderr, err = os.Create(errFile); err != nil {
		t.Fatal(err)
	}
	defer func(f *os.File) { _ = f.Close() }(os.Stderr)
	resetFlags(rootCmd)
	rootCmd.SetArgs(args)
	runErr := rootCmd.Execute()
	out, _ := os.ReadFile(outFile)
	errOut, _ := os.ReadFile(errFile)
	return strings.TrimSpace(string(out)), string(errOut), runErr
}

func wantExit3(t *testing.T, err error) *client.APIError {
	t.Helper()
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 {
		t.Fatalf("err = %v, want a validation error", err)
	}
	return apiErr
}

const archived = `{"ID":"otp/codes","ArchivedAt":"2026-01-02T00:00:00-05:00"}`

const noStream = `{"ErrorCode":1226,"Message":"The message stream for the provided 'ID' was not found."}`

// An unknown stream answers like a stream without data; only the lookup tells.
func TestE2EUnknownStream(t *testing.T) {
	for _, cmd := range []struct {
		args        []string
		empty, full string
	}{
		{[]string{"suppressions", "list"}, `{"Suppressions":[]}`, `{"Suppressions":[{"EmailAddress":"x@y.com"}]}`},
		{[]string{"messages", "outbound"}, `{"TotalCount":0,"Messages":[]}`, `{"TotalCount":1,"Messages":[{"MessageID":"a"}]}`},
		{[]string{"stats", "outbound"}, `{"Sent":0,"BounceRate":0.0}`, `{"Sent":3}`},
		{[]string{"stats", "opens"}, `{"Days":[],"Opens":0,"Unique":0}`, `{"Days":[{"Date":"2026-01-01","Opens":1}],"Opens":1}`},
	} {
		for _, tt := range []struct {
			name, stream, body string
			status             int
			answer             string
			fails              bool
			lookups            int
			warns              bool
		}{
			{"unknown stream", "otp/codes", cmd.empty, 422, noStream, true, 1, false},
			{"unknown stream, 404", "otp/codes", cmd.empty, 404, `{}`, true, 1, false},
			{"empty stream that exists", "otp/codes", cmd.empty, 200, `{"ID":"otp/codes","ArchivedAt":null}`, false, 1, false},
			{"archived stream", "otp/codes", cmd.empty, 200, archived, false, 1, true},
			{"archived stream with data", "otp/codes", cmd.full, 200, archived, false, 0, false},
			{"lookup refused", "otp/codes", cmd.empty, 401, `{"ErrorCode":10,"Message":"no"}`, false, 1, false},
			{"other validation error", "otp/codes", cmd.empty, 422, `{"ErrorCode":300,"Message":"no"}`, false, 1, false},
			{"data", "otp/codes", cmd.full, 422, noStream, false, 0, false},
			{"no --stream", "", cmd.empty, 422, noStream, false, 0, false},
		} {
			t.Run(strings.Join(cmd.args, " ")+" "+tt.name, func(t *testing.T) {
				args := cmd.args
				if tt.stream != "" {
					args = append(args[:len(args):len(args)], "--stream", tt.stream)
				}
				out, stderr, asked, err := runFake(t, tt.body, tt.status, tt.answer, args...)
				if tt.fails {
					apiErr := wantExit3(t, err)
					if out != "" || !strings.Contains(apiErr.Detail, `"otp/codes"`) || !strings.Contains(apiErr.Hint, "pmx streams list") {
						t.Errorf("out = %q, error = %+v", out, apiErr)
					}
				} else if err != nil || out == "" {
					t.Errorf("out = %q, err = %v", out, err)
				}
				if got := strings.Contains(stderr, `"otp/codes" is archived since 2026-01-02`); got != tt.warns {
					t.Errorf("warning printed = %v, want %v: %s", got, tt.warns, stderr)
				}
				lookups := 0
				for _, a := range asked {
					if a == "/message-streams/otp%2Fcodes" {
						lookups++
					}
				}
				if lookups != tt.lookups || len(asked) != 1+tt.lookups {
					t.Errorf("asked %v, want %d lookups", asked, tt.lookups)
				}
			})
		}
	}
}

func TestE2EMessagesStatus(t *testing.T) {
	for status, want := range map[string]string{"queued": "queued", "Sent": "sent", "processed": "processed", "BOUNCED": "bounced"} {
		cr, err := runCmd(t, 200, `{"TotalCount":1,"Messages":[{}]}`, "messages", "outbound", "--status", status)
		if err != nil || !strings.Contains(cr.RawQuery, "status="+want) {
			t.Errorf("%s: query %q, err %v", status, cr.RawQuery, err)
		}
	}
	for status, hint := range map[string]string{"delivered": "events", "nope": ""} {
		cr, err := runCmd(t, 200, "", "messages", "outbound", "--status", status)
		apiErr := wantExit3(t, err)
		if cr.Hit {
			t.Errorf("%s: refused after a request", status)
		}
		if !strings.Contains(apiErr.Detail, "queued, sent, processed, bounced") || !strings.Contains(apiErr.Hint, hint) || (hint == "") != (apiErr.Hint == "") {
			t.Errorf("%s: %+v", status, apiErr)
		}
	}
}

// The warning about an archived stream is not a note: --quiet keeps it.
func TestE2EArchivedStreamQuiet(t *testing.T) {
	_, stderr, _, err := runFake(t, `{"Suppressions":[]}`, 200, archived, "suppressions", "list", "--stream", "otp/codes", "-q")
	if err != nil || !strings.Contains(stderr, `"otp/codes" is archived`) {
		t.Errorf("stderr = %q, err = %v", stderr, err)
	}
}

// Postmark's todate ends at 00:00 UTC of that day. The fake answers like that,
// and also with an inclusive bound, as the documentation says.
func TestE2ESuppressionsToIsInclusive(t *testing.T) {
	created := []string{
		"2026-01-04T23:59:59Z",
		"2026-01-04T23:54:00-05:00", // 5 January in UTC
		"2026-01-05T17:28:00Z",
		"2026-01-05T19:00:00-05:00", // 6 January in UTC
		"2026-01-06T08:00:00Z",
	}
	for _, inclusive := range []bool{false, true} {
		for _, tt := range []struct {
			args []string
			want []int
		}{
			{[]string{"--to", "2026-01-05"}, []int{0, 1, 2}},
			{[]string{"--from", "2026-01-05", "--to", "2026-01-05"}, []int{1, 2}},
			{[]string{"--from", "2026-01-05"}, []int{1, 2, 3, 4}},
		} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				rows := []map[string]string{}
				for _, c := range created {
					at, _ := time.Parse(time.RFC3339, c)
					day := at.UTC().Format(time.DateOnly)
					to := q.Get("todate")
					if day < q.Get("fromdate") || to != "" && (day > to || day == to && !inclusive) {
						continue
					}
					rows = append(rows, map[string]string{"EmailAddress": "x@example.com", "CreatedAt": c})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"Suppressions": rows})
			}))
			out := runAt(t, srv.URL, append([]string{"suppressions", "list"}, tt.args...)...)
			srv.Close()
			var rows []struct{ CreatedAt string }
			if err := json.Unmarshal([]byte(out), &rows); err != nil {
				t.Fatalf("%v: %q: %v", tt.args, out, err)
			}
			var got, want []string
			for _, r := range rows {
				got = append(got, r.CreatedAt)
			}
			for _, i := range tt.want {
				want = append(want, created[i])
			}
			if !slices.Equal(got, want) {
				t.Errorf("%v (inclusive bound: %v): got %v, want %v", tt.args, inclusive, got, want)
			}
		}
	}
}

// A slash in an id must not reach another path.
func TestE2EWritePathsAreEscaped(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"suppressions", "create", "--email", "x@example.com", "--stream", "a/b?c"}, "/message-streams/a%2Fb%3Fc/suppressions"},
		{[]string{"suppressions", "delete", "--email", "x@example.com", "--stream", "a/b?c"}, "/message-streams/a%2Fb%3Fc/suppressions/delete"},
		{[]string{"inbound-rules", "delete", "../b?c"}, "/triggers/inboundrules/..%2Fb%3Fc"},
	} {
		_, _, asked, err := runFake(t, `{}`, 200, `{}`, append(tt.args, "--yes")...)
		if err != nil || len(asked) != 1 || asked[0] != tt.want {
			t.Errorf("%v: asked %v, err %v", tt.args, asked, err)
		}
	}
}

func TestE2ESuppressionsDatesAndOffset(t *testing.T) {
	const body = `{"Suppressions":[{"EmailAddress":"a"},{"EmailAddress":"b"},{"EmailAddress":"c"}]}`
	for _, tt := range []struct {
		args  []string
		query string
		rows  string
	}{
		{nil, "", "a b c"},
		{[]string{"--from", "2026-01-02", "--to", "2026-01-05"}, "?fromdate=2026-01-02&todate=2026-01-06", "a b c"},
		{[]string{"--offset", "1"}, "", "b c"},
		{[]string{"--offset", "1", "--limit", "1"}, "", "b"},
		{[]string{"--offset", "3"}, "", ""},
		{[]string{"--offset", "9"}, "", ""},
	} {
		out, _, asked, err := runFake(t, body, 200, `{}`, append([]string{"suppressions", "list"}, tt.args...)...)
		if err != nil {
			t.Fatalf("%v: %v", tt.args, err)
		}
		if len(asked) != 1 || asked[0] != "/message-streams/outbound/suppressions/dump"+tt.query {
			t.Errorf("%v: asked %v", tt.args, asked)
		}
		var rows []struct{ EmailAddress string }
		if err := json.Unmarshal([]byte(out), &rows); err != nil || rows == nil {
			t.Fatalf("%v: %q is not an array: %v", tt.args, out, err)
		}
		var got []string
		for _, r := range rows {
			got = append(got, r.EmailAddress)
		}
		if strings.Join(got, " ") != tt.rows {
			t.Errorf("%v: rows %v, want %q", tt.args, got, tt.rows)
		}
	}
	for _, args := range [][]string{{"--offset", "-1"}, {"--from", "soon"}} {
		cr, err := runCmd(t, 200, body, append([]string{"suppressions", "list"}, args...)...)
		wantExit3(t, err)
		if cr.Hit {
			t.Errorf("%v: refused after a request", args)
		}
	}
}
