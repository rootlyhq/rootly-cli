package logs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/logtail"
)

const logsBody = `{"data":[
	{"id":"2","type":"observability_logs","attributes":{"timestamp":"2026-12-30T10:00:02Z","service":"api","severity":"error","body":"second\nline"}},
	{"id":"1","type":"observability_logs","attributes":{"timestamp":"2026-12-30T10:00:01Z","service":"api","severity":"info","body":"first \u001b[2J"}}
],"meta":{"page":{"next_cursor":"CURSOR"}}}`

type result struct {
	stdout, stderr string
	err            error
	requests       []*http.Request
}

func capture(t *testing.T, target **os.File) func() string {
	t.Helper()
	original := *target
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	*target = w
	output := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		output <- string(data)
	}()
	return func() string {
		*target = original
		_ = w.Close()
		return <-output
	}
}

func run(t *testing.T, ctx context.Context, status int, body string, settings map[string]any, args ...string) result {
	t.Helper()
	return runIn(t, t.TempDir(), ctx, status, body, settings, args...)
}

func runIn(t *testing.T, home string, ctx context.Context, status int, body string, settings map[string]any, args ...string) result {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var got result
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/me" {
			_, _ = w.Write([]byte(`{"data":{"attributes":{"feature_flags":{"observability-logs":true}}}}`))
			return
		}
		got.requests = append(got.requests, r)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	viper.Reset()
	defer viper.Reset()
	viper.Set("api_key", "test")
	viper.Set("api_host", server.URL)
	viper.Set("format", "table")
	for key, value := range settings {
		viper.Set(key, value)
	}

	cmd, rest, err := LogsCmd.Find(args)
	if err != nil {
		t.Fatal(err)
	}
	resetFlags(cmd)
	defer resetFlags(cmd)
	if err := cmd.ParseFlags(rest); err != nil {
		t.Fatal(err)
	}
	cmd.SetContext(ctx)
	stdout, stderr := capture(t, &os.Stdout), capture(t, &os.Stderr)
	got.err = cmd.RunE(cmd, cmd.Flags().Args())
	got.stdout, got.stderr = stdout(), stderr()
	return got
}

func resetFlags(cmd *cobra.Command) {
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		if list, ok := flag.Value.(pflag.SliceValue); ok {
			_ = list.Replace(nil)
		} else {
			_ = flag.Value.Set(flag.DefValue)
		}
		flag.Changed = false
	})
}

func TestList(t *testing.T) {
	got := run(t, context.Background(), 200, logsBody, nil,
		"list", "timeout", "--service=api", "--severity=error,fatal", "--from=6h", "--to=2026-12-30T12:00:00Z")
	if got.err != nil {
		t.Fatal(got.err)
	}
	query := got.requests[0].URL.Query()
	if query.Get("filter[query]") != "timeout service:api severity:(error OR fatal)" || query.Get("filter[from]") != "now-6h" || query.Get("filter[to]") != "2026-12-30T12:00:00Z" {
		t.Errorf("query: %v", query)
	}
	if !strings.Contains(got.stdout, "second line") || strings.Contains(got.stdout, "\x1b[2J") {
		t.Errorf("stdout: %q", got.stdout)
	}
	if !strings.Contains(got.stderr, "--cursor=CURSOR") {
		t.Errorf("stderr: %q", got.stderr)
	}
}

func TestCounts(t *testing.T) {
	body := `{"data":[{"attributes":{"value":"api","count":3}},{"attributes":{"value":"","count":1}}],"meta":{"total":4,"truncated":true}}`
	got := run(t, context.Background(), 200, body, nil, "counts", "--group-by=index")
	for _, text := range []string{"75.0%", "(empty)"} {
		if !strings.Contains(got.stdout, text) {
			t.Errorf("stdout lacks %q: %s", text, got.stdout)
		}
	}
	if !strings.Contains(got.stderr, "4 logs in total") || !strings.Contains(got.stderr, "More values") {
		t.Errorf("stderr: %q", got.stderr)
	}
	if share(1, 0) != "-" {
		t.Error("divides by zero")
	}
}

func TestPatterns(t *testing.T) {
	body := `{"data":[{"id":"a","attributes":{"service":"api","template":"timeout <*>","total":9,"change_percent":50,"detectors":["new"]}},{"id":"b","attributes":{"total":1}}],"meta":{"ignored_filters":"index:x","truncated":true}}`
	got := run(t, context.Background(), 200, body, nil, "patterns", "--flagged", "--sort=change")
	if !strings.Contains(got.stdout, "+50%") || !strings.Contains(got.stdout, "timeout <*>") {
		t.Errorf("stdout: %s", got.stdout)
	}
	if !strings.Contains(got.stderr, "index:x") || !strings.Contains(got.stderr, "More patterns") {
		t.Errorf("stderr: %q", got.stderr)
	}
}

func TestNoDataPrintsOnlyTheHint(t *testing.T) {
	body := `{"data":[],"meta":{"warnings":[{"code":"no_data","detail":"No logs here."}]}}`
	for _, name := range []string{"list", "counts", "patterns"} {
		got := run(t, context.Background(), 200, body, nil, name)
		if got.err != nil || got.stdout != "" || !strings.Contains(got.stderr, "No logs here.") {
			t.Errorf("%s: %+v", name, got)
		}
		if quiet := run(t, context.Background(), 200, body, map[string]any{"quiet": true}, name); quiet.stderr != "" {
			t.Errorf("%s --quiet printed %q", name, quiet.stderr)
		}
	}
}

func TestJSONOutput(t *testing.T) {
	got := run(t, context.Background(), 200, logsBody, map[string]any{"format": "json"}, "list")
	if !json.Valid([]byte(got.stdout)) {
		t.Errorf("stdout: %s", got.stdout)
	}
}

func TestErrors(t *testing.T) {
	body := `{"errors":[{"code":"observability_unavailable","title":"Not available for this team."}]}`
	for _, args := range [][]string{{"list"}, {"counts"}, {"patterns"}, {"tail", "--plain"}} {
		got := run(t, context.Background(), 403, body, nil, args...)
		if got.err == nil || !strings.Contains(got.err.Error(), "support@rootly.com") {
			t.Errorf("%v: %v", args, got.err)
		}
		got = run(t, context.Background(), 200, body, map[string]any{"api_key": ""}, args...)
		if got.err == nil || !strings.Contains(got.err.Error(), "authentication required") {
			t.Errorf("%v without a key: %v", args, got.err)
		}
	}
	if got := run(t, context.Background(), 200, logsBody, map[string]any{"format": "xml"}, "list"); got.err == nil {
		t.Error("accepted an unknown format")
	}
}

func TestTailValidation(t *testing.T) {
	for want, args := range map[string][]string{
		"--since": {"--since=25h"}, "--interval": {"--interval=1s"}, "--buffer": {"--buffer=0"},
	} {
		if got := run(t, context.Background(), 200, logsBody, nil, append([]string{"tail"}, args...)...); got.err == nil || !strings.Contains(got.err.Error(), want) {
			t.Errorf("%v: %v", args, got.err)
		}
	}
	if got := run(t, context.Background(), 200, logsBody, map[string]any{"format": "yaml"}, "tail"); got.err == nil {
		t.Error("accepted yaml")
	}
}

func TestTailDefaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	t.Setenv("ROOTLY_LOGS_SINCE", "10m")
	got := run(t, ctx, 200, `{"data":[]}`, nil, "tail")
	if got.err != nil || got.requests[0].URL.Query().Get("filter[from]") != "now-600s" {
		t.Errorf("ROOTLY_LOGS_SINCE ignored: %v", got.err)
	}
	if got = run(t, context.Background(), 200, "", map[string]any{"logs.interval": "1s"}, "tail"); got.err == nil {
		t.Error("the config file was ignored")
	}
	if got = run(t, context.Background(), 200, "", map[string]any{"logs.buffer": "many"}, "tail"); got.err == nil || !strings.Contains(got.err.Error(), "logs.buffer") {
		t.Errorf("invalid setting: %v", got.err)
	}
}

func TestTailJSON(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	got := run(t, ctx, 200, logsBody, map[string]any{"format": "json"}, "tail")
	if got.err != nil {
		t.Fatal(got.err)
	}
	lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"id":"1"`) || !json.Valid([]byte(lines[1])) {
		t.Errorf("stdout: %s", got.stdout)
	}
}

type fakePoller func(call int) (logtail.Batch, error)

type countingPoller struct {
	poll  fakePoller
	calls int
}

func (p *countingPoller) Poll(context.Context) (logtail.Batch, error) {
	p.calls++
	return p.poll(p.calls)
}

func TestStreamRecoversFromTemporaryErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := &countingPoller{poll: func(call int) (logtail.Batch, error) {
		switch call {
		case 1:
			return logtail.Batch{}, nil
		case 2:
			return logtail.Batch{}, errors.New("offline")
		case 3:
			return logtail.Batch{Missed: true, Entries: []api.LogEntry{{Body: "back"}}}, nil
		default:
			cancel()
			return logtail.Batch{}, ctx.Err()
		}
	}}
	var out, errOut bytes.Buffer
	if err := stream(ctx, source, time.Millisecond, false, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "back") || !strings.Contains(errOut.String(), "offline (retrying in") || !strings.Contains(errOut.String(), "skipped") {
		t.Errorf("out %q, err %q", out.String(), errOut.String())
	}
}

func TestStreamStopsOnPermanentErrors(t *testing.T) {
	source := &countingPoller{poll: func(call int) (logtail.Batch, error) {
		if call == 1 {
			return logtail.Batch{}, nil
		}
		return logtail.Batch{}, &api.APIError{Status: 403, Message: "revoked"}
	}}
	if err := stream(context.Background(), source, time.Millisecond, false, io.Discard, io.Discard); err == nil || source.calls != 2 {
		t.Errorf("got %v after %d calls", err, source.calls)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestStreamReportsWriteErrors(t *testing.T) {
	source := &countingPoller{poll: func(int) (logtail.Batch, error) {
		return logtail.Batch{Entries: []api.LogEntry{{Raw: json.RawMessage(`{}`)}}}, nil
	}}
	if err := stream(context.Background(), source, time.Millisecond, true, brokenWriter{}, io.Discard); err == nil {
		t.Error("ignored a write error")
	}
}

func TestNormalizeTime(t *testing.T) {
	for value, want := range map[string]string{"30m": "now-30m", "now-2h": "now-2h", "1d\n": "now-1d", "": "", "2026-12-30T00:00:00Z": "2026-12-30T00:00:00Z"} {
		if got := normalizeTime(value); got != want {
			t.Errorf("%q: got %q", value, got)
		}
	}
}

func TestSavedQueries(t *testing.T) {
	home := t.TempDir()
	saved := func(settings map[string]any, args ...string) result {
		return runIn(t, home, context.Background(), 200, logsBody, settings, args...)
	}
	if got := saved(nil, "queries", "list"); !strings.Contains(got.stderr, "No saved queries") {
		t.Errorf("stderr: %s", got.stderr)
	}
	if got := saved(nil, "queries", "save", "prod", "index:production", "severity:error"); got.err != nil {
		t.Fatal(got.err)
	}
	if got := saved(nil, "queries", "list"); !strings.Contains(got.stdout, "index:production severity:error") {
		t.Errorf("stdout: %s", got.stdout)
	}
	got := saved(nil, "list", "@prod", "timeout")
	if query := got.requests[0].URL.Query().Get("filter[query]"); query != "index:production severity:error timeout" {
		t.Errorf("query: %s", query)
	}
	if got := saved(nil, "queries", "delete", "prod"); got.err != nil {
		t.Error(got.err)
	}
	for _, args := range [][]string{{"queries", "delete", "prod"}, {"queries", "save", "a b", "x"}, {"list", "@prod"}, {"counts", "@prod"}, {"patterns", "@prod"}, {"tail", "@prod"}} {
		if got := saved(nil, args...); got.err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	if got := saved(map[string]any{"format": "xml"}, "queries", "list"); got.err == nil {
		t.Error("accepted an unknown format")
	}
}
