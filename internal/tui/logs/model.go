// Package logs is the interactive terminal view of live logs and log patterns.
package logs

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/logquery"
	"github.com/rootlyhq/rootly-cli/internal/logtail"
)

const (
	summaryInterval  = 30 * time.Second
	patternsPageSize = 25
	countsPageSize   = 50
	webMargin        = 5 * time.Second
)

// Client loads the data that the view shows.
type Client interface {
	logtail.Fetcher
	ListLogPatternsCLI(ctx context.Context, query api.LogPatternsQuery) (*api.LogPatternsResult, error)
	CountLogsCLI(ctx context.Context, query api.LogCountsQuery) (*api.LogCountsResult, error)
}

// Options configures the view.
type Options struct {
	Client      Client
	Query       string
	Since       time.Duration
	Interval    time.Duration
	BufferSize  int
	WebURL      string
	OpenBrowser func(ctx context.Context, url string) error
	// Copy puts text on the clipboard.
	Copy func(text string) tea.Cmd
	// ExpandQuery replaces the names of saved queries in a query that the user typed.
	ExpandQuery func(query string) (string, error)
}

type tab int

const (
	logsTab tab = iota
	patternsTab
	countsTab
	tabCount
)

type editor int

const (
	noEditor editor = iota
	queryEditor
	filterEditor
	lastFilterEditor
)

// feed tracks the polling of one tab.
type feed struct {
	interval  time.Duration
	timer     int
	loading   bool
	stopped   bool
	failures  int
	err       error
	updatedAt time.Time
}

type logsMsg struct {
	generation int
	batch      logtail.Batch
	err        error
}

type patternsMsg struct {
	generation int
	result     *api.LogPatternsResult
	err        error
}

type countsMsg struct {
	generation int
	field      string
	result     *api.LogCountsResult
	err        error
}

type timerMsg struct {
	tab   tab
	timer int
}

type browserMsg struct{ err error }

// Model is the Bubble Tea model of the view.
type Model struct {
	ctx     context.Context
	options Options

	generation int
	fetchCtx   context.Context
	cancel     context.CancelFunc
	poller     *logtail.Poller
	feeds      [tabCount]feed

	tab           tab
	query         string
	matches       *regexp.Regexp
	since         time.Duration
	width, height int

	entries  []api.LogEntry
	pending  []api.LogEntry
	selected int
	offset   int
	unseen   int
	paused   bool
	missed   bool
	older    older

	patterns        []api.LogPattern
	ignoredFilters  string
	selectedPattern int
	patternOffset   int

	counts        []api.LogCount
	countTotal    int64
	countField    string
	selectedCount int
	countOffset   int

	wrap         bool
	details      bool
	detailScroll int
	help         bool
	notice       string

	editor editor
	input  textinput.Model
}

// New creates the view. Polling stops when ctx is canceled.
func New(ctx context.Context, options Options) *Model {
	input := textinput.New()
	input.Prompt = "› "
	m := &Model{ctx: ctx, options: options, input: input, since: options.Since, countField: countFields[0], width: 80, height: 24}
	m.feeds[logsTab].interval = options.Interval
	m.feeds[patternsTab].interval = summaryInterval
	m.feeds[countsTab].interval = summaryInterval
	m.reset(strings.TrimSpace(options.Query))
	return m
}

// Init starts polling logs.
func (m *Model) Init() tea.Cmd {
	return m.fetch(logsTab)
}

// Update handles one message.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.handle(msg)
	m.scrollToSelection()
	return m, cmd
}

func (m *Model) handle(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(max(msg.Width-8, 1))
	case logsMsg:
		if msg.generation != m.generation {
			return nil
		}
		if msg.err == nil {
			m.addEntries(msg.batch)
		}
		return m.finish(logsTab, msg.err)
	case patternsMsg:
		if msg.generation != m.generation {
			return nil
		}
		if msg.err == nil {
			m.setPatterns(msg.result)
		}
		return m.finish(patternsTab, msg.err)
	case countsMsg:
		if msg.generation != m.generation {
			return nil
		}
		if msg.field != m.countField {
			m.feeds[countsTab].loading = false
			return m.fetch(countsTab)
		}
		if msg.err == nil {
			m.setCounts(msg.result)
		}
		return m.finish(countsTab, msg.err)
	case olderMsg:
		m.addOlder(msg)
	case timerMsg:
		if msg.tab == m.tab && msg.timer == m.feeds[msg.tab].timer {
			return m.fetch(msg.tab)
		}
	case browserMsg:
		if msg.err != nil {
			m.notice = "Could not open the browser: " + msg.err.Error()
		}
	case tea.KeyPressMsg:
		m.notice = ""
		if m.editor != noEditor {
			return m.handleEditorKey(msg)
		}
		return m.handleKey(msg)
	default:
		if m.editor != noEditor {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return cmd
		}
	}
	return nil
}

func (m *Model) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if key == "ctrl+c" || key == "q" {
		m.cancel()
		return tea.Quit
	}
	if m.help {
		m.help = false
		return nil
	}
	switch key {
	case "?":
		m.help = true
	case "tab":
		return m.switchTab((m.tab + 1) % tabCount)
	case "shift+tab":
		return m.switchTab((m.tab + tabCount - 1) % tabCount)
	case "[", "]":
		return m.changeRange(key == "]")
	case "s", "S":
		return m.filterBySelection("service", key == "S")
	case "l", "L":
		return m.filterBySelection("severity", key == "L")
	case "t", "T":
		return m.filterBySelection("trace_id", key == "T")
	case "y", "Y", "u":
		return m.copySelection(key)
	case "b":
		return m.nextCountField()
	case "space":
		if m.tab == logsTab {
			m.togglePause()
		}
	case "/":
		return m.edit(queryEditor, m.query)
	case "f":
		return m.edit(filterEditor, "")
	case "e":
		_, last := logquery.SplitLast(m.query)
		return m.edit(lastFilterEditor, last)
	case "x":
		rest, _ := logquery.SplitLast(m.query)
		return m.setQuery(rest)
	case "c":
		return m.setQuery("")
	case "r":
		return m.refresh()
	case "j", "down":
		return m.moveDown(1)
	case "k", "up":
		m.moveSelection(-1)
	case "pgdown", "ctrl+d":
		return m.moveDown(m.pageStep())
	case "pgup", "ctrl+u":
		m.moveSelection(-m.pageStep())
	case "g", "home":
		m.moveSelection(-m.rowCount())
	case "G", "end":
		return m.moveDown(m.rowCount())
	case "J":
		m.detailScroll++
	case "K":
		m.detailScroll = max(m.detailScroll-1, 0)
	case "enter":
		if m.tab == countsTab {
			return m.showCountedLogs()
		}
		m.details = !m.details
		m.detailScroll = 0
	case "esc":
		m.details = false
	case "w":
		m.wrap = !m.wrap
	case "d":
		return m.showPatternLogs()
	case "o":
		return m.openInBrowser()
	}
	return nil
}

func (m *Model) handleEditorKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		m.cancel()
		return tea.Quit
	case "esc":
		m.closeEditor()
		return nil
	case "enter":
		value, err := m.options.ExpandQuery(m.input.Value())
		if err != nil {
			m.notice = err.Error()
			return nil
		}
		switch m.editor {
		case filterEditor:
			value = strings.TrimSpace(m.query + " " + value)
		case lastFilterEditor:
			rest, _ := logquery.SplitLast(m.query)
			value = strings.TrimSpace(rest + " " + value)
		}
		m.closeEditor()
		return m.setQuery(value)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return cmd
}

func (m *Model) edit(kind editor, value string) tea.Cmd {
	m.editor = kind
	m.input.Placeholder = `service:gateway severity:(error OR fatal) "connection refused"`
	if kind != queryEditor {
		m.input.Placeholder = "severity:error, -service:cron or @http.status_code:502"
	}
	m.input.SetValue(value)
	m.input.CursorEnd()
	return m.input.Focus()
}

func (m *Model) closeEditor() {
	m.editor = noEditor
	m.input.Blur()
}

// reset drops everything loaded for the previous query.
func (m *Model) reset(query string) {
	if m.cancel != nil {
		m.cancel()
	}
	m.generation++
	m.fetchCtx, m.cancel = context.WithCancel(m.ctx)
	m.query = query
	m.matches = matcher(query)
	m.poller = logtail.NewPoller(m.options.Client, query, m.since, m.options.Interval)
	for i := range m.feeds {
		m.feeds[i] = feed{interval: m.feeds[i].interval, timer: m.feeds[i].timer + 1}
	}
	m.entries, m.pending, m.patterns, m.counts = nil, nil, nil, nil
	m.older = older{token: m.older.token + 1}
	m.selected, m.offset, m.unseen = 0, 0, 0
	m.selectedPattern, m.patternOffset, m.detailScroll = 0, 0, 0
	m.selectedCount, m.countOffset = 0, 0
	m.paused, m.missed = false, false
	m.ignoredFilters = ""
}

func (m *Model) setQuery(query string) tea.Cmd {
	if query == m.query {
		return nil
	}
	m.reset(query)
	return m.fetch(m.tab)
}

func (m *Model) switchTab(next tab) tea.Cmd {
	m.tab = next
	m.detailScroll = 0
	current := &m.feeds[next]
	if current.loading || current.stopped {
		return nil
	}
	return m.schedule(next, current.interval-time.Since(current.updatedAt))
}

func (m *Model) refresh() tea.Cmd {
	if m.feeds[m.tab].loading {
		return nil
	}
	m.feeds[m.tab].stopped = false
	return m.fetch(m.tab)
}

func (m *Model) fetch(target tab) tea.Cmd {
	current := &m.feeds[target]
	if current.loading {
		return nil
	}
	current.loading = true
	current.timer++
	ctx, generation := m.fetchCtx, m.generation
	if target == countsTab {
		return m.fetchCounts(ctx)
	}
	if target == patternsTab {
		client := m.options.Client
		query := api.LogPatternsQuery{Query: m.query, From: m.windowStart(), PageSize: patternsPageSize}
		return func() tea.Msg {
			result, err := client.ListLogPatternsCLI(ctx, query)
			return patternsMsg{generation: generation, result: result, err: err}
		}
	}
	poller := m.poller
	return func() tea.Msg {
		batch, err := poller.Poll(ctx)
		return logsMsg{generation: generation, batch: batch, err: err}
	}
}

// finish records the outcome of a fetch and schedules the next one.
func (m *Model) finish(target tab, err error) tea.Cmd {
	current := &m.feeds[target]
	current.loading = false
	current.updatedAt = time.Now()
	current.err = err
	if err == nil {
		current.failures = 0
		return m.schedule(target, current.interval)
	}
	current.failures++
	if !logtail.Retryable(err) {
		current.stopped = true
		return nil
	}
	return m.schedule(target, logtail.RetryDelay(err, current.interval, current.failures))
}

func (m *Model) schedule(target tab, delay time.Duration) tea.Cmd {
	if delay <= 0 {
		return m.fetch(target)
	}
	m.feeds[target].timer++
	msg := timerMsg{tab: target, timer: m.feeds[target].timer}
	return tea.Tick(delay, func(time.Time) tea.Msg { return msg })
}

func (m *Model) addEntries(batch logtail.Batch) {
	m.missed = batch.Missed
	if m.paused {
		m.pending = m.merge(m.pending, batch.Entries)
		return
	}
	m.show(batch.Entries)
}

// show adds new logs to the list. A reader at the top follows them.
func (m *Model) show(entries []api.LogEntry) {
	following := m.selected == 0
	added := m.insert(entries)
	if following {
		m.selected, m.offset = 0, 0
		return
	}
	m.unseen += added
}

// insert adds the logs that are not in the list yet, without moving the selected one.
func (m *Model) insert(entries []api.LogEntry) int {
	known := make(map[string]bool, len(m.entries))
	for _, entry := range m.entries {
		known[entry.ID] = true
	}
	fresh := slices.DeleteFunc(slices.Clone(entries), func(e api.LogEntry) bool { return known[e.ID] })
	if len(fresh) == 0 {
		return 0
	}
	selectedID := ""
	if len(m.entries) > 0 {
		selectedID = m.entries[m.selected].ID
	}
	if len(m.entries)+len(fresh) > m.options.BufferSize {
		// The oldest logs are about to go, so older ones must load from a new position.
		m.older = older{token: m.older.token + 1}
	}
	m.entries = m.merge(m.entries, fresh)
	previous := m.selected
	if index := slices.IndexFunc(m.entries, func(e api.LogEntry) bool { return e.ID == selectedID }); index >= 0 {
		m.selected = index
	} else if selectedID != "" {
		m.selected = len(m.entries) - 1
	}
	m.offset = max(m.offset+m.selected-previous, 0)
	return len(fresh)
}

func (m *Model) merge(existing, added []api.LogEntry) []api.LogEntry {
	merged := slices.Concat(added, existing)
	slices.SortStableFunc(merged, func(a, b api.LogEntry) int { return b.Timestamp.Compare(a.Timestamp) })
	return merged[:min(len(merged), m.options.BufferSize)]
}

func (m *Model) togglePause() {
	m.paused = !m.paused
	if !m.paused {
		m.show(m.pending)
		m.pending = nil
	}
}

func (m *Model) setPatterns(result *api.LogPatternsResult) {
	selectedID := ""
	if m.selectedPattern < len(m.patterns) {
		selectedID = m.patterns[m.selectedPattern].ID
	}
	m.patterns = result.Patterns
	m.ignoredFilters = result.IgnoredFilters
	index := slices.IndexFunc(m.patterns, func(p api.LogPattern) bool { return p.ID == selectedID })
	if index < 0 {
		index = max(min(m.selectedPattern, len(m.patterns)-1), 0)
	}
	m.selectedPattern = index
}

func (m *Model) rowCount() int {
	switch m.tab {
	case patternsTab:
		return len(m.patterns)
	case countsTab:
		return len(m.counts)
	default:
		return len(m.entries)
	}
}

// position returns the selected row and the first visible row of the current tab.
func (m *Model) position() (selected, offset *int) {
	switch m.tab {
	case patternsTab:
		return &m.selectedPattern, &m.patternOffset
	case countsTab:
		return &m.selectedCount, &m.countOffset
	default:
		return &m.selected, &m.offset
	}
}

// moveDown moves the selection down, and loads older logs when it is already on the last one.
func (m *Model) moveDown(delta int) tea.Cmd {
	if m.tab == logsTab && m.selected >= len(m.entries)-1 {
		return m.loadOlder()
	}
	m.moveSelection(delta)
	return nil
}

func (m *Model) moveSelection(delta int) {
	target, _ := m.position()
	*target = max(min(*target+delta, m.rowCount()-1), 0)
	m.detailScroll = 0
	if m.tab == logsTab && m.selected == 0 {
		m.unseen = 0
	}
}

func (m *Model) showPatternLogs() tea.Cmd {
	if m.tab != patternsTab || m.selectedPattern >= len(m.patterns) {
		return nil
	}
	query := m.patterns[m.selectedPattern].LogsQuery
	if query == "" {
		m.notice = "This pattern cannot be turned into a log query."
		return nil
	}
	m.tab = logsTab
	m.details = false
	if query == m.query {
		return m.switchTab(logsTab)
	}
	return m.setQuery(query)
}

func (m *Model) openInBrowser() tea.Cmd {
	target := m.webURL(time.Now())
	ctx, open := m.ctx, m.options.OpenBrowser
	return func() tea.Msg { return browserMsg{err: open(ctx, target)} }
}

// webURL links to the current tab in Rootly, around the selected log if there is one.
func (m *Model) webURL(now time.Time) string {
	params := url.Values{}
	if m.query != "" {
		params.Set("q", m.query)
	}
	page := "logs"
	if m.tab == patternsTab {
		page = "patterns"
	}
	preset := slices.IndexFunc(timeRanges, func(r timeRange) bool { return r.duration == m.since })
	switch {
	case m.tab == logsTab && m.selected < len(m.entries):
		// A log's own page shows its details.
		page += "/" + url.PathEscape(m.entries[m.selected].ID)
		at := m.entries[m.selected].Timestamp
		to := at.Add(webMargin)
		if limit := now.Add(-time.Second); to.After(limit) && limit.After(at) {
			to = limit
		}
		params.Set("range", "custom")
		params.Set("from", at.Add(-webMargin).UTC().Format(time.RFC3339Nano))
		params.Set("to", to.UTC().Format(time.RFC3339Nano))
	case preset >= 0:
		params.Set("range", timeRanges[preset].label)
	default:
		params.Set("range", "custom")
		params.Set("from", now.Add(-m.since).UTC().Format(time.RFC3339Nano))
		params.Set("to", now.Add(-time.Second).UTC().Format(time.RFC3339Nano))
	}
	return strings.TrimSuffix(m.options.WebURL, "/") + "/account/observability/" + page + "?" + params.Encode()
}

// Run shows the view until the user quits.
func Run(ctx context.Context, options Options, programOptions ...tea.ProgramOption) error {
	model := New(ctx, options)
	defer func() { model.cancel() }()
	_, err := tea.NewProgram(model, append(programOptions, tea.WithContext(ctx))...).Run()
	if errors.Is(err, tea.ErrInterrupted) || ctx.Err() != nil {
		return nil
	}
	return err
}

// matcher finds the words that a query searches for, or is nil when there are none.
func matcher(query string) *regexp.Regexp {
	terms := logquery.Text(query)
	if len(terms) == 0 {
		return nil
	}
	for i, term := range terms {
		terms[i] = regexp.QuoteMeta(term)
	}
	return regexp.MustCompile("(?i)" + strings.Join(terms, "|"))
}
