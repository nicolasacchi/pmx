package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"

	"github.com/nicolasacchi/pmx/internal/client"
)

// extractList unwraps a Postmark list envelope {"TotalCount":N,"<key>":[...]}
// into the bare array, noting the total on stderr. This keeps --jq paths simple
// and lets the agent row-cap (which only caps top-level arrays) apply. Use it
// only for callers whose request was built with pageParams (so --limit and
// --offset really drive the page); composite commands with a fixed count use
// extractListFixed.
func extractList(data json.RawMessage, key string) json.RawMessage {
	return extractListNote(data, key, offsetFlag, true)
}

// extractListFixed is extractList for callers that send their own fixed count
// and offset 0 (otp, overview): the truncation note is neutral, because
// --limit/--offset would not change the result.
func extractListFixed(data json.RawMessage, key string) json.RawMessage {
	return extractListNote(data, key, 0, false)
}

func extractListNote(data json.RawMessage, key string, sentOffset int, pageable bool) json.RawMessage {
	var wrapper map[string]json.RawMessage
	if json.Unmarshal(data, &wrapper) != nil {
		return data
	}
	arr, ok := wrapper[key]
	if !ok {
		return data
	}
	if tc, ok := wrapper["TotalCount"]; ok && !quietFlag {
		var n int
		if json.Unmarshal(tc, &n) == nil && n > 0 {
			got := jsonLen(arr)
			switch {
			case got+sentOffset >= n:
				fmt.Fprintf(os.Stderr, "%d total\n", n)
			case pageable:
				// stdout stays the bare array; the truncation goes to stderr.
				fmt.Fprintf(os.Stderr, "note: showing %d of %d total from offset %d (truncated; raise --limit up to %d or page with --offset)\n", got, n, sentOffset, maxPageCount)
			default:
				fmt.Fprintf(os.Stderr, "note: showing %d of %d total (truncated)\n", got, n)
			}
		}
	}
	return arr
}

// jsonLen returns the element count of a JSON array (0 if not an array).
func jsonLen(data json.RawMessage) int {
	var arr []json.RawMessage
	if json.Unmarshal(data, &arr) == nil {
		return len(arr)
	}
	return 0
}

// maxPageCount is Postmark's per-request maximum for the count parameter.
const maxPageCount = 500

// pageParams seeds count/offset from the global --limit/--offset flags. Postmark
// caps count at 500 per request and this tool does not auto-page, so a --limit
// above 500 is rejected (exit 3) instead of silently returning fewer rows.
// --limit 0 (unset) uses a default of 100.
func pageParams() (url.Values, error) {
	p := url.Values{}
	count := limitFlag
	if count <= 0 {
		count = 100
	}
	if count > maxPageCount {
		return nil, &client.APIError{
			StatusCode: 422, // pmx maps 422 to exit 3 (validation)
			Detail:     fmt.Sprintf("--limit %d exceeds the Postmark API maximum of %d per request", limitFlag, maxPageCount),
			Hint:       "use --limit 500 or less and page with --offset",
		}
	}
	p.Set("count", strconv.Itoa(count))
	p.Set("offset", strconv.Itoa(offsetFlag))
	return p, nil
}

// addDateParams sets Postmark's fromdate/todate from --from/--to when present.
func addDateParams(p url.Values) error {
	from, err := fromDate()
	if err != nil {
		return err
	}
	to, err := toDate()
	if err != nil {
		return err
	}
	if from != "" {
		p.Set("fromdate", from)
	}
	if to != "" {
		p.Set("todate", to)
	}
	return nil
}

// allFailed is for composite commands whose probes report independently: it
// returns nil unless every probe failed, and then the first API error (which
// carries the exit code), or the first error of any kind.
func allFailed(errs []error) error {
	var first error
	for _, err := range errs {
		if err == nil {
			return nil
		}
		var apiErr, firstAPI *client.APIError
		if first == nil || (errors.As(err, &apiErr) && !errors.As(first, &firstAPI)) {
			first = err
		}
	}
	return first
}

// ReportedError fails a command whose answer is already on stdout: main prints it
// on stderr only, so that stdout stays one JSON document.
type ReportedError struct{ msg string }

func (e *ReportedError) Error() string { return e.msg }

// refusedError returns the error for the items that Postmark refused in an
// answer with HTTP 200 (nil when there are none), and lists them on stderr.
func refusedError(what string, refused []string, total int) error {
	if len(refused) == 0 {
		return nil
	}
	for _, r := range refused {
		fmt.Fprintln(os.Stderr, "  refused:", r)
	}
	return &ReportedError{msg: fmt.Sprintf("Postmark refused %d of %d %s", len(refused), total, what)}
}

// gateWrite is the standard preamble for a destructive verb: --dry-run prints
// and returns handled=true; otherwise the confirm gate runs. Returns handled to
// tell the caller to return immediately (with err).
func gateWrite(action string) (bool, error) {
	if dryRun() {
		_, _ = fmt.Fprintf(os.Stdout, "--dry-run: would %s, no changes made\n", action)
		return true, nil
	}
	if err := requireConfirm(action); err != nil {
		return true, err
	}
	return false, nil
}

// ctx is the shared request context (no global deadline; the client sets its own
// per-request timeout).
func ctx() context.Context { return context.Background() }

// readJSONFile decodes a JSON request body from a file path ("-" reads stdin),
// used by the `--file` write commands. The decoded value is returned as `any`
// so it round-trips through the client's json.Marshal unchanged.
func readJSONFile(path string) (any, error) {
	var raw []byte
	var err error
	if path == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("read body file: %w", err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("parse JSON body from %s: %w", path, err)
	}
	return v, nil
}

// validationError is a mistake found before any request (exit 3).
func validationError(detail, hint string) error {
	return &client.APIError{StatusCode: 422, Detail: detail, Hint: hint} // pmx maps 422 to exit 3
}

// errorCodeNoStream is Postmark's ErrorCode for a message stream that does not exist.
const errorCodeNoStream = 1226

// checkStream fails when the server has no message stream with this id. Lists
// and statistics answer an unknown stream like one without data, so call it when
// a result with --stream is empty. For an archived stream, which streams list
// leaves out, it only warns, also with --quiet: the empty result would mislead. A lookup that fails in any other way says nothing:
// the empty result stands.
func checkStream(c *client.Client, id string) error {
	if id == "" {
		return nil
	}
	data, err := serverGet(c, "message-streams/"+url.PathEscape(id), nil)
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.ErrorCode == errorCodeNoStream) {
		return validationError(fmt.Sprintf("the server has no message stream %q", id), "list the ids with 'pmx streams list'")
	}
	var stream struct{ ArchivedAt string }
	if err == nil && json.Unmarshal(data, &stream) == nil && stream.ArchivedAt != "" {
		fmt.Fprintf(os.Stderr, "warning: message stream %q is archived since %s: list the streams in use with 'pmx streams list'\n", id, stream.ArchivedAt)
	}
	return nil
}

// serverGet / accountGet are thin helpers so command files read cleanly.
func serverGet(c *client.Client, path string, params url.Values) (json.RawMessage, error) {
	return c.Get(ctx(), client.ScopeServer, path, params)
}

func accountGet(c *client.Client, path string, params url.Values) (json.RawMessage, error) {
	return c.Get(ctx(), client.ScopeAccount, path, params)
}
