package commands

import (
	"encoding/json"
	"net/url"
	"sync"

	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(overviewCmd)
}

var overviewCmd = &cobra.Command{
	Use:   "overview",
	Short: "Parallel server health snapshot: delivery stats, recent bounces, suppressions, streams",
	Long: `Fetch a server's headline health signals in parallel — delivery stats,
recent outbound stats, the count of inactive bounces, and the configured
message streams — and emit them as a single JSON object. Each probe reports
independently: a failing call lands under "<name>_error" instead of aborting
the snapshot. When every probe fails (for example a rejected token), the error
is returned with its exit code and no snapshot is printed.

Examples:
  pmx overview
  pmx overview --jq 'inactive_bounces'
  pmx overview --jq '{bounces:inactive_bounces,streams:streams.#}'`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		result := map[string]any{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		probeErrs := make([]error, 4)

		// Delivery stats (bounce rate / inactive totals).
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := serverGet(c, "deliverystats", nil)
			if err != nil {
				probeErrs[0] = err
				mu.Lock()
				result["delivery_stats_error"] = err.Error()
				mu.Unlock()
				return
			}
			var parsed any
			_ = json.Unmarshal(data, &parsed)
			mu.Lock()
			result["delivery_stats"] = parsed
			mu.Unlock()
		}()

		// Outbound sending stats (sent/opens/bounces over the default window).
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := serverGet(c, "stats/outbound", nil)
			if err != nil {
				probeErrs[1] = err
				mu.Lock()
				result["outbound_stats_error"] = err.Error()
				mu.Unlock()
				return
			}
			var parsed any
			_ = json.Unmarshal(data, &parsed)
			mu.Lock()
			result["outbound_stats"] = parsed
			mu.Unlock()
		}()

		// Inactive bounces: the snapshot only needs the server's total, so one
		// row is requested and TotalCount is read.
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := url.Values{}
			p.Set("inactive", "true")
			p.Set("count", "1")
			p.Set("offset", "0")
			data, err := serverGet(c, "bounces", p)
			if err != nil {
				probeErrs[2] = err
				mu.Lock()
				result["inactive_bounces_error"] = err.Error()
				mu.Unlock()
				return
			}
			var page struct {
				TotalCount int `json:"TotalCount"`
			}
			_ = json.Unmarshal(data, &page)
			mu.Lock()
			result["inactive_bounces"] = page.TotalCount
			mu.Unlock()
		}()

		// Configured message streams.
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := serverGet(c, "message-streams", nil)
			if err != nil {
				probeErrs[3] = err
				mu.Lock()
				result["streams_error"] = err.Error()
				mu.Unlock()
				return
			}
			var parsed any
			_ = json.Unmarshal(extractListFixed(data, "MessageStreams"), &parsed)
			mu.Lock()
			result["streams"] = parsed
			mu.Unlock()
		}()

		wg.Wait()
		if err := allFailed(probeErrs); err != nil {
			return err
		}

		out, _ := json.Marshal(result)
		return printData("", out)
	},
}
