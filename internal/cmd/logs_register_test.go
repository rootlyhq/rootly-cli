package cmd

import (
	"strings"
	"testing"

	"github.com/rootlyhq/rootly-cli/internal/cmd/logs"
	"github.com/rootlyhq/rootly-cli/internal/config"
	"github.com/rootlyhq/rootly-cli/internal/features"
)

func TestShowOptionalCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	long := rootCmd.Long
	defer func() { rootCmd.Long = long }()

	showOptionalCommands()
	if !logs.LogsCmd.Hidden || rootCmd.Long != long {
		t.Error("logs are visible without access")
	}
	if err := config.WriteData("features.yaml", map[string]bool{features.ObservabilityLogs: true}); err != nil {
		t.Fatal(err)
	}
	showOptionalCommands()
	if logs.LogsCmd.Hidden || !strings.HasSuffix(rootCmd.Long, ", logs") {
		t.Error("logs are hidden with access")
	}
}
