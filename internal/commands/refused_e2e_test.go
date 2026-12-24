package commands

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Postmark answers HTTP 200 also when it refuses an item: the answer must be
// printed and the command must fail.
func TestE2ERefusedItemsFailTheCommand(t *testing.T) {
	batch := tmpJSON(t, `[{"To":"a@example.com"},{"To":"b@example.com"}]`)
	tests := []struct {
		name, body, wantErr, wantStderr string
		args                            []string
	}{
		{name: "suppress refused", args: []string{"suppressions", "create", "--email", "a@example.com"},
			body:    `{"Suppressions":[{"EmailAddress":"a@example.com","Status":"Failed","Message":"no authority"}]}`,
			wantErr: "refused 1 of 1 addresses", wantStderr: "no authority"},
		{name: "reactivate refused", args: []string{"suppressions", "delete", "--email", "a@example.com"},
			body:    `{"Suppressions":[{"EmailAddress":"a@example.com","Status":"Failed","Message":"no authority"}]}`,
			wantErr: "refused 1 of 1 addresses", wantStderr: "no authority"},
		{name: "suppressed", args: []string{"suppressions", "create", "--email", "a@example.com"},
			body: `{"Suppressions":[{"EmailAddress":"a@example.com","Status":"Suppressed","Message":null}]}`},
		{name: "reactivated", args: []string{"suppressions", "delete", "--email", "a@example.com"},
			body: `{"Suppressions":[{"EmailAddress":"a@example.com","Status":"Deleted","Message":null}]}`},
		{name: "batch all refused", args: []string{"email", "send-batch", "--file", batch},
			body:    `[{"ErrorCode":406,"Message":"inactive recipient"},{"ErrorCode":300,"Message":"invalid From"}]`,
			wantErr: "refused 2 of 2 messages", wantStderr: "message 2: ErrorCode 300: invalid From"},
		{name: "batch partly refused", args: []string{"email", "send-batch", "--file", batch},
			body:    `[{"ErrorCode":0,"Message":"OK"},{"ErrorCode":406,"Message":"inactive recipient"}]`,
			wantErr: "refused 1 of 2 messages", wantStderr: "message 2: ErrorCode 406"},
		{name: "batch sent", args: []string{"email", "send-batch", "--file", batch},
			body: `[{"ErrorCode":0,"Message":"OK"},{"ErrorCode":0,"Message":"OK"}]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, _, err := runWithHandler(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tt.body)
			}, append(tt.args, "--yes", "--json")...)
			var got, want any
			if json.Unmarshal([]byte(stdout), &got) != nil || json.Unmarshal([]byte(tt.body), &want) != nil || !jsonEqual(got, want) {
				t.Errorf("stdout = %s, want the answer %s", stdout, tt.body)
			}
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			var reported *ReportedError
			if !errors.As(err, &reported) || !strings.Contains(err.Error(), tt.wantErr) || !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("err = %v, stderr = %q", err, stderr)
			}
		})
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestE2EOtpFindsSuppressionsOnEveryStream(t *testing.T) {
	failing := ""
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/message-streams":
			_, _ = io.WriteString(w, `{"MessageStreams":[{"ID":"outbound","MessageStreamType":"Transactional"},
				{"ID":"inbound","MessageStreamType":"Inbound"},{"ID":"codes","MessageStreamType":"Transactional"}]}`)
		case failing != "" && strings.Contains(p, failing):
			w.WriteHeader(http.StatusUnprocessableEntity)
		case p == "/message-streams/codes/suppressions/dump":
			_, _ = io.WriteString(w, `{"Suppressions":[{"EmailAddress":"user@example.com","SuppressionReason":"ManualSuppression"},
				{"EmailAddress":"other@example.com","SuppressionReason":"HardBounce"}]}`)
		default:
			_, _ = io.WriteString(w, `{"TotalCount":0,"Messages":[],"Bounces":[],"Suppressions":[]}`)
		}
	}
	run := func(t *testing.T) (got map[string]any) {
		t.Helper()
		stdout, _, queries, err := runWithHandler(t, handler, "otp", "User@example.com", "--from", "7d", "--json")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatal(err)
		}
		if _, ok := queries["/message-streams/inbound/suppressions/dump"]; ok {
			t.Error("an inbound stream has no suppressions")
		}
		q := queries["/message-streams/codes/suppressions/dump"]
		if q.Get("EmailAddress") != "User@example.com" || q.Has("fromdate") {
			t.Errorf("query = %v", q)
		}
		return got
	}

	got := run(t)
	want := `[{"EmailAddress":"user@example.com","MessageStream":"codes","SuppressionReason":"ManualSuppression"}]`
	if b, _ := json.Marshal(got["suppressions"]); string(b) != want || got["suppression_count"] != 1.0 {
		t.Errorf("suppressions = %s", b)
	}

	// A stream that cannot be read must not look clean.
	failing = "codes"
	got = run(t)
	if msg, _ := got["suppressions_error"].(string); !strings.Contains(msg, "stream codes") {
		t.Errorf("suppressions_error = %q", msg)
	}
	if _, ok := got["suppressions"]; ok {
		t.Error("an unknown state is reported as no suppression")
	}
}
