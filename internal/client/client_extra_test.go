package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryOn429ThenSuccess(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := newTestClient(srv, "srv", "")
	data, err := c.Get(context.Background(), ScopeServer, "server", nil)
	if err != nil {
		t.Fatalf("expected success after retry, got %v", err)
	}
	if hits.Load() != 2 {
		t.Errorf("expected 2 hits (429 then 200), got %d", hits.Load())
	}
	if string(data) != `{"ok":true}` {
		t.Errorf("body = %s", data)
	}
}

func TestServerErrorExhaustsAndFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newTestClient(srv, "srv", "")
	c.maxRetries = 0 // fail fast, no backoff sleeps in the test
	_, err := c.Get(context.Background(), ScopeServer, "server", nil)
	if err == nil {
		t.Fatal("expected error on 500")
	}
	apiErr, ok := err.(*APIError)
	if !ok || apiErr.StatusCode != 500 {
		t.Errorf("want 500 APIError, got %v", err)
	}
}

func TestNoContentReturnsEmptyObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := newTestClient(srv, "srv", "")
	data, err := c.Delete(context.Background(), ScopeServer, "templates/1")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if string(data) != "{}" {
		t.Errorf("204 body = %q, want {}", data)
	}
}

func TestPostSendsBodyAndContentType(t *testing.T) {
	var gotCT string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"MessageID":"x"}`))
	}))
	defer srv.Close()

	c := newTestClient(srv, "srv", "")
	_, err := c.Post(context.Background(), ScopeServer, "email", map[string]any{"From": "a@b.com", "Subject": "hi"})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if gotCT != "application/json" {
		t.Errorf("Content-Type = %q", gotCT)
	}
	if gotBody["From"] != "a@b.com" || gotBody["Subject"] != "hi" {
		t.Errorf("body round-trip failed: %v", gotBody)
	}
}

func TestBaseURLEnvOverride(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	t.Setenv("POSTMARK_API_BASE_URL", srv.URL+"/")
	c := New("srv", "", false) // no explicit baseURL; should pick up the env
	if _, err := c.Get(context.Background(), ScopeServer, "server", nil); err != nil {
		t.Fatalf("env-base-url request failed: %v", err)
	}
}

func countingServer(status int, hits *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
	}))
}

func TestWriteNot5xxRetried(t *testing.T) {
	for _, call := range []func(c *Client) error{
		func(c *Client) error {
			_, err := c.Post(context.Background(), ScopeServer, "email", map[string]string{"To": "a@b.c"})
			return err
		},
		func(c *Client) error {
			_, err := c.Patch(context.Background(), ScopeServer, "server", map[string]string{"Name": "x"})
			return err
		},
	} {
		var hits atomic.Int32
		srv := countingServer(http.StatusBadGateway, &hits)
		c := newTestClient(srv, "srv", "")
		if err := call(c); err == nil {
			t.Fatal("expected error")
		}
		srv.Close()
		if hits.Load() != 1 {
			t.Errorf("write sent %d times on 502, want exactly 1", hits.Load())
		}
	}
}

func TestPost429IsRetried(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := newTestClient(srv, "srv", "")
	if _, err := c.Post(context.Background(), ScopeServer, "email", map[string]string{"To": "a@b.c"}); err != nil {
		t.Fatalf("err: %v", err)
	}
	if hits.Load() != 2 {
		t.Errorf("hits = %d, want 2", hits.Load())
	}
}

func TestPostReadRetriedOn5xx(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := newTestClient(srv, "srv", "")
	if _, err := c.PostRead(context.Background(), ScopeServer, "templates/validate", map[string]string{"a": "b"}); err != nil {
		t.Fatalf("err: %v", err)
	}
	if hits.Load() != 2 {
		t.Errorf("hits = %d, want 2", hits.Load())
	}
}

func TestRetryAfterCapped(t *testing.T) {
	if d := retryDelay(0, "3600"); d != 60*time.Second {
		t.Errorf("Retry-After 3600 -> %s, want 60s", d)
	}
}

func TestDryRunBlocksWritesAllowsReads(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := newTestClient(srv, "srv", "acct").WithDryRun(true)
	ctx := context.Background()
	_, _ = c.Post(ctx, ScopeServer, "email", map[string]string{"a": "b"})
	_, _ = c.Put(ctx, ScopeServer, "templates/1", map[string]string{"a": "b"})
	_, _ = c.Patch(ctx, ScopeServer, "server", map[string]string{"a": "b"})
	_, _ = c.Delete(ctx, ScopeServer, "templates/1")
	if len(methods) != 0 {
		t.Fatalf("dry-run sent writes: %v", methods)
	}
	_, _ = c.Get(ctx, ScopeServer, "server", nil)
	_, _ = c.PostRead(ctx, ScopeServer, "templates/validate", map[string]string{"a": "b"})
	if len(methods) != 2 {
		t.Errorf("reads under dry-run = %v, want GET+POST", methods)
	}
}
