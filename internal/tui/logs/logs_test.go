package logs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/logtail"
)

var base = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

type fakeClient struct {
	logs     *api.LogsResult
	patterns *api.LogPatternsResult
	counts   *api.LogCountsResult
	err      error
	queries  []string
	lastLogs api.LogsQuery
	windows  []string
	groups   []string
}

func (f *fakeClient) ListLogsCLI(_ context.Context, query api.LogsQuery) (*api.LogsResult, error) {
	f.queries = append(f.queries, "logs "+query.Query)
	f.lastLogs = query
	return f.logs, f.err
}

func (f *fakeClient) ListLogPatternsCLI(_ context.Context, query api.LogPatternsQuery) (*api.LogPatternsResult, error) {
	f.queries = append(f.queries, "patterns "+query.Query)
	f.windows = append(f.windows, query.From)
	return f.patterns, f.err
}

func (f *fakeClient) CountLogsCLI(_ context.Context, query api.LogCountsQuery) (*api.LogCountsResult, error) {
	f.groups = append(f.groups, query.GroupBy)
	f.windows = append(f.windows, query.From)
	return f.counts, f.err
}

func entry(n int) api.LogEntry {
	return api.LogEntry{
		ID: fmt.Sprintf("log-%d", n), Timestamp: base.Add(time.Duration(n) * time.Second),
		Service: "api", Severity: "error", Body: fmt.Sprintf("message %d", n),
	}
}

func entries(from, to int) []api.LogEntry {
	var list []api.LogEntry
	for n := to; n >= from; n-- {
		list = append(list, entry(n))
	}
	return list
}

type copied string

func expand(query string) (string, error) {
	if query == "@missing" {
		return "", errors.New("no saved query")
	}
	return strings.ReplaceAll(strings.TrimSpace(query), "@saved", "service:saved"), nil
}

func newTestModel(t *testing.T, client *fakeClient, query string) *Model {
	t.Helper()
	if client.logs == nil {
		client.logs = &api.LogsResult{}
	}
	if client.patterns == nil {
		client.patterns = &api.LogPatternsResult{}
	}
	if client.counts == nil {
		client.counts = &api.LogCountsResult{}
	}
	m := New(context.Background(), Options{
		Client: client, Query: query, Since: time.Minute, Interval: 4 * time.Second, BufferSize: 100,
		WebURL: "https://rootly.com/", OpenBrowser: func(context.Context, string) error { return errors.New("no browser") },
		Copy:        func(text string) tea.Cmd { return func() tea.Msg { return copied(text) } },
		ExpandQuery: expand,
	})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	return m
}

func press(m *Model, keys ...string) tea.Cmd {
	special := map[string]rune{
		"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "space": tea.KeySpace, "down": tea.KeyDown,
		"up": tea.KeyUp, "pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp, "backspace": tea.KeyBackspace,
	}
	var cmd tea.Cmd
	for _, key := range keys {
		char, _ := utf8.DecodeRuneInString(key)
		msg := tea.KeyPressMsg{Text: key, Code: char}
		if key == "ctrl+c" {
			msg = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
		} else if code, ok := special[key]; ok {
			msg = tea.KeyPressMsg{Code: code}
		}
		_, cmd = m.Update(msg)
	}
	return cmd
}

func load(m *Model, list ...api.LogEntry) {
	m.Update(logsMsg{generation: m.generation, batch: logtail.Batch{Entries: list}})
}

func screen(m *Model) string {
	return ansi.Strip(m.View().Content)
}

func assertShows(t *testing.T, m *Model, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !strings.Contains(screen(m), text) {
			t.Errorf("screen does not show %q:\n%s", text, screen(m))
		}
	}
}

func TestLoadsAndShowsLogs(t *testing.T) {
	client := &fakeClient{logs: &api.LogsResult{Entries: entries(1, 3)}}
	m := newTestModel(t, client, "service:api")
	assertShows(t, m, "loading", "› service:api")
	_, next := m.Update(m.Init()())
	if next == nil {
		t.Error("next poll not scheduled")
	}
	assertShows(t, m, "● live", "message 3", "3 rows", "3 errors")
	m.fetch(logsTab)
	if m.fetch(logsTab) != nil {
		t.Error("two polls at once")
	}
}

func TestEveryScreenFitsTheTerminal(t *testing.T) {
	long := entry(1)
	long.Body = strings.Repeat("日本語 wide text ", 60)
	long.Attributes = map[string]string{"http.url": strings.Repeat("x", 300)}
	change := int64(12)
	for _, size := range [][2]int{{50, 12}, {80, 24}, {109, 20}, {110, 20}, {200, 50}, {20, 5}} {
		for _, keys := range [][]string{{}, {"enter"}, {"w"}, {"w", "enter"}, {"?"}, {"/"}, {"f"}, {"e"}, {"tab"}, {"tab", "enter"}, {"tab", "tab"}} {
			m := newTestModel(t, &fakeClient{}, "service:api "+strings.Repeat("long ", 60))
			load(m, append([]api.LogEntry{long}, entries(2, 60)...)...)
			m.setPatterns(&api.LogPatternsResult{Patterns: []api.LogPattern{{ID: "p", Template: long.Body, Total: 5, ChangePercent: &change, Detectors: []string{"new"}}}})
			m.setCounts(&api.LogCountsResult{Total: 9, Counts: []api.LogCount{{Value: long.Body, Count: 9}, {}}})
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			press(m, keys...)
			press(m, "G")
			lines := strings.Split(m.View().Content, "\n")
			if len(lines) > size[1] {
				t.Errorf("%v %v: %d lines", size, keys, len(lines))
			}
			for _, line := range lines {
				if width := ansi.StringWidth(line); size[0] >= minWidth && width > size[0] {
					t.Errorf("%v %v: line is %d wide", size, keys, width)
				}
			}
		}
	}
}

func TestSelectionStaysOnItsLog(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "")
	load(m, entries(1, 5)...)
	press(m, "j", "down")
	load(m, entries(6, 8)...)
	if got := m.entries[m.selected].ID; got != "log-3" || m.unseen != 3 {
		t.Errorf("selected %s, unseen %d", got, m.unseen)
	}
	assertShows(t, m, "+3 new")
	press(m, "g")
	load(m, entry(9))
	if m.entries[m.selected].ID != "log-9" || m.unseen != 0 {
		t.Error("does not follow new logs from the top")
	}
	press(m, "G", "k", "up", "pgup", "pgdown")
	load(m)
}

func TestBufferIsBounded(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "")
	load(m, entries(1, 5)...)
	press(m, "G")
	load(m, entries(6, 200)...)
	if len(m.entries) != 100 || m.selected != 99 {
		t.Errorf("%d entries, selected %d", len(m.entries), m.selected)
	}
}

func TestScrollKeepsSelectionVisible(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "")
	load(m, entries(1, 90)...)
	for _, keys := range [][]string{{"G"}, {"w"}, {"pgup"}, {"g"}, {"pgdown", "pgdown", "pgdown", "k"}} {
		press(m, keys...)
		assertShows(t, m, "▌ "+m.entries[m.selected].Timestamp.Local().Format(timeLayout))
	}
}

func TestPauseBuffersLogs(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "")
	load(m, entry(1))
	press(m, "space")
	load(m, entry(2))
	assertShows(t, m, "paused  +1 new", "1 rows")
	press(m, "space")
	assertShows(t, m, "live", "message 2", "2 rows")
}

func TestQueryEditing(t *testing.T) {
	client := &fakeClient{}
	m := newTestModel(t, client, "")
	load(m, entry(1))
	cmd := press(m, "f", "a", "b", "enter")
	if m.query != "ab" || len(m.entries) != 0 || cmd == nil {
		t.Fatalf("query %q", m.query)
	}
	cmd()
	if !slices.Contains(client.queries, "logs ab") {
		t.Errorf("queries: %v", client.queries)
	}
	press(m, "f", "c", "enter")
	press(m, "e", "backspace", "d", "enter")
	if m.query != "ab d" {
		t.Errorf("after editing the last filter: %q", m.query)
	}
	press(m, "/", "z", "esc")
	if m.query != "ab d" {
		t.Errorf("esc changed the query: %q", m.query)
	}
	press(m, "x")
	if m.query != "ab" {
		t.Errorf("after x: %q", m.query)
	}
	press(m, "c")
	if m.query != "" {
		t.Errorf("after c: %q", m.query)
	}
	if press(m, "c") != nil {
		t.Error("an unchanged query reloaded")
	}
}

func TestOldResponsesAreIgnored(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "")
	old := m.generation
	m.setQuery("new")
	m.Update(logsMsg{generation: old, batch: logtail.Batch{Entries: entries(1, 2)}})
	m.Update(patternsMsg{generation: old})
	if len(m.entries) != 0 || !m.feeds[logsTab].loading {
		t.Error("used a response to the previous query")
	}
}

func TestErrors(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "")
	m.Update(logsMsg{generation: m.generation, err: &api.APIError{Status: 503, Message: "Try again later"}})
	assertShows(t, m, "retrying", "Try again later")
	_, cmd := m.Update(logsMsg{generation: m.generation, err: &api.APIError{Status: 403, Message: "Not available"}})
	assertShows(t, m, "stopped", "Not available", "Nothing loaded")
	if cmd != nil {
		t.Error("polls again after a permanent error")
	}
	press(m, "tab", "tab")
	if press(m, "tab") != nil {
		t.Error("switching tabs restarted a stopped feed")
	}
	if press(m, "r") == nil || press(m, "r") != nil {
		t.Error("refresh must start exactly one poll")
	}
}

func TestTimers(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "")
	load(m)
	current := timerMsg{tab: logsTab, timer: m.feeds[logsTab].timer}
	if _, cmd := m.Update(timerMsg{tab: logsTab, timer: current.timer - 1}); cmd != nil {
		t.Error("an old timer started a poll")
	}
	if _, cmd := m.Update(current); cmd == nil {
		t.Error("the timer did not start a poll")
	}
}

func TestPatterns(t *testing.T) {
	up, down, zero, previous := int64(50), int64(-10), int64(0), int64(4)
	client := &fakeClient{patterns: &api.LogPatternsResult{IgnoredFilters: "index:main", Patterns: []api.LogPattern{
		{ID: "1", Service: "api", Template: "timeout <*>", Total: 6, PreviousTotal: &previous, ChangePercent: &up, FirstSeen: &base, Detectors: []string{"spiking"}, LogsQuery: "pattern:abc"},
		{ID: "2", Template: "second", ChangePercent: &down}, {ID: "3", Template: "third", ChangePercent: &zero}, {ID: "4", Template: "fourth"},
	}}}
	m := newTestModel(t, client, "")
	m.Update(press(m, "tab")())
	assertShows(t, m, "▲ 50%", "▼ 10%", "⚑ spiking · timeout", "index:main", "every 30s")
	press(m, "enter")
	assertShows(t, m, "Example", "previous", "first seen")
	press(m, "j")
	client.patterns = &api.LogPatternsResult{Patterns: slices.Clone(client.patterns.Patterns[1:])}
	m.setPatterns(client.patterns)
	if m.selectedPattern != 0 {
		t.Errorf("selection moved to %d", m.selectedPattern)
	}
	press(m, "d")
	assertShows(t, m, "cannot be turned into a log query")
	m.patterns[0].LogsQuery = "pattern:abc"
	press(m, "d")
	if m.tab != logsTab || m.query != "pattern:abc" {
		t.Errorf("tab %d, query %q", m.tab, m.query)
	}
	if press(m, "d") != nil {
		t.Error("d works on logs")
	}
	press(m, "tab")
	m.setPatterns(&api.LogPatternsResult{Patterns: []api.LogPattern{{ID: "1", LogsQuery: "pattern:abc"}}})
	press(m, "d")
	if m.tab != logsTab {
		t.Error("d did not show the logs of the current query")
	}
}

func TestDetails(t *testing.T) {
	log := entry(1)
	log.Body = `{"error":"boom"}`
	log.TraceID = "trace-1"
	log.Attributes = map[string]string{"k": "v"}
	m := newTestModel(t, &fakeClient{}, "")
	load(m, log)
	press(m, "enter")
	assertShows(t, m, "Details", `"error": "boom"`, "trace-1", "k = v", "SERVICE")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	press(m, "J", "J", "K")
	if strings.Contains(screen(m), "SERVICE") {
		t.Error("a narrow terminal shows the list beside the details")
	}
	press(m, "esc")
	assertShows(t, m, "SERVICE")
}

func TestDetailsStopScrollingAtTheEnd(t *testing.T) {
	log := entry(1)
	log.Body = strings.Repeat("long ", 500)
	m := newTestModel(t, &fakeClient{}, "")
	load(m, log)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 15})
	press(m, "enter")
	for range 200 {
		press(m, "J")
	}
	end, atEnd := m.detailScroll, screen(m)
	press(m, "K")
	if end == 0 || m.detailScroll != end-1 || screen(m) == atEnd {
		t.Errorf("scrolled to %d, then %d", end, m.detailScroll)
	}
}

func TestLogTextCannotControlTheTerminal(t *testing.T) {
	log := entry(1)
	log.Body = "evil \x1b]0;title\x07\x1b[2Jtext\u202e"
	log.Service = "a\x1b[31mb"
	m := newTestModel(t, &fakeClient{}, "")
	load(m, log)
	press(m, "enter")
	content := m.View().Content
	for _, bad := range []string{"\x1b]0;", "\x1b[2J", "\u202e"} {
		if strings.Contains(content, bad) {
			t.Errorf("screen contains %q", bad)
		}
	}
}

func TestNotices(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "")
	m.Update(logsMsg{generation: m.generation, batch: logtail.Batch{Missed: true}})
	assertShows(t, m, "More logs arrive", "No matching logs yet")
	m.Update(press(m, "o")())
	assertShows(t, m, "no browser")
	press(m, "?")
	assertShows(t, m, "edit the last one")
	press(m, "j")
	if m.help {
		t.Error("help stayed open")
	}
	press(m, "tab")
	m.Update(patternsMsg{generation: m.generation, result: &api.LogPatternsResult{}})
	assertShows(t, m, "No patterns in this time range")
}

func TestWebURL(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "service:api")
	load(m, entry(0))
	parse := func(now time.Time) (string, url.Values) {
		parsed, err := url.Parse(m.webURL(now))
		if err != nil {
			t.Fatal(err)
		}
		return parsed.Path, parsed.Query()
	}
	path, params := parse(base.Add(time.Hour))
	if path != "/account/observability/logs/log-0" || params.Get("q") != "service:api" ||
		params.Get("from") != "2026-12-30T09:59:55Z" || params.Get("to") != "2026-12-30T10:00:05Z" {
		t.Errorf("%s %v", path, params)
	}
	if _, params = parse(base.Add(3 * time.Second)); params.Get("to") != "2026-12-30T10:00:02Z" {
		t.Errorf("the range ends in the future: %v", params)
	}
	m.setQuery("")
	if path, _ = parse(base); path != "/account/observability/logs" {
		t.Errorf("path without a selected log: %s", path)
	}
	press(m, "tab")
	if path, _ = parse(base); path != "/account/observability/patterns" {
		t.Errorf("path %s", path)
	}
}

func TestSeverityGroup(t *testing.T) {
	for severity, want := range map[string]string{"ERROR": "error", "fatal": "error", "critical": "error", "Warning": "warn", "info": "info", "debug": "", "": ""} {
		if got := severityGroup(severity); got != want {
			t.Errorf("%s: got %q", severity, got)
		}
	}
}

func TestRunQuits(t *testing.T) {
	client := &fakeClient{logs: &api.LogsResult{Entries: entries(1, 2)}, patterns: &api.LogPatternsResult{}}
	options := Options{Client: client, Since: time.Minute, Interval: time.Hour, BufferSize: 10}
	var out bytes.Buffer
	if err := Run(context.Background(), options, tea.WithInput(strings.NewReader("q")), tea.WithOutput(&out), tea.WithWindowSize(100, 30)); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := Run(ctx, options, tea.WithInput(nil), tea.WithOutput(&out), tea.WithWindowSize(100, 30)); err != nil {
		t.Errorf("a canceled context returned %v", err)
	}
	m := newTestModel(t, client, "")
	if cmd := press(m, "/", "ctrl+c"); cmd == nil {
		t.Error("ctrl+c does not quit from the editor")
	}
	if m.fetchCtx.Err() == nil {
		t.Error("quitting left the request running")
	}
}

func TestLoadsOlderLogs(t *testing.T) {
	client := &fakeClient{}
	m := newTestModel(t, client, "")
	if press(m, "j") != nil {
		t.Error("loads older logs before the first poll")
	}
	load(m, entries(10, 12)...)
	press(m, "G")
	client.logs = &api.LogsResult{Entries: entries(8, 10), NextCursor: "NEXT"}
	cmd := press(m, "j")
	assertShows(t, m, "Loading older logs")
	if press(m, "j") != nil {
		t.Error("two requests at once")
	}
	m.Update(cmd())
	if client.lastLogs.To != entry(10).Timestamp.Format(time.RFC3339Nano) || client.lastLogs.From != entry(10).Timestamp.Add(-24*time.Hour).Format(time.RFC3339Nano) {
		t.Errorf("window %s to %s", client.lastLogs.From, client.lastLogs.To)
	}
	if len(m.entries) != 5 || m.entries[m.selected].ID != "log-9" || m.unseen != 0 {
		t.Errorf("%d entries, selected %d, unseen %d", len(m.entries), m.selected, m.unseen)
	}

	client.logs = &api.LogsResult{}
	press(m, "G")
	m.Update(press(m, "j")())
	if client.lastLogs.Cursor != "NEXT" {
		t.Errorf("cursor %q", client.lastLogs.Cursor)
	}
	assertShows(t, m, "Scroll again to look further back")
	press(m, "j")()
	if client.lastLogs.Cursor != "" || client.lastLogs.To != entry(10).Timestamp.Add(-24*time.Hour).Format(time.RFC3339Nano) {
		t.Errorf("did not move to the previous window: %+v", client.lastLogs)
	}
}

func TestLoadingOlderLogsStops(t *testing.T) {
	client := &fakeClient{err: errors.New("offline")}
	m := newTestModel(t, client, "")
	load(m)
	cmd := press(m, "j")
	m.setQuery("new")
	m.Update(cmd())
	if m.notice != "" || m.older.loading {
		t.Error("used older logs of the previous query")
	}
	load(m)
	m.Update(press(m, "j")())
	assertShows(t, m, "Could not load older logs: offline")

	load(m, entries(1, 90)...)
	press(m, "G")
	stale := press(m, "j")
	load(m, entries(91, 120)...)
	m.Update(stale())
	if m.older.loading || len(m.entries) != 100 {
		t.Error("kept the position of logs that were dropped")
	}
	press(m, "G")
	if press(m, "j") != nil {
		t.Error("loads more logs than the buffer holds")
	}
	assertShows(t, m, "larger --buffer")
}

func TestFilterBySelection(t *testing.T) {
	log := entry(1)
	log.Severity, log.TraceID = "ERROR", "abc"
	for key, want := range map[string]string{
		"s": "timeout service:api", "S": "timeout -service:api", "l": "timeout severity:error",
		"L": "timeout -severity:error", "t": "timeout trace_id:abc", "T": "timeout -trace_id:abc",
	} {
		m := newTestModel(t, &fakeClient{}, "timeout")
		press(m, key)
		if m.query != "timeout" {
			t.Errorf("%s changed the query without a log", key)
		}
		load(m, log)
		press(m, key)
		if m.query != want {
			t.Errorf("%s: got %q, want %q", key, m.query, want)
		}
	}
	m := newTestModel(t, &fakeClient{}, "")
	m.tab = patternsTab
	m.setPatterns(&api.LogPatternsResult{Patterns: []api.LogPattern{{ID: "p", Service: "worker", MaxSeverity: "WARN"}}})
	press(m, "t")
	assertShows(t, m, "This row has no trace")
	press(m, "l")
	if m.query != "severity:warn" {
		t.Errorf("query %q", m.query)
	}
}

func TestTimeRange(t *testing.T) {
	client := &fakeClient{}
	m := newTestModel(t, client, "")
	assertShows(t, m, "24h 1m0s")
	if press(m, "[") != nil {
		t.Error("found a range shorter than the shortest one")
	}
	press(m, "]", "]", "]")
	if m.since != time.Hour {
		t.Errorf("since %s", m.since)
	}
	press(m, "[")()
	if m.since != 15*time.Minute || client.lastLogs.From != "now-900s" {
		t.Errorf("since %s, from %s", m.since, client.lastLogs.From)
	}
	press(m, "tab")()
	if !slices.Equal(client.windows, []string{"now-900s"}) {
		t.Errorf("windows %v", client.windows)
	}
	press(m, "]", "]", "]")
	if press(m, "]") != nil || m.since != 24*time.Hour {
		t.Error("found a range longer than the longest one")
	}
}

func TestCounts(t *testing.T) {
	client := &fakeClient{counts: &api.LogCountsResult{Total: 4, Counts: []api.LogCount{{Value: "api", Count: 3}, {Value: "", Count: 1}}}}
	m := newTestModel(t, client, "")
	if press(m, "b") != nil {
		t.Error("b works on logs")
	}
	m.Update(press(m, "tab", "tab")())
	assertShows(t, m, "Logs by service · 4 in total", "75.0%", "(empty)", "█")
	press(m, "j", "enter")
	assertShows(t, m, "Logs without a value")
	stale := m.fetch(countsTab)
	if press(m, "b") != nil {
		t.Error("two requests at once")
	}
	_, cmd := m.Update(stale())
	if len(m.counts) != 0 || cmd == nil {
		t.Fatal("used the counts of another field")
	}
	client.counts = &api.LogCountsResult{Total: 3, Counts: []api.LogCount{{Value: "ERROR", Count: 3}}}
	m.Update(cmd())
	assertShows(t, m, "Logs by level", "ERROR")
	if !slices.Equal(client.groups, []string{"service", "service", "severity"}) {
		t.Errorf("groups %v", client.groups)
	}
	press(m, "enter")
	if m.tab != logsTab || m.query != "severity:error" {
		t.Errorf("tab %d, query %q", m.tab, m.query)
	}
	press(m, "tab", "tab")
	m.setCounts(client.counts)
	press(m, "enter")
	if m.tab != logsTab {
		t.Error("enter did not show the logs of the current query")
	}
	m.Update(countsMsg{generation: m.generation - 1})
	press(m, "shift+tab")
	m.setCounts(&api.LogCountsResult{})
	if m.tab != countsTab {
		t.Errorf("shift+tab went to %d", m.tab)
	}
}

func TestCopy(t *testing.T) {
	log := entry(1)
	log.Body = "evil\x1b[2J text"
	m := newTestModel(t, &fakeClient{}, "")
	if press(m, "y") != nil {
		t.Error("copied without a log")
	}
	load(m, log)
	if press(m, "Y") != nil {
		t.Error("copied a missing trace ID")
	}
	assertShows(t, m, "no trace ID to copy")
	m.entries[0].TraceID = "abc"
	copies := func(key string) string {
		text, _ := press(m, key)().(copied)
		return string(text)
	}
	if got := copies("Y"); got != "abc" {
		t.Errorf("trace ID %q", got)
	}
	if got := copies("y"); strings.Contains(got, "\x1b") || !strings.Contains(got, "text") {
		t.Errorf("message %q", got)
	}
	assertShows(t, m, "Copied the message")
	if got := copies("u"); !strings.HasPrefix(got, "https://rootly.com/account/observability/logs/log-1") {
		t.Errorf("link %q", got)
	}
	m.tab = patternsTab
	m.setPatterns(&api.LogPatternsResult{Patterns: []api.LogPattern{{Template: "a <*>"}}})
	if got := copies("y"); got != "a <*>" {
		t.Errorf("pattern %q", got)
	}
	m.tab = countsTab
	m.setCounts(&api.LogCountsResult{Counts: []api.LogCount{{Value: "api"}}})
	if got := copies("y"); got != "api" {
		t.Errorf("value %q", got)
	}
}

func TestHighlightsMatches(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "service:api MESSAGE")
	load(m, entry(1))
	press(m, "enter")
	if got := strings.Count(m.View().Content, matchStyle.Render("message")); got != 2 {
		t.Errorf("highlighted %d times, want once in the list and once in the details", got)
	}
}

func TestSavedQueriesInTheEditor(t *testing.T) {
	m := newTestModel(t, &fakeClient{}, "")
	press(m, "/", "@", "m", "i", "s", "s", "i", "n", "g", "enter")
	assertShows(t, m, "no saved query")
	if m.query != "" {
		t.Errorf("query %q", m.query)
	}
	press(m, "esc", "/")
	m.input.SetValue("@saved x")
	press(m, "enter")
	if m.query != "service:saved x" {
		t.Errorf("query %q", m.query)
	}
}
