package logs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/logquery"
	"github.com/rootlyhq/rootly-cli/internal/termtext"
)

const (
	olderPageSize = 50
	// olderWindow is the longest range that the API searches without an indexed filter.
	olderWindow = 24 * time.Hour
)

// timeRange is a choice of the time range picker. The labels match the web app.
type timeRange struct {
	label    string
	duration time.Duration
}

var timeRanges = []timeRange{
	{"5m", 5 * time.Minute}, {"15m", 15 * time.Minute}, {"1h", time.Hour}, {"4h", 4 * time.Hour}, {"24h", 24 * time.Hour},
}

var countFields = []string{"service", "severity", "index"}

// older tracks how far back the logs below the list were loaded.
type older struct {
	token    int
	loading  bool
	from, to time.Time
	cursor   string
}

type olderMsg struct {
	token  int
	result *api.LogsResult
	err    error
}

// changeRange picks the next shorter or longer time range.
func (m *Model) changeRange(longer bool) tea.Cmd {
	next := slices.IndexFunc(timeRanges, func(r timeRange) bool { return r.duration > m.since })
	if !longer {
		next = -1
		for i, r := range timeRanges {
			if r.duration < m.since {
				next = i
			}
		}
	}
	if next < 0 {
		return nil
	}
	m.since = timeRanges[next].duration
	m.reset(m.query)
	return m.fetch(m.tab)
}

// loadOlder loads the logs just before the oldest one in the list.
func (m *Model) loadOlder() tea.Cmd {
	if m.older.loading || m.feeds[logsTab].updatedAt.IsZero() {
		return nil
	}
	if len(m.entries) >= m.options.BufferSize {
		m.notice = fmt.Sprintf("The view holds at most %d logs. Start it with a larger --buffer to load more.", m.options.BufferSize)
		return nil
	}
	if m.older.to.IsZero() {
		m.older.to = time.Now().Add(-m.since)
		if len(m.entries) > 0 {
			m.older.to = m.entries[len(m.entries)-1].Timestamp
		}
		m.older.from = m.older.to.Add(-olderWindow)
	}
	m.older.loading = true
	ctx, client, token := m.fetchCtx, m.options.Client, m.older.token
	query := api.LogsQuery{
		Query:    m.query,
		From:     m.older.from.UTC().Format(time.RFC3339Nano),
		To:       m.older.to.UTC().Format(time.RFC3339Nano),
		PageSize: olderPageSize,
		Cursor:   m.older.cursor,
	}
	return func() tea.Msg {
		result, err := client.ListLogsCLI(ctx, query)
		return olderMsg{token: token, result: result, err: err}
	}
}

func (m *Model) addOlder(msg olderMsg) {
	if msg.token != m.older.token {
		return
	}
	m.older.loading = false
	if msg.err != nil {
		m.notice = "Could not load older logs: " + msg.err.Error()
		return
	}
	m.older.cursor = msg.result.NextCursor
	if m.older.cursor == "" {
		if len(msg.result.Entries) == 0 {
			m.notice = fmt.Sprintf("No logs between %s and %s. Scroll again to look further back.",
				m.older.from.Local().Format("Jan 2 15:04"), m.older.to.Local().Format("Jan 2 15:04"))
		}
		m.older.to = m.older.from
		m.older.from = m.older.to.Add(-olderWindow)
	}
	atEnd := len(m.entries) > 0 && m.selected == len(m.entries)-1
	if m.insert(msg.result.Entries) > 0 && atEnd && m.selected < len(m.entries)-1 {
		m.selected++
	}
}

// selectedValue returns the value of a query field in the selected row.
func (m *Model) selectedValue(field string) string {
	if m.rowCount() == 0 {
		return ""
	}
	service, severity, trace := "", "", ""
	switch m.tab {
	case patternsTab:
		pattern := m.patterns[m.selectedPattern]
		service, severity = pattern.Service, pattern.MaxSeverity
	case countsTab:
		if field == m.countField {
			value := m.counts[m.selectedCount].Value
			if field == "index" {
				return value
			}
			service, severity = value, value
		}
	default:
		entry := m.entries[m.selected]
		service, severity, trace = entry.Service, entry.Severity, entry.TraceID
	}
	switch field {
	case "service":
		return service
	case "severity":
		return strings.ToLower(severity)
	default:
		return trace
	}
}

// filterBySelection keeps or excludes the logs that share a value with the selected row.
func (m *Model) filterBySelection(field string, exclude bool) tea.Cmd {
	value := m.selectedValue(field)
	if value == "" {
		m.notice = "This row has no " + fieldLabel(field) + " to filter by."
		return nil
	}
	if exclude {
		return m.setQuery(logquery.Exclude(m.query, field, value))
	}
	return m.setQuery(logquery.Keep(m.query, field, value))
}

func fieldLabel(field string) string {
	switch field {
	case "severity":
		return "level"
	case "trace_id":
		return "trace"
	default:
		return field
	}
}

// showCountedLogs shows the logs behind the selected count.
func (m *Model) showCountedLogs() tea.Cmd {
	value := m.selectedValue(m.countField)
	if value == "" {
		m.notice = "Logs without a value cannot be turned into a log query."
		return nil
	}
	query := logquery.Keep(m.query, m.countField, value)
	if query == m.query {
		return m.switchTab(logsTab)
	}
	m.tab = logsTab
	return m.setQuery(query)
}

func (m *Model) nextCountField() tea.Cmd {
	if m.tab != countsTab {
		return nil
	}
	m.countField = countFields[(slices.Index(countFields, m.countField)+1)%len(countFields)]
	m.counts, m.selectedCount, m.countOffset = nil, 0, 0
	m.feeds[countsTab].stopped = false
	return m.fetch(countsTab)
}

// copySelection copies part of the selected row.
func (m *Model) copySelection(key string) tea.Cmd {
	if m.rowCount() == 0 {
		return nil
	}
	what, text := "message", ""
	switch {
	case key == "u":
		what, text = "link", m.webURL(time.Now())
	case key == "Y":
		what, text = "trace ID", m.selectedValue("trace_id")
	case m.tab == patternsTab:
		what, text = "pattern", m.patterns[m.selectedPattern].Template
	case m.tab == countsTab:
		what, text = "value", m.counts[m.selectedCount].Value
	default:
		text = m.entries[m.selected].Body
	}
	if text == "" {
		m.notice = "This row has no " + what + " to copy."
		return nil
	}
	m.notice = "Copied the " + what + "."
	return m.options.Copy(termtext.Clean(text))
}

func (m *Model) fetchCounts(ctx context.Context) tea.Cmd {
	client, generation, field := m.options.Client, m.generation, m.countField
	query := api.LogCountsQuery{Query: m.query, From: m.windowStart(), GroupBy: field, PageSize: countsPageSize}
	return func() tea.Msg {
		result, err := client.CountLogsCLI(ctx, query)
		return countsMsg{generation: generation, field: field, result: result, err: err}
	}
}

func (m *Model) setCounts(result *api.LogCountsResult) {
	selected := ""
	if m.selectedCount < len(m.counts) {
		selected = m.counts[m.selectedCount].Value
	}
	m.counts, m.countTotal = result.Counts, result.Total
	index := slices.IndexFunc(m.counts, func(c api.LogCount) bool { return c.Value == selected })
	if index < 0 {
		index = max(min(m.selectedCount, len(m.counts)-1), 0)
	}
	m.selectedCount = index
}

// windowStart is the start of the picked time range by the server's clock.
func (m *Model) windowStart() string {
	return fmt.Sprintf("now-%ds", max(int(m.since.Seconds()), 1))
}
