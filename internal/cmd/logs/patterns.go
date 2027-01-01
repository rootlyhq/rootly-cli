package logs

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/termtext"
)

var patternsCmd = &cobra.Command{
	Use:     "patterns [query]",
	Aliases: []string{"pattern"},
	Short:   "Group similar logs and compare them with the previous period",
	Example: `  rootly logs patterns
  rootly logs patterns --service=api --sort=change --from=6h
  rootly logs patterns --flagged --format=json`,
	RunE: runPatterns,
}

func init() {
	addFilterFlags(patternsCmd)
	addWindowFlags(patternsCmd)
	patternsCmd.Flags().String("sort", "count", "Sort by count or by change since the previous period")
	patternsCmd.Flags().Bool("flagged", false, "Only patterns that are new, spiking or producing more errors")
	patternsCmd.Flags().Int("page-size", 15, "Number of patterns to show (max 25)")
	LogsCmd.AddCommand(patternsCmd)
}

func runPatterns(cmd *cobra.Command, args []string) error {
	client, _, err := getAPIClient(cmd.Context(), viper.GetBool("debug"))
	if err != nil {
		return err
	}
	query, err := buildQuery(cmd, args)
	if err != nil {
		return err
	}
	sort, _ := cmd.Flags().GetString("sort")
	flagged, _ := cmd.Flags().GetBool("flagged")
	pageSize, _ := cmd.Flags().GetInt("page-size")
	from, to := windowFlags(cmd)
	result, err := client.ListLogPatternsCLI(cmd.Context(), api.LogPatternsQuery{
		Query: query, From: from, To: to, Sort: sort, Flagged: flagged, PageSize: pageSize,
	})
	if err != nil {
		return fmt.Errorf("failed to list log patterns: %w", err)
	}

	rows := make([][]string, 0, len(result.Patterns))
	for _, pattern := range result.Patterns {
		change := "-"
		if pattern.ChangePercent != nil {
			change = fmt.Sprintf("%+d%%", *pattern.ChangePercent)
			if *pattern.ChangePercent == 0 {
				change = "0%"
			}
		}
		rows = append(rows, []string{
			strconv.FormatInt(pattern.Total, 10),
			change,
			termtext.Line(pattern.MaxSeverity),
			termtext.Line(pattern.Service),
			strings.Join(pattern.Detectors, ", "),
			termtext.Line(pattern.Template),
		})
	}
	if err := printResult([]string{"Count", "Change", "Level", "Service", "Flags", "Pattern"}, rows, result.RawBody); err != nil {
		return err
	}
	noteWarnings(result.Warnings)
	if result.IgnoredFilters != "" {
		notef("Patterns ignore these filters: %s", termtext.Line(result.IgnoredFilters))
	}
	if result.Truncated {
		notef("More patterns match. Add a filter or raise --page-size to see them.")
	}
	return nil
}
