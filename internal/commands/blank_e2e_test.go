package commands

import (
	"errors"
	"strings"
	"testing"

	"github.com/nicolasacchi/pmx/internal/client"
	"github.com/spf13/cobra"
)

// A blank value must not drop the filter and return the mail of other
// recipients: it fails before any request.
func TestBlankValuesAreRefused(t *testing.T) {
	for _, tt := range []struct {
		want string
		args []string
	}{
		{"argument 1", []string{"otp", ""}},
		{"argument 1", []string{"otp", " \t"}},
		{"argument 1", []string{"bounces", "get", ""}},
		{"argument 1", []string{"templates", "delete", "", "--yes"}},
		{"--recipient", []string{"messages", "outbound", "--recipient", ""}},
		{"--tag", []string{"messages", "outbound", "--recipient", "jane@example.com", "--tag", ""}},
		{"--recipient", []string{"messages", "inbound", "--recipient", ""}},
		{"--email", []string{"bounces", "list", "--email", ""}},
		{"--message-id", []string{"bounces", "list", "--message-id", " "}},
		{"--stream", []string{"suppressions", "list", "--stream", ""}},
		{"--stream", []string{"stats", "outbound", "--stream", ""}},
		{"--from", []string{"messages", "outbound", "--from", ""}},
		{"--project", []string{"messages", "outbound", "--project", ""}},
	} {
		cr, err := runCmd(t, 200, "", tt.args...)
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || !strings.Contains(err.Error(), tt.want+" is blank") || !strings.Contains(err.Error(), "shell variable") {
			t.Errorf("%q: err = %v", tt.args, err)
		}
		if cr.Hit {
			t.Errorf("%q: sent %s %s?%s", tt.args, cr.Method, cr.Path, cr.RawQuery)
		}
	}
}

func TestBlankValuesThatStayValid(t *testing.T) {
	if err := refuseBlank(&cobra.Command{Use: cobra.ShellCompRequestCmd}, []string{""}); err != nil {
		t.Errorf("shell completion: err = %v", err)
	}
	args := []string{"messages", "outbound", "--jq", "", "--server-token", ""}
	if _, err := runCmd(t, 200, "", args...); err != nil {
		t.Errorf("%q: err = %v", args, err)
	}
}
