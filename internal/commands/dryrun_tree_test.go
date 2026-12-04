package commands

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		isRead := r.Method == http.MethodGet || r.Method == http.MethodHead ||
			(r.Method == http.MethodPost && r.URL.Path == "/templates/validate")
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
		args = append(args, "x", "--dry-run", "--yes")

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
	if len(writes) > 0 {
		t.Fatalf("--dry-run sent state-changing requests: %v", writes)
	}
}
