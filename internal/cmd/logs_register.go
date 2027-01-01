package cmd

import (
	"github.com/rootlyhq/rootly-cli/internal/cmd/logs"
	"github.com/rootlyhq/rootly-cli/internal/features"
)

func init() {
	rootCmd.AddCommand(logs.LogsCmd)
}

// showOptionalCommands hides the commands of products that the user cannot use.
// Hidden commands still run, and explain why the product is not available.
func showOptionalCommands() {
	logs.LogsCmd.Hidden = !features.Enabled(features.ObservabilityLogs)
	if !logs.LogsCmd.Hidden {
		rootCmd.Long += ", logs"
	}
}
