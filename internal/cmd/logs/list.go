package logs

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/printer"
	"github.com/rootlyhq/rootly-cli/internal/termtext"
)

const listTimeLayout = "2006-01-02 15:04:05.000"

var listCmd = &cobra.Command{
	Use:     "list [query]",
	Aliases: []string{"search"},
	Short:   "Search logs, newest first",
	Example: `  rootly logs list 'service:api timeout'
  rootly logs list --severity=error,fatal --from=6h
  rootly logs list 'trace_id:0af7651916cd43dd8448eb211c80319c' --from=2d --format=json`,
	RunE: runList,
}

func init() {
	addFilterFlags(listCmd)
	addWindowFlags(listCmd)
	listCmd.Flags().Int("page-size", 25, "Results per page (max 50)")
	listCmd.Flags().String("cursor", "", "Continue from the cursor of the previous page")
	LogsCmd.AddCommand(listCmd)
}

func runList(cmd *cobra.Command, args []string) error {
	client, _, err := getAPIClient(cmd.Context(), viper.GetBool("debug"))
	if err != nil {
		return err
	}
	query, err := buildQuery(cmd, args)
	if err != nil {
		return err
	}
	pageSize, _ := cmd.Flags().GetInt("page-size")
	cursor, _ := cmd.Flags().GetString("cursor")
	from, to := windowFlags(cmd)
	result, err := client.ListLogsCLI(cmd.Context(), api.LogsQuery{
		Query: query, From: from, To: to, PageSize: pageSize, Cursor: cursor,
	})
	if err != nil {
		return fmt.Errorf("failed to list logs: %w", err)
	}

	rows := make([][]string, 0, len(result.Entries))
	for _, entry := range result.Entries {
		rows = append(rows, []string{
			entry.Timestamp.Local().Format(listTimeLayout),
			termtext.Line(entry.Severity),
			termtext.Line(entry.Service),
			termtext.Line(entry.Body),
		})
	}
	if err := printResult([]string{"Time", "Level", "Service", "Message"}, rows, result.RawBody); err != nil {
		return err
	}
	noteWarnings(result.Warnings)
	if result.NextCursor != "" {
		notef("More logs match. Next page: repeat the command with --cursor=%s", result.NextCursor)
	}
	return nil
}

func printResult(headers []string, rows [][]string, rawBody []byte) error {
	format := viper.GetString("format")
	p, err := printer.NewPrinter(format)
	if err != nil {
		return err
	}
	if format == "json" || format == "yaml" {
		return p.PrintRawJSON(rawBody, os.Stdout)
	}
	if len(rows) == 0 {
		return nil
	}
	if err := p.PrintList(headers, rows, os.Stdout); err != nil {
		return fmt.Errorf("failed to print output: %w", err)
	}
	return nil
}
