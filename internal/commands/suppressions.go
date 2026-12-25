package commands

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/nicolasacchi/pmx/internal/client"
	"github.com/spf13/cobra"
)

// suppressions.go follows the messages.go exemplar shape: one file per group,
// package-prefixed identifiers, registered in init() via rootCmd.AddCommand.
//
// Suppressions are managed per message stream (server scope). The group's
// --stream flag (default "outbound") selects which stream's suppression list to
// read or mutate. Suppressing a recipient stops Postmark from sending to them on
// that stream; deleting a suppression reactivates them.

var suppressionsStream string

var (
	suppressionsCreateEmail string
	suppressionsDeleteEmail string
)

func init() {
	rootCmd.AddCommand(suppressionsCmd)
	suppressionsCmd.AddCommand(suppressionsListCmd, suppressionsCreateCmd, suppressionsDeleteCmd)

	suppressionsCmd.PersistentFlags().StringVar(&suppressionsStream, "stream", "outbound", "Message stream id to manage suppressions for")

	suppressionsCreateCmd.Flags().StringVar(&suppressionsCreateEmail, "email", "", "Recipient email to suppress (required)")
	_ = suppressionsCreateCmd.MarkFlagRequired("email")

	suppressionsDeleteCmd.Flags().StringVar(&suppressionsDeleteEmail, "email", "", "Recipient email to delete from suppressions / reactivate (required)")
	_ = suppressionsDeleteCmd.MarkFlagRequired("email")
}

var suppressionsCmd = &cobra.Command{
	Use:   "suppressions",
	Short: "Manage suppressed recipients per message stream",
}

var suppressionsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List suppressed recipients for a message stream",
	Long: `List the suppression dump for a message stream — recipients Postmark will
not send to (hard bounces, spam complaints, or manual suppressions).

--from and --to select by the day the suppression was created, both days
included; a day is a UTC day. Postmark sends the whole list at once: --offset and
--limit cut it here.

Examples:
  pmx suppressions list
  pmx suppressions list --from 7d
  pmx suppressions list --from 2026-06-01 --to 2026-06-01
  pmx suppressions list --stream broadcast
  pmx suppressions list --jq '#.{email:EmailAddress,reason:SuppressionReason}'`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		params := url.Values{}
		if err := addDateParams(params); err != nil {
			return err
		}
		to := params.Get("todate")
		if to != "" {
			next, err := dayAfter(to)
			if err != nil {
				return err
			}
			params.Set("todate", next)
		}
		if offsetFlag < 0 {
			return validationError(fmt.Sprintf("--offset must be 0 or more, got %d", offsetFlag), "")
		}
		data, err := serverGet(c, suppressionsPath("/dump"), params)
		if err != nil {
			return err
		}
		rows := createdUpTo(extractList(data, "Suppressions"), to)
		if jsonLen(rows) == 0 && cmd.Flags().Changed("stream") {
			if err := checkStream(c, suppressionsStream); err != nil {
				return err
			}
		}
		return printData("suppressions.list", skipRows(rows, offsetFlag))
	},
}

// suppressionsPath is the path of the selected stream's suppressions.
func suppressionsPath(suffix string) string {
	return "message-streams/" + url.PathEscape(suppressionsStream) + "/suppressions" + suffix
}

// dayAfter returns the day that follows a YYYY-MM-DD day. The suppression dump
// ends at 00:00 UTC of its todate, although Postmark documents it as inclusive:
// to get a whole day, ask for the next one.
func dayAfter(day string) (string, error) {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return "", err
	}
	return t.AddDate(0, 0, 1).Format(time.DateOnly), nil
}

// createdUpTo drops the suppressions created after the given UTC day ("" keeps
// them all), so that the result of dayAfter stays right if Postmark ever makes
// its bound inclusive. A row without a readable date stays.
func createdUpTo(rows json.RawMessage, day string) json.RawMessage {
	var arr []json.RawMessage
	if day == "" || json.Unmarshal(rows, &arr) != nil {
		return rows
	}
	kept := []json.RawMessage{}
	for _, row := range arr {
		var s struct{ CreatedAt time.Time }
		if json.Unmarshal(row, &s) == nil && s.CreatedAt.UTC().Format(time.DateOnly) > day {
			continue
		}
		kept = append(kept, row)
	}
	out, _ := json.Marshal(kept) // encoding raw rows cannot fail
	return out
}

// skipRows drops the first n elements of a JSON array.
func skipRows(rows json.RawMessage, n int) json.RawMessage {
	var arr []json.RawMessage
	if n == 0 || json.Unmarshal(rows, &arr) != nil {
		return rows
	}
	// Encoding raw rows cannot fail; past the end the result is [].
	out, _ := json.Marshal(append([]json.RawMessage{}, arr[min(n, len(arr)):]...))
	return out
}

var suppressionsCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Suppress a recipient on a message stream",
	Long: `Add a recipient to a message stream's suppression list so Postmark stops
sending to them on that stream.

Examples:
  pmx suppressions create --email customer@example.com --yes
  pmx suppressions create --email customer@example.com --stream broadcast --dry-run`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if handled, err := gateWrite("suppress " + suppressionsCreateEmail + " on stream " + suppressionsStream); handled {
			return err
		}
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		body := map[string]any{
			"Suppressions": []map[string]any{
				{"EmailAddress": suppressionsCreateEmail},
			},
		}
		data, err := c.Post(ctx(), client.ScopeServer, suppressionsPath(""), body)
		if err != nil {
			return err
		}
		return printSuppressionResult(data)
	},
}

var suppressionsDeleteCmd = &cobra.Command{
	Use:   "delete",
	Short: "Delete a suppression (reactivate a recipient) on a message stream",
	Long: `Remove a recipient from a message stream's suppression list, reactivating
delivery to them on that stream.

Examples:
  pmx suppressions delete --email customer@example.com --yes
  pmx suppressions delete --email customer@example.com --stream broadcast --dry-run`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if handled, err := gateWrite("delete suppression " + suppressionsDeleteEmail + " (reactivate)"); handled {
			return err
		}
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		body := map[string]any{
			"Suppressions": []map[string]any{
				{"EmailAddress": suppressionsDeleteEmail},
			},
		}
		data, err := c.Post(ctx(), client.ScopeServer, suppressionsPath("/delete"), body)
		if err != nil {
			return err
		}
		return printSuppressionResult(data)
	},
}

// printSuppressionResult prints the answer of create and delete, then fails if
// an address was refused: Postmark answers 200 and reports the refusal in the
// Status of each address.
func printSuppressionResult(data json.RawMessage) error {
	if err := printData("", data); err != nil {
		return err
	}
	var res struct {
		Suppressions []struct{ Status, Message string }
	}
	if json.Unmarshal(data, &res) != nil {
		return nil
	}
	var refused []string
	for _, s := range res.Suppressions {
		if strings.EqualFold(s.Status, "Failed") {
			refused = append(refused, s.Message)
		}
	}
	return refusedError("addresses", refused, len(res.Suppressions))
}
