// Package features remembers which optional Rootly products the user can use, so that
// the CLI can hide the commands of the others.
package features

import (
	"context"
	"errors"
	"time"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/config"
)

// ObservabilityLogs is the name that the API gives to access to Observability logs.
const ObservabilityLogs = "observability-logs"

const (
	file    = "features.yaml"
	timeout = 5 * time.Second
)

// Enabled reports whether the feature was available when it was last checked.
// A feature that was never checked is not enabled.
func Enabled(name string) bool {
	known := map[string]bool{}
	return config.ReadData(file, &known) == nil && known[name]
}

// Refresh asks the API which features are available and remembers the answer.
// When the answer is unclear, it keeps what it knew.
func Refresh(ctx context.Context, client *api.Client) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if enabled, known := logsAvailable(ctx, client); known {
		_ = config.WriteData(file, map[string]bool{ObservabilityLogs: enabled})
	}
}

// Forget drops everything remembered, for example after a logout.
func Forget() {
	_ = config.WriteData(file, map[string]bool{})
}

func logsAvailable(ctx context.Context, client *api.Client) (enabled, known bool) {
	flags, err := client.FeatureFlags(ctx)
	if err != nil {
		return false, false
	}
	if enabled, known = flags[ObservabilityLogs]; known {
		return enabled, true
	}
	// Servers that do not send the flag yet: see whether they accept a request for logs.
	_, err = client.ListLogsCLI(ctx, api.LogsQuery{From: "now-1m", PageSize: 1})
	var apiErr *api.APIError
	switch {
	case err == nil:
		return true, true
	case errors.As(err, &apiErr) && (apiErr.Status == 403 || apiErr.Status == 404):
		return false, true
	default:
		return false, false
	}
}
