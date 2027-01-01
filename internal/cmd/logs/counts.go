package logs

import (
	"fmt"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/termtext"
)

var countsCmd = &cobra.Command{
	Use:     "counts [query]",
	Aliases: []string{"count"},
	Short:   "Count logs by service, severity, index or attribute",
	Example: `  rootly logs counts
  rootly logs counts severity:error --group-by=service --from=6h
  rootly logs counts --service=api --group-by=@http.status_code`,
	RunE: runCounts,
}

func init() {
	addFilterFlags(countsCmd)
	addWindowFlags(countsCmd)
	countsCmd.Flags().String("group-by", "service", "Field to count by: service, severity, index or @attribute")
	countsCmd.Flags().Int("page-size", 25, "Number of values to show (max 100)")
	LogsCmd.AddCommand(countsCmd)
}

func runCounts(cmd *cobra.Command, args []string) error {
	client, _, err := getAPIClient(cmd.Context(), viper.GetBool("debug"))
	if err != nil {
		return err
	}
	query, err := buildQuery(cmd, args)
	if err != nil {
		return err
	}
	groupBy, _ := cmd.Flags().GetString("group-by")
	pageSize, _ := cmd.Flags().GetInt("page-size")
	from, to := windowFlags(cmd)
	result, err := client.CountLogsCLI(cmd.Context(), api.LogCountsQuery{
		Query: query, From: from, To: to, GroupBy: groupBy, PageSize: pageSize,
	})
	if err != nil {
		return fmt.Errorf("failed to count logs: %w", err)
	}

	rows := make([][]string, 0, len(result.Counts))
	for _, count := range result.Counts {
		value := termtext.Line(count.Value)
		if value == "" {
			value = "(empty)"
		}
		rows = append(rows, []string{value, strconv.FormatInt(count.Count, 10), share(count.Count, result.Total)})
	}
	if err := printResult([]string{"Value", "Count", "Share"}, rows, result.RawBody); err != nil {
		return err
	}
	noteWarnings(result.Warnings)
	if len(rows) > 0 {
		notef("%d logs in total", result.Total)
	}
	if result.Truncated {
		notef("More values match. Add a filter or raise --page-size to see them.")
	}
	return nil
}

func share(count, total int64) string {
	if total <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(count)/float64(total))
}
