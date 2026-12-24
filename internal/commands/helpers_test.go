package commands

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nicolasacchi/pmx/internal/client"
)

func TestExtractList(t *testing.T) {
	quietFlag = true
	defer func() { quietFlag = false }()

	data := json.RawMessage(`{"TotalCount":2,"Messages":[{"MessageID":"a"},{"MessageID":"b"}]}`)
	got := extractList(data, "Messages")
	if jsonLen(got) != 2 {
		t.Errorf("extractList len = %d, want 2", jsonLen(got))
	}

	// Missing key → original data unchanged.
	same := extractList(json.RawMessage(`{"X":1}`), "Messages")
	if string(same) != `{"X":1}` {
		t.Errorf("missing key should pass through, got %s", same)
	}
}

func TestJSONLen(t *testing.T) {
	if jsonLen(json.RawMessage(`[1,2,3]`)) != 3 {
		t.Error("array len")
	}
	if jsonLen(json.RawMessage(`{"a":1}`)) != 0 {
		t.Error("non-array should be 0")
	}
}

func TestPageParams(t *testing.T) {
	defer func() { limitFlag, offsetFlag = 50, 0 }()

	limitFlag, offsetFlag = 25, 100
	p, err := pageParams()
	if err != nil || p.Get("count") != "25" || p.Get("offset") != "100" {
		t.Errorf("pageParams = %v, %v", p, err)
	}

	limitFlag = 500 // the API maximum is accepted
	if p, err := pageParams(); err != nil || p.Get("count") != "500" {
		t.Errorf("limit 500 = %v, %v", p, err)
	}

	limitFlag = 1000 // over Postmark's 500 cap -> validation error, exit 3
	_, err = pageParams()
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || !strings.Contains(err.Error(), "500") {
		t.Errorf("limit 1000 err = %v, want validation exit 3 naming 500", err)
	}

	limitFlag = 0 // unset -> sane default
	if p, _ := pageParams(); p.Get("count") != "100" {
		t.Errorf("count default = %s, want 100", p.Get("count"))
	}
}

func TestExtractListTruncationNote(t *testing.T) {
	defer func() { offsetFlag = 0 }()
	capture := func(data string) string {
		old := os.Stderr
		r, w, _ := os.Pipe()
		os.Stderr = w
		out := extractList(json.RawMessage(data), "Items")
		w.Close()
		os.Stderr = old
		if string(out) != `[1,2]` {
			t.Errorf("stdout shape changed: %s", out)
		}
		b, _ := io.ReadAll(r)
		return string(b)
	}
	if got := capture(`{"TotalCount":7,"Items":[1,2]}`); !strings.Contains(got, "showing 2 of 7") {
		t.Errorf("missing truncation note: %q", got)
	}
	if got := capture(`{"TotalCount":2,"Items":[1,2]}`); strings.Contains(got, "truncated") {
		t.Errorf("unexpected truncation note: %q", got)
	}
}

func TestExtractListFixedNoPagingHint(t *testing.T) {
	defer func() { offsetFlag = 0 }()
	offsetFlag = 40 // global flag the fixed-count callers never send
	old := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	out := extractListFixed(json.RawMessage(`{"TotalCount":30,"Items":[1,2]}`), "Items")
	w.Close()
	os.Stderr = old
	if string(out) != `[1,2]` {
		t.Errorf("stdout shape changed: %s", out)
	}
	b, _ := io.ReadAll(r)
	got := string(b)
	if !strings.Contains(got, "showing 2 of 30") || strings.Contains(got, "--limit") || strings.Contains(got, "--offset") {
		t.Errorf("fixed-count note should be neutral, got %q", got)
	}
}

func TestAddDateParams(t *testing.T) {
	defer func() { fromFlag, toFlag = "", "" }()

	fromFlag, toFlag = "2026-06-01", "2026-06-29"
	p := url.Values{}
	if err := addDateParams(p); err != nil {
		t.Fatalf("err: %v", err)
	}
	if p.Get("fromdate") != "2026-06-01" || p.Get("todate") != "2026-06-29" {
		t.Errorf("date params = %v", p)
	}

	// Unset flags add nothing.
	fromFlag, toFlag = "", ""
	p2 := url.Values{}
	if err := addDateParams(p2); err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(p2) != 0 {
		t.Errorf("no date flags should add no params, got %v", p2)
	}

	// An invalid value is a validation error (exit 3) that names the flag.
	for name, flag := range map[string]*string{"--from": &fromFlag, "--to": &toFlag} {
		*flag = "garbage"
		err := addDateParams(url.Values{})
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || !strings.Contains(err.Error(), name) {
			t.Errorf("invalid %s: err = %v, want validation exit 3 naming the flag", name, err)
		}
		*flag = ""
	}
}

func TestSetIfNonEmpty(t *testing.T) {
	p := url.Values{}
	setIfNonEmpty(p, "a", "x")
	setIfNonEmpty(p, "b", "")
	if p.Get("a") != "x" {
		t.Error("non-empty value should be set")
	}
	if _, ok := p["b"]; ok {
		t.Error("empty value should not be set")
	}
}

func TestFirstMessageID(t *testing.T) {
	if got := firstMessageID(json.RawMessage(`[{"MessageID":"a"},{"MessageID":"b"}]`)); got != "a" {
		t.Errorf("got %q, want a", got)
	}
	if got := firstMessageID(json.RawMessage(`[]`)); got != "" {
		t.Errorf("empty array should yield empty id, got %q", got)
	}
}

func TestReadJSONFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "body.json")
	if err := os.WriteFile(path, []byte(`{"From":"a@b.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := readJSONFile(path)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	m, ok := v.(map[string]any)
	if !ok || m["From"] != "a@b.com" {
		t.Errorf("parsed body = %v", v)
	}

	if _, err := readJSONFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("missing file should error")
	}

	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{not json`), 0o600)
	if _, err := readJSONFile(bad); err == nil {
		t.Error("invalid JSON should error")
	}
}
