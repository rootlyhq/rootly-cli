// Package e2e runs the built rootly binary against a fake API.
package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/config"
	"github.com/rootlyhq/rootly-cli/internal/fakeapi"
	"github.com/rootlyhq/rootly-cli/internal/tui/logs"
)

const token = "e2e-token"

var binary string

func TestMain(m *testing.M) {
	os.Exit(buildAndRun(m))
}

func buildAndRun(m *testing.M) int {
	dir, err := os.MkdirTemp("", "rootly-e2e")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	binary = filepath.Join(dir, "rootly.exe")
	build := exec.CommandContext(context.Background(), "go", "build", "-o", binary, "../cmd/rootly")
	if output, err := build.CombinedOutput(); err != nil {
		panic(string(output))
	}
	return m.Run()
}

func startAPI(t *testing.T) (fake *fakeapi.Server, host string) {
	t.Helper()
	fake = &fakeapi.Server{Token: token}
	now := time.Now()
	fake.Add(
		fakeapi.Log{Time: now.Add(-3 * time.Minute), Service: "worker", Severity: "info", Body: "job done"},
		fakeapi.Log{Time: now.Add(-2 * time.Minute), Service: "api", Severity: "error", Body: "connection refused"},
		fakeapi.Log{Time: now.Add(-time.Minute), Service: "api", Severity: "error", Body: "connection refused"},
	)
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return fake, server.URL
}

func command(t *testing.T, home, host string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "ROOTLY_API_KEY="+token, "ROOTLY_API_HOST="+host)
	return cmd
}

func run(t *testing.T, host string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	return runIn(t, t.TempDir(), host, args...)
}

func runIn(t *testing.T, home, host string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := command(t, home, host, args...)
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err
}

func TestOneShotCommands(t *testing.T) {
	_, host := startAPI(t)
	tests := map[string]struct {
		args   []string
		stdout string
		stderr string
	}{
		"list":     {[]string{"logs", "list", "refused", "--service=api", "--page-size=1"}, "connection refused", "--cursor=1"},
		"cursor":   {[]string{"logs", "list", "--page-size=1", "--cursor=2"}, "job done", ""},
		"counts":   {[]string{"logs", "counts", "--group-by=severity"}, "66.7%", "3 logs in total"},
		"patterns": {[]string{"logs", "patterns", "--severity=error"}, "connection refused", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, err := run(t, host, tt.args...)
			if err != nil || !strings.Contains(stdout, tt.stdout) || !strings.Contains(stderr, tt.stderr) {
				t.Errorf("err %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
			}
		})
	}
}

func TestErrorsExitWithOne(t *testing.T) {
	fake, host := startAPI(t)
	fake.Fail(403, "observability_unavailable", "Logs are not available for this team.")
	for _, name := range []string{"list", "counts", "patterns", "tail"} {
		_, stderr, err := run(t, host, "logs", name)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(stderr, "contact support@rootly.com for early access") {
			t.Errorf("%s: err %v, stderr %s", name, err, stderr)
		}
	}
}

func TestTailStreamsNewLogsAsJSON(t *testing.T) {
	fake, host := startAPI(t)
	cmd := command(t, t.TempDir(), host, "logs", "tail", "--service=api", "--interval=2s", "--format=json")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(stdout)
	for i, want := range []string{"connection refused", "connection refused", "recovered"} {
		if !scanner.Scan() {
			t.Fatalf("tail stopped before line %d", i+1)
		}
		var line struct {
			Attributes struct{ Body string }
		}
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil || line.Attributes.Body != want {
			t.Errorf("line %d: %s (%v)", i+1, scanner.Text(), err)
		}
		if i == 1 {
			fake.Add(fakeapi.Log{Time: time.Now(), Service: "api", Severity: "info", Body: "recovered"})
		}
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

// screenBuffer collects terminal output from the view's goroutine.
type screenBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (s *screenBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.Write(p)
}

func (s *screenBuffer) waitFor(t *testing.T, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		found := strings.Contains(s.text.String(), text)
		s.mu.Unlock()
		if found {
			return
		}
	}
	t.Fatalf("the screen never showed %q", text)
}

func TestInteractiveTail(t *testing.T) {
	fake, host := startAPI(t)
	client, err := api.NewClient(&config.Config{APIKey: token, Endpoint: host})
	if err != nil {
		t.Fatal(err)
	}
	keys, typed := io.Pipe()
	defer func() { _ = typed.Close() }()
	screen := &screenBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- logs.Run(context.Background(), logs.Options{
			Client: client, Since: 5 * time.Minute, Interval: 100 * time.Millisecond, BufferSize: 100,
		}, tea.WithInput(keys), tea.WithOutput(screen), tea.WithWindowSize(120, 30))
	}()
	press := func(key string) {
		if _, err := io.WriteString(typed, key); err != nil {
			t.Error(err)
		}
	}

	screen.waitFor(t, "connection refused")
	fake.Add(fakeapi.Log{Time: time.Now(), Service: "search", Severity: "fatal", Body: "out-of-memory"})
	screen.waitFor(t, "out-of-memory")
	press("\t")
	screen.waitFor(t, "Most frequent patterns")
	press("\t")
	screen.waitFor(t, "Logs by service")
	press("q")
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("q did not quit")
	}
}

func TestLogsAppearInHelpOnlyWithAccess(t *testing.T) {
	const summary = "Search and follow Observability logs"
	home := t.TempDir()
	fake, host := startAPI(t)
	assertVisible := func(want bool) {
		t.Helper()
		if help, _, err := runIn(t, home, host, "--help"); err != nil || strings.Contains(help, summary) != want {
			t.Errorf("logs visible in help: %v, want %v (%v)", !want, want, err)
		}
	}
	list := func() {
		t.Helper()
		_, _, _ = runIn(t, home, host, "logs", "list")
	}

	assertVisible(false)
	fake.Fail(403, "observability_unavailable", "Not available.")
	list()
	assertVisible(false)
	fake.Fail(0, "", "")
	list()
	assertVisible(true)

	home = t.TempDir()
	fake.SetFlags(map[string]bool{"observability-logs": false})
	list()
	assertVisible(false)
	fake.SetFlags(map[string]bool{"observability-logs": true})
	list()
	assertVisible(true)
}

func TestSavedQuery(t *testing.T) {
	home := t.TempDir()
	_, host := startAPI(t)
	if _, stderr, err := runIn(t, home, host, "logs", "queries", "save", "jobs", "service:worker"); err != nil {
		t.Fatalf("%v: %s", err, stderr)
	}
	stdout, _, err := runIn(t, home, host, "logs", "list", "@jobs")
	if err != nil || !strings.Contains(stdout, "job done") || strings.Contains(stdout, "refused") {
		t.Errorf("err %v, stdout: %s", err, stdout)
	}
}
