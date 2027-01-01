# Rootly CLI

A command-line interface for managing Rootly incidents, alerts, services, teams, on-call schedules, and Observability logs.

## Tech Stack

- **Go 1.24+**
- **Cobra** - CLI framework
- **Viper** - Configuration management
- **go-pretty** - Table output formatting
- **rootly-go** - Rootly API client (raw HTTP, JSON:API format)

## Project Structure

```
cmd/rootly/main.go           # CLI entry point
e2e/                         # Runs the built binary against internal/fakeapi
internal/
  api/
    client.go                # Rootly API wrapper (stateless CLI methods)
  cmd/
    root.go                  # Cobra root command, Viper config, PersistentPreRunE
    version.go               # Version command with build info
    completion.go            # Shell completions (bash, zsh, fish, powershell)
    helpers.go               # Shared helpers (confirm, dry-run)
    incidents/               # Incidents CRUD subcommands
    alerts/                  # Alerts CRUD + ack/resolve subcommands
    services/                # Services CRUD subcommands
    teams/                   # Teams CRUD subcommands
    oncall/                  # On-call read-only subcommands (list, shifts, who)
    logs/                    # Observability logs (tail, list, counts, patterns, queries)
    *_register.go            # Wire subcommands to rootCmd
  browser/                   # Open a URL in the default browser
  clipboard/                 # Copy text to the clipboard
  features/                  # Which optional products the user has; hides the commands of the others
  logquery/                  # Build and edit log queries, saved queries (@name)
  logtail/                   # Follow logs by polling (dedupe, paging, backoff)
  termtext/                  # Make untrusted text safe to print
  tui/logs/                  # Interactive view of `rootly logs tail` (Bubble Tea v2)
  fakeapi/                   # In-memory Observability API for tests
  config/config.go           # Config management (~/.rootly-cli/config.yaml)
  printer/
    printer.go               # Printer factory (table/json/yaml/markdown) with TTY detection
```

## Build Commands

```bash
make build      # Build binary to bin/rootly
make build-all  # Build with CGO_ENABLED=0 for cross-compilation
make run        # Build and run
make dev        # Run without building (go run)
make test       # Run tests
make lint       # Run golangci-lint
make coverage   # Run tests with coverage report
make check      # Format, lint, and test
```

## Test coverage

- CI fails when total statement coverage drops below `COVERAGE_MIN` in the Makefile (currently 85%). Check locally with `make coverage && make coverage-check`.
- Each new package needs at least 80% statement coverage. Test behaviour and error paths, not just lines.
- When total coverage rises, raise `COVERAGE_MIN` to the new whole-number floor in the same PR. Only lower it with a maintainer's approval.

## Architecture

### Command Pattern
- `rootly <resource> <verb>` (e.g., `rootly incidents list`, `rootly alerts ack <id>`)
- Each resource is a subpackage under `internal/cmd/`
- Registration files (`*_register.go`) in package `cmd` wire subcommands to rootCmd
- This avoids circular imports between subpackages and root

### API Client
- `NewClientWithoutCache()` — stateless constructor for CLI (no cache)
- Methods follow pattern: `List*CLI`, `Get*ByID`, `Create*`, `Update*`, `Delete*`
- Raw HTTP with JSON:API format

### Output
- `printer.NewPrinter(format)` — factory for table/json/yaml/markdown
- TTY detection: table for terminal, JSON when piped
- go-pretty with `FormatDefault` to preserve header casing
- Pagination info printed to stderr, data to stdout

### Config

Config stored at `~/.rootly-cli/config.yaml` or via `ROOTLY_API_KEY` env var:

```yaml
api_key: "your-api-key"
api_host: "api.rootly.com"
```

## Key Patterns

- **Confirmation prompts**: Inline `confirmDelete()` in each delete.go (avoids circular imports)
- **Change detection**: `cmd.Flags().Changed()` for update commands (send only modified fields)
- **Required flags**: `MarkFlagRequired()` for create commands
- **Subcommand aliases**: `incidents` → `incident`, `services` → `service`/`svc`

## Releasing New Versions

Releases are automated via GitHub Actions and GoReleaser. Pushing a tag triggers the release workflow.

```bash
make version         # Check current version and recent tags
make release-patch   # v0.2.0 -> v0.2.1
make release-minor   # v0.2.0 -> v0.3.0
make release-major   # v0.2.0 -> v1.0.0
```

The release workflow:
1. Builds binaries for Linux, macOS (Intel + Apple Silicon), and Windows
2. Creates GitHub release with changelog
3. Updates Homebrew tap at `rootlyhq/homebrew-tap`

Monitor releases at: https://github.com/rootlyhq/rootly-cli/actions
