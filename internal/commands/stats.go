package commands

import (
	"encoding/json"
	"net/url"

	"github.com/spf13/cobra"
)

// stats.go — outbound delivery statistics (server scope). Every subcommand is a
// read returning a single aggregate object (not a list), so all render via
// printData("", data). The parent owns a persistent --tag filter; --from/--to
// are global. Mirrors the messages.go group shape.

var (
	statsTag    string
	statsStream string
)

func init() {
	rootCmd.AddCommand(statsCmd)
	statsCmd.PersistentFlags().StringVar(&statsTag, "tag", "", "Filter statistics by message tag (e.g. otp)")
	statsCmd.PersistentFlags().StringVar(&statsStream, "stream", "", "Filter statistics by message stream ID (e.g. otp_codes); default: all streams")
	statsCmd.AddCommand(
		statsOutboundCmd,
		statsSendsCmd,
		statsBouncesCmd,
		statsSpamCmd,
		statsOpensCmd,
		statsClicksCmd,
	)
}

var statsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Outbound delivery statistics (server scope)",
	Long: `Outbound delivery statistics for the server, aggregated over a date
range. Use --from/--to to bound the window, --tag to scope to one message tag
and --stream to scope to one message stream (Postmark "messagestream").

Examples:
  pmx stats outbound --from 24h
  pmx stats opens --from 7d --tag otp
  pmx stats outbound --from 24h --stream otp_codes`,
}

// statsRun builds the shared param set (date range + tag + stream), GETs the given path,
// and prints the aggregate object.
func statsRun(path string) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		params := url.Values{}
		if err := addDateParams(params); err != nil {
			return err
		}
		setIfNonEmpty(params, "tag", statsTag)
		setIfNonEmpty(params, "messagestream", statsStream)

		data, err := serverGet(c, path, params)
		if err != nil {
			return err
		}
		if statsAllZero(data) {
			if err := checkStream(c, statsStream); err != nil {
				return err
			}
		}
		return printData("", data)
	}
}

// statsAllZero reports whether no total of the aggregate object is above zero.
func statsAllZero(data json.RawMessage) bool {
	var totals map[string]any
	if json.Unmarshal(data, &totals) != nil {
		return false
	}
	for _, v := range totals {
		if n, ok := v.(float64); ok && n > 0 {
			return false
		}
	}
	return true
}

var statsOutboundCmd = &cobra.Command{
	Use:   "outbound",
	Short: "Aggregate sent/bounce/spam/open totals",
	RunE:  statsRun("stats/outbound"),
}

var statsSendsCmd = &cobra.Command{
	Use:   "sends",
	Short: "Counts of sent messages over the date range",
	RunE:  statsRun("stats/outbound/sends"),
}

var statsBouncesCmd = &cobra.Command{
	Use:   "bounces",
	Short: "Counts of bounced messages over the date range",
	RunE:  statsRun("stats/outbound/bounces"),
}

var statsSpamCmd = &cobra.Command{
	Use:   "spam",
	Short: "Counts of spam complaints over the date range",
	RunE:  statsRun("stats/outbound/spam"),
}

var statsOpensCmd = &cobra.Command{
	Use:   "opens",
	Short: "Counts of message opens over the date range",
	RunE:  statsRun("stats/outbound/opens"),
}

var statsClicksCmd = &cobra.Command{
	Use:   "clicks",
	Short: "Counts of link clicks over the date range",
	RunE:  statsRun("stats/outbound/clicks"),
}
