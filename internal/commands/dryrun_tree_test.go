package commands

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nicolasacchi/pmx/internal/client"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// leafCommands collects every runnable leaf in the command tree with its path.
func leafCommands(c *cobra.Command, path []string, out *[][]string) {
	subs := c.Commands()
	if len(subs) == 0 {
		*out = append(*out, path)
		return
	}
	for _, s := range subs {
		leafCommands(s, append(append([]string{}, path...), s.Name()), out)
	}
}

// TestDryRunNeverSendsAWrite walks the whole command tree with --dry-run (and
// --yes, so the per-verb gate cannot be what stops the request) and fails if
// any state-changing request reaches the server. Read-only POSTs
// (templates/validate) are the only allowed non-GET.
func TestDryRunNeverSendsAWrite(t *testing.T) {
	var mu sync.Mutex
	var writes []string
	var gets int
	var validatePosts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		isRead := r.Method == http.MethodGet || r.Method == http.MethodHead ||
			(r.Method == http.MethodPost && r.URL.Path == "/templates/validate")
		if r.Method == http.MethodGet {
			gets++
		}
		if r.Method == http.MethodPost && r.URL.Path == "/templates/validate" {
			validatePosts++
		}
		if !isRead {
			writes = append(writes, r.Method+" "+r.URL.Path)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	var leaves [][]string
	leafCommands(rootCmd, nil, &leaves)
	if len(leaves) < 30 {
		t.Fatalf("command tree walk found only %d leaves", len(leaves))
	}

	body := tmpJSON(t, `{"a":1}`)
	for _, path := range leaves {
		if path[0] == "config" || path[0] == "help" || path[0] == "completion" {
			continue
		}
		// Find the leaf to fill every local flag with a plausible value.
		leaf, _, _ := rootCmd.Find(path)
		args := append([]string{}, path...)
		leaf.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			// send-template wants exactly one of --template-id / --alias.
			if f.Name == "template-id" && path[len(path)-1] == "send-template" {
				return
			}
			switch f.Value.Type() {
			case "bool":
			case "int", "int64":
				args = append(args, "--"+f.Name, "1")
			case "string":
				v := "x"
				if strings.Contains(f.Name, "file") {
					v = body
				}
				args = append(args, "--"+f.Name, v)
			}
		})
		// Add a positional only where the command accepts one (NoArgs commands
		// such as templates validate would otherwise die on an arg error).
		if leaf.Args == nil || leaf.Args(leaf, []string{"x"}) == nil {
			args = append(args, "x")
		}
		args = append(args, "--dry-run", "--yes")

		t.Setenv("POSTMARK_API_BASE_URL", srv.URL)
		t.Setenv("POSTMARK_SERVER_TOKEN", "srv-tok")
		t.Setenv("POSTMARK_ACCOUNT_TOKEN", "acct-tok")
		t.Setenv("HOME", t.TempDir())
		restore := silenceStdout()
		resetFlags(rootCmd)
		rootCmd.SetArgs(args)
		_ = rootCmd.Execute() // arg errors are fine; we only assert on wire traffic
		restore()
	}
	mu.Lock()
	defer mu.Unlock()
	if gets == 0 {
		t.Fatal("no GET reached the server: reads under --dry-run (or the base-URL env) are broken")
	}
	if validatePosts == 0 {
		t.Fatal("POST /templates/validate (read-only POST) never reached the server under --dry-run")
	}
	if len(writes) > 0 {
		t.Fatalf("--dry-run sent state-changing requests: %v", writes)
	}
}

// TestDryRunClientChokepoint builds the client exactly as the commands do
// (getClient, so the root.go WithDryRun(dryRun()) wiring is covered) and proves
// that with --dry-run every write method is suppressed while Get and the
// read-only PostRead still reach the server.
func TestDryRunClientChokepoint(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.Method]++
		mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	t.Setenv("POSTMARK_API_BASE_URL", srv.URL)
	t.Setenv("POSTMARK_SERVER_TOKEN", "srv-tok")
	t.Setenv("POSTMARK_ACCOUNT_TOKEN", "acct-tok")
	t.Setenv("HOME", t.TempDir())

	dryRunFlag = true
	defer func() { dryRunFlag = false }()
	c, err := getClient(nil)
	if err != nil {
		t.Fatal(err)
	}
	restore := silenceStdout()
	defer restore()
	body := map[string]any{"a": 1}
	if _, err := c.Post(ctx(), client.ScopeServer, "email", body); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put(ctx(), client.ScopeServer, "x", body); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Patch(ctx(), client.ScopeServer, "x", body); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Delete(ctx(), client.ScopeServer, "x"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(hits) != 0 {
		t.Fatalf("dry-run sent writes: %v", hits)
	}
	mu.Unlock()

	if _, err := c.Get(ctx(), client.ScopeServer, "server", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PostRead(ctx(), client.ScopeServer, "templates/validate", body); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits["GET"] != 1 || hits["POST"] != 1 || len(hits) != 2 {
		t.Fatalf("reads under --dry-run: hits = %v, want 1 GET + 1 POST", hits)
	}
}
