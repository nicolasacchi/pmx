package commands

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// messages.go is the EXEMPLAR command group — every other server-scope group
// (bounces, stats, suppressions, templates, streams, server, webhooks,
// inbound-rules) follows this shape:
//   - one file per group, package `commands`
//   - all package-level identifiers prefixed with the group name (no collisions)
//   - register in init() via rootCmd.AddCommand (no edits to root.go)
//   - read via serverGet/accountGet, write via c.Post/Put/Patch/Delete + gateWrite
//   - list commands unwrap the Postmark envelope with extractList(data, "<Key>")
//     and render through printData("group.sub", data)

var (
	messagesRecipient string
	messagesTag       string
	messagesStatus    string
	messagesStream    string
	messagesFromEmail string
	messagesSubject   string
)

func init() {
	rootCmd.AddCommand(messagesCmd)
	messagesCmd.AddCommand(messagesOutboundCmd, messagesInboundCmd)
	messagesOutboundCmd.AddCommand(messagesOutboundGetCmd, messagesOutboundDumpCmd, messagesOutboundEventsCmd)
	messagesInboundCmd.AddCommand(messagesInboundGetCmd, messagesInboundDumpCmd)

	of := messagesOutboundCmd.Flags()
	of.StringVar(&messagesRecipient, "recipient", "", "Filter by recipient email")
	of.StringVar(&messagesFromEmail, "from-email", "", "Filter by sender email (Postmark 'fromemail')")
	of.StringVar(&messagesTag, "tag", "", "Filter by message tag (set via X-PM-Tag; OTP mail may not carry one)")
	of.StringVar(&messagesStatus, "status", "", "Filter by status: queued, sent, processed (same as sent), bounced")
	of.StringVar(&messagesStream, "stream", "", "Filter by message stream id (e.g. outbound)")
	of.StringVar(&messagesSubject, "subject", "", "Filter by subject")

	inf := messagesInboundCmd.Flags()
	inf.StringVar(&messagesRecipient, "recipient", "", "Filter by recipient email")
	inf.StringVar(&messagesFromEmail, "from-email", "", "Filter by sender email")
	inf.StringVar(&messagesSubject, "subject", "", "Filter by subject")
}

var messagesCmd = &cobra.Command{
	Use:   "messages",
	Short: "Search outbound/inbound messages and trace delivery (server scope)",
}

// --- outbound -------------------------------------------------------------

var messagesOutboundCmd = &cobra.Command{
	Use:   "outbound",
	Short: "List outbound messages (the OTP delivery lens)",
	Long: `Search outbound messages. Postmark tracks SMTP-sent mail (like the
passwordless OTP) the same as API-sent mail, so this returns OTP traffic too.

Examples:
  pmx messages outbound --recipient customer@example.com --from 2d
  pmx messages outbound --status bounced --from 24h
  pmx messages outbound --tag otp --jq '#.{id:MessageID,status:Status,at:ReceivedAt}'`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		status, err := messagesCheckStatus(messagesStatus)
		if err != nil {
			return err
		}
		params, err := pageParams()
		if err != nil {
			return err
		}
		if err := addDateParams(params); err != nil {
			return err
		}
		setIfNonEmpty(params, "recipient", messagesRecipient)
		setIfNonEmpty(params, "fromemail", messagesFromEmail)
		setIfNonEmpty(params, "tag", messagesTag)
		setIfNonEmpty(params, "status", status)
		setIfNonEmpty(params, "messagestream", messagesStream)
		setIfNonEmpty(params, "subject", messagesSubject)

		data, err := serverGet(c, "messages/outbound", params)
		if err != nil {
			return err
		}
		rows := extractList(data, "Messages")
		if jsonLen(rows) == 0 && offsetFlag == 0 {
			if err := checkStream(c, messagesStream); err != nil {
				return err
			}
		}
		return printData("messages.outbound", rows)
	},
}

// messagesStatuses are the values that Postmark filters outbound messages on.
// Any other value is not refused by the API: it returns every message.
var messagesStatuses = []string{"queued", "sent", "processed", "bounced"}

// messagesCheckStatus returns --status in lower case, or a validation error.
func messagesCheckStatus(value string) (string, error) {
	status := strings.ToLower(value)
	if status == "" || slices.Contains(messagesStatuses, status) {
		return status, nil
	}
	hint := ""
	if status == "delivered" {
		hint = "Postmark cannot filter on delivery: see one message with 'pmx messages outbound events <messageid>', or the totals with 'pmx stats outbound' and 'pmx bounces list'"
	}
	return "", validationError(fmt.Sprintf("invalid --status %q: use one of %s", value, strings.Join(messagesStatuses, ", ")), hint)
}

var messagesOutboundGetCmd = &cobra.Command{
	Use:   "get <messageid>",
	Short: "Get full details for one outbound message",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := serverGet(c, "messages/outbound/"+url.PathEscape(args[0])+"/details", nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var messagesOutboundDumpCmd = &cobra.Command{
	Use:   "dump <messageid>",
	Short: "Get the raw rendered body of an outbound message",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := serverGet(c, "messages/outbound/"+url.PathEscape(args[0])+"/dump", nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var messagesOutboundEventsCmd = &cobra.Command{
	Use:   "events <messageid>",
	Short: "Show the delivery/open/click/bounce event timeline for a message",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := serverGet(c, "messages/outbound/"+url.PathEscape(args[0])+"/details", nil)
		if err != nil {
			return err
		}
		// MessageEvents is the timeline embedded in the details payload.
		var details struct {
			MessageEvents json.RawMessage `json:"MessageEvents"`
		}
		if json.Unmarshal(data, &details) == nil && details.MessageEvents != nil {
			data = details.MessageEvents
		}
		return printData("", data)
	},
}

// --- inbound --------------------------------------------------------------

var messagesInboundCmd = &cobra.Command{
	Use:   "inbound",
	Short: "List inbound messages",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		params, err := pageParams()
		if err != nil {
			return err
		}
		if err := addDateParams(params); err != nil {
			return err
		}
		setIfNonEmpty(params, "recipient", messagesRecipient)
		setIfNonEmpty(params, "fromemail", messagesFromEmail)
		setIfNonEmpty(params, "subject", messagesSubject)

		data, err := serverGet(c, "messages/inbound", params)
		if err != nil {
			return err
		}
		return printData("messages.inbound", extractList(data, "InboundMessages"))
	},
}

var messagesInboundGetCmd = &cobra.Command{
	Use:   "get <messageid>",
	Short: "Get full details for one inbound message",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := serverGet(c, "messages/inbound/"+url.PathEscape(args[0])+"/details", nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var messagesInboundDumpCmd = &cobra.Command{
	Use:   "dump <messageid>",
	Short: "Get the raw body of an inbound message",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := serverGet(c, "messages/inbound/"+url.PathEscape(args[0])+"/dump", nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

// setIfNonEmpty sets a query param only when the value is non-empty.
func setIfNonEmpty(p url.Values, key, value string) {
	if value != "" {
		p.Set(key, value)
	}
}
