package logs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/browser"
	"github.com/rootlyhq/rootly-cli/internal/clipboard"
	"github.com/rootlyhq/rootly-cli/internal/logquery"
	"github.com/rootlyhq/rootly-cli/internal/logtail"
	"github.com/rootlyhq/rootly-cli/internal/oauth"
	"github.com/rootlyhq/rootly-cli/internal/printer"
	"github.com/rootlyhq/rootly-cli/internal/termtext"
	logstui "github.com/rootlyhq/rootly-cli/internal/tui/logs"
)

const maxSince = 24 * time.Hour

var tailCmd = &cobra.Command{
	Use:     "tail [query]",
	Aliases: []string{"follow"},
	Short:   "Follow logs as they arrive",
	Long: `Follow logs as they arrive.

In a terminal this opens an interactive view where you can pause, change the query,
load older logs, read the details of a log, and see log patterns and counts. Press ? there to see the keys.

When the output is piped, or with --plain, it prints one log per line, oldest first.
With --format=json each line is one JSON object.

Set your own defaults with ROOTLY_LOGS_SINCE, ROOTLY_LOGS_INTERVAL and
ROOTLY_LOGS_BUFFER, or in ~/.rootly-cli/config.yaml:
  logs:
    since: 1h
    interval: 5s
    buffer: 5000`,
	Example: `  rootly logs tail
  rootly logs tail 'service:api severity:(error OR fatal)'
  rootly logs tail @prod-errors
  rootly logs tail --service=api --plain
  rootly logs tail --severity=error --format=json | jq -r .attributes.body`,
	RunE: runTail,
}

func init() {
	addFilterFlags(tailCmd)
	tailCmd.Flags().Duration("since", 15*time.Minute, "Start with the logs of this last period (max 24h)")
	tailCmd.Flags().Duration("interval", logtail.DefaultInterval, "Time between requests (min 2s)")
	tailCmd.Flags().Int("buffer", 2000, "Number of logs to keep in the interactive view")
	tailCmd.Flags().Bool("plain", false, "Print lines instead of opening the interactive view")
	LogsCmd.AddCommand(tailCmd)
}

// applyTailDefaults fills the flags the user left out from ROOTLY_LOGS_* variables,
// then from the logs section of the config file.
func applyTailDefaults(cmd *cobra.Command) error {
	for _, name := range []string{"since", "interval", "buffer"} {
		key := "logs." + name
		if err := viper.BindEnv(key, "ROOTLY_LOGS_"+strings.ToUpper(name)); err != nil {
			return err
		}
		if cmd.Flags().Changed(name) || !viper.IsSet(key) {
			continue
		}
		if err := cmd.Flags().Set(name, viper.GetString(key)); err != nil {
			return fmt.Errorf("invalid %s setting: %w", key, err)
		}
	}
	return nil
}

func runTail(cmd *cobra.Command, args []string) error {
	if err := applyTailDefaults(cmd); err != nil {
		return err
	}
	since, _ := cmd.Flags().GetDuration("since")
	interval, _ := cmd.Flags().GetDuration("interval")
	buffer, _ := cmd.Flags().GetInt("buffer")
	plain, _ := cmd.Flags().GetBool("plain")
	format := viper.GetString("format")
	debug := viper.GetBool("debug")
	switch {
	case since <= 0 || since > maxSince:
		return fmt.Errorf("--since must be more than 0 and at most 24h")
	case interval < logtail.MinInterval:
		return fmt.Errorf("--interval must be at least %s", logtail.MinInterval)
	case buffer < 1:
		return fmt.Errorf("--buffer must be at least 1")
	case format != "" && format != "table" && format != "json":
		return fmt.Errorf("logs tail supports --format=table and --format=json")
	}

	query, err := buildQuery(cmd, args)
	if err != nil {
		return err
	}
	client, endpoint, err := getAPIClient(cmd.Context(), debug)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if format == "json" || plain || debug || !printer.IsTTY() || !isatty.IsTerminal(os.Stdin.Fd()) {
		poller := logtail.NewPoller(client, query, since, interval)
		return stream(ctx, poller, interval, format == "json", os.Stdout, os.Stderr)
	}

	var options []tea.ProgramOption
	if viper.GetBool("no-color") || os.Getenv("NO_COLOR") != "" {
		options = append(options, tea.WithColorProfile(colorprofile.Ascii))
	}
	return logstui.Run(ctx, logstui.Options{
		Client:      client,
		Query:       query,
		Since:       since,
		Interval:    interval,
		BufferSize:  buffer,
		WebURL:      oauth.DeriveAuthBaseURL(endpoint),
		OpenBrowser: browser.Open,
		Copy:        clipboard.Copy,
		ExpandQuery: logquery.Expand,
	}, options...)
}

type poller interface {
	Poll(ctx context.Context) (logtail.Batch, error)
}

// stream prints logs until ctx is canceled. It gives up when the first request fails
// or when a failure is permanent, and otherwise keeps trying.
func stream(ctx context.Context, source poller, interval time.Duration, asJSON bool, out, errOut io.Writer) error {
	failures := 0
	for first := true; ; first = false {
		batch, err := source.Poll(ctx)
		delay := interval
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil && (first || !logtail.Retryable(err)):
			return fmt.Errorf("failed to follow logs: %w", err)
		case err != nil:
			failures++
			delay = logtail.RetryDelay(err, interval, failures)
			_, _ = fmt.Fprintf(errOut, "Warning: %v (retrying in %s)\n", err, delay)
		default:
			failures = 0
			for i := len(batch.Entries) - 1; i >= 0; i-- {
				if err := writeEntry(out, batch.Entries[i], asJSON); err != nil {
					return fmt.Errorf("failed to print output: %w", err)
				}
			}
			if batch.Missed {
				_, _ = fmt.Fprintln(errOut, "Warning: some logs were skipped because more arrive than the API lets the CLI read. Add a filter to see all of them.")
			}
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func writeEntry(out io.Writer, entry api.LogEntry, asJSON bool) error {
	if asJSON {
		line, err := json.Marshal(entry.Raw)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s\n", line)
		return err
	}
	_, err := fmt.Fprintf(out, "%s %-5s %s %s\n",
		entry.Timestamp.Local().Format(listTimeLayout),
		termtext.Line(entry.Severity), termtext.Line(entry.Service), termtext.Line(entry.Body))
	return err
}
