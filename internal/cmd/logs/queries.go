package logs

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/rootlyhq/rootly-cli/internal/logquery"
	"github.com/rootlyhq/rootly-cli/internal/printer"
)

var queriesCmd = &cobra.Command{
	Use:     "queries",
	Aliases: []string{"query"},
	Short:   "Manage saved log queries",
	Long: `Manage log queries saved on this computer.

Use a saved query as @name in any logs command, alone or with more filters. In the
interactive view, press / and type @name.`,
	Example: `  rootly logs queries save prod-errors 'index:production severity:(error OR fatal)'
  rootly logs tail @prod-errors
  rootly logs list @prod-errors timeout --from=6h`,
}

var queriesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List saved queries",
	Args:  cobra.NoArgs,
	RunE:  runQueriesList,
}

var queriesSaveCmd = &cobra.Command{
	Use:   "save <name> <query>",
	Short: "Save a query, replacing any query with the same name",
	Args:  cobra.MinimumNArgs(2),
	RunE: func(_ *cobra.Command, args []string) error {
		if err := logquery.Save(args[0], strings.Join(args[1:], " ")); err != nil {
			return fmt.Errorf("failed to save query: %w", err)
		}
		notef("Saved. Use it with: rootly logs tail @%s", args[0])
		return nil
	},
}

var queriesDeleteCmd = &cobra.Command{
	Use:   "delete <name>",
	Short: "Delete a saved query",
	Args:  cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		if err := logquery.Delete(args[0]); err != nil {
			return fmt.Errorf("failed to delete query: %w", err)
		}
		notef("Deleted %s.", args[0])
		return nil
	},
}

func init() {
	queriesCmd.AddCommand(queriesListCmd, queriesSaveCmd, queriesDeleteCmd)
	LogsCmd.AddCommand(queriesCmd)
}

func runQueriesList(*cobra.Command, []string) error {
	queries, err := logquery.Saved()
	if err != nil {
		return err
	}
	p, err := printer.NewPrinter(viper.GetString("format"))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(queries))
	for _, name := range slices.Sorted(maps.Keys(queries)) {
		rows = append(rows, []string{name, queries[name]})
	}
	if len(rows) == 0 {
		notef("No saved queries. Save one with: rootly logs queries save <name> <query>")
	}
	return p.PrintList([]string{"Name", "Query"}, rows, os.Stdout)
}
