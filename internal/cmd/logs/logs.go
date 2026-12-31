// Package logs implements the commands that read Rootly Observability logs.
package logs

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/config"
	"github.com/rootlyhq/rootly-cli/internal/features"
	"github.com/rootlyhq/rootly-cli/internal/logquery"
	"github.com/rootlyhq/rootly-cli/internal/oauth"
)

// LogsCmd is the parent command for Observability logs.
var LogsCmd = &cobra.Command{
	Use:     "logs",
	Aliases: []string{"log"},
	Short:   "Search and follow Observability logs",
	Long: `Search, follow, count and group the logs stored in Rootly Observability.

Queries use the same syntax as the Logs page in Rootly:
  service:api severity:error        both filters must match
  severity:(error OR fatal)         either value matches
  @http.status_code:502             match a log attribute
  service:pay*                      match a prefix
  timeout -service:cron             text search, without one service
  @prod-errors                      a query saved with 'rootly logs queries save'

Put the query in quotes. The --service, --severity and --index flags add to it.

You need a personal or Global API key, or 'rootly login', and permission to read
logs. Rootly allows 60 Observability requests per minute for each token.`,
	Example: `  rootly logs tail 'service:api severity:error'
  rootly logs list timeout --service=api --from=6h
  rootly logs counts --severity=error --group-by=service
  rootly logs patterns --flagged`,
}

var relativeTimePattern = regexp.MustCompile(`^\d{1,6}[smhd]$`)

func getAPIClient(ctx context.Context, debug bool) (*api.Client, string, error) {
	token := viper.GetString("api_key")
	if token == "" && !oauth.HasTokens() {
		return nil, "", fmt.Errorf("authentication required: run 'rootly login' or set ROOTLY_API_KEY")
	}
	endpoint := viper.GetString("api_host")
	if endpoint == "" {
		endpoint = config.DefaultEndpoint
	}
	client, err := api.NewClient(&config.Config{APIKey: token, Endpoint: endpoint, Debug: debug})
	if err != nil {
		return nil, "", err
	}
	if !features.Enabled(features.ObservabilityLogs) {
		features.Refresh(ctx, client)
	}
	return client, endpoint, nil
}

func addFilterFlags(cmd *cobra.Command) {
	cmd.Flags().StringSlice("service", nil, "Only logs from these services")
	cmd.Flags().StringSlice("severity", nil, "Only these severities (trace, debug, info, warn, error, fatal)")
	cmd.Flags().StringSlice("index", nil, "Only logs in these indexes")
}

func addWindowFlags(cmd *cobra.Command) {
	cmd.Flags().String("from", "1h", "Start of the time range: 30m, 6h, 2d or an ISO 8601 time")
	cmd.Flags().String("to", "", "End of the time range, in the same formats (default now)")
}

func windowFlags(cmd *cobra.Command) (from, to string) {
	from, _ = cmd.Flags().GetString("from")
	to, _ = cmd.Flags().GetString("to")
	return normalizeTime(from), normalizeTime(to)
}

func normalizeTime(value string) string {
	value = strings.TrimSpace(value)
	if relativeTimePattern.MatchString(value) {
		return "now-" + value
	}
	return value
}

// buildQuery joins the query arguments and the filter flags into one query.
func buildQuery(cmd *cobra.Command, args []string) (string, error) {
	query, err := logquery.Expand(strings.Join(args, " "))
	if err != nil {
		return "", err
	}
	var parts []string
	if query != "" {
		parts = append(parts, query)
	}
	for _, field := range []string{"service", "severity", "index"} {
		values, _ := cmd.Flags().GetStringSlice(field)
		if clause := logquery.Field(field, values...); clause != "" {
			parts = append(parts, clause)
		}
	}
	return strings.Join(parts, " "), nil
}

// notef prints a hint to stderr, so that piped data stays clean.
func notef(format string, args ...interface{}) {
	if !viper.GetBool("quiet") {
		fmt.Fprintf(os.Stderr, "\n"+format+"\n", args...)
	}
}

func noteWarnings(warnings []api.ObservabilityWarning) {
	for _, warning := range warnings {
		notef("%s", warning.Detail)
	}
}
