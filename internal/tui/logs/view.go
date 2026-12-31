package logs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/rootlyhq/rootly-cli/internal/api"
	"github.com/rootlyhq/rootly-cli/internal/termtext"
)

const (
	minWidth, minHeight = 50, 12
	splitWidth          = 110
	maxWrappedLines     = 3
	maxBarWidth         = 30
	timeLayout          = "15:04:05.000"
)

var (
	purple = lipgloss.Color("#8B5CF6")
	muted  = lipgloss.Color("#7B8494")
	border = lipgloss.Color("#4B5563")
	red    = lipgloss.Color("#EF4444")
	amber  = lipgloss.Color("#F59E0B")
	green  = lipgloss.Color("#10B981")
	blue   = lipgloss.Color("#4D96FF")
	light  = lipgloss.Color("#F9FAFB")

	plainStyle    = lipgloss.NewStyle()
	boldStyle     = lipgloss.NewStyle().Bold(true)
	mutedStyle    = lipgloss.NewStyle().Foreground(muted)
	accentStyle   = lipgloss.NewStyle().Foreground(purple)
	serviceStyle  = lipgloss.NewStyle().Foreground(blue)
	brandStyle    = lipgloss.NewStyle().Background(lipgloss.Color("#7C3AED")).Foreground(light).Bold(true)
	matchStyle    = lipgloss.NewStyle().Background(amber).Foreground(lipgloss.Color("#111827"))
	selectedStyle = lipgloss.NewStyle().Background(lipgloss.Color("#312E58"))
)

type column struct {
	title string
	width int
}

type cell struct {
	text  string
	style lipgloss.Style
	// searchable marks text in which the words of the query stand out.
	searchable bool
}

// View renders the whole screen.
func (m *Model) View() tea.View {
	view := tea.NewView(m.render())
	view.AltScreen = true
	view.WindowTitle = "Rootly logs"
	return view
}

func (m *Model) render() string {
	if m.width < minWidth || m.height < minHeight {
		return fmt.Sprintf("Make the terminal at least %d×%d", minWidth, minHeight)
	}
	lines := []string{m.headerLine(), m.queryLine()}
	lines = append(lines, m.body()...)
	lines = append(lines, m.noticeLine())
	lines = append(lines, m.footer()...)
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width, "…")
	}
	return strings.Join(lines, "\n")
}

func (m *Model) bodyHeight() int {
	return m.height - 3 - m.footerHeight()
}

func (m *Model) footerHeight() int {
	if m.editor != noEditor {
		return 3
	}
	return 1
}

func (m *Model) headerLine() string {
	left := brandStyle.Render(" ROOTLY ")
	for i, title := range []string{"Logs", "Patterns", "Counts"} {
		style := mutedStyle
		if tab(i) == m.tab {
			style = accentStyle.Bold(true).Underline(true)
		}
		left += "  " + style.Render(title)
	}
	left += "   " + m.stateLabel()

	current := m.feeds[m.tab]
	right := fmt.Sprintf("%d rows", m.rowCount())
	if !current.updatedAt.IsZero() {
		right += " · updated " + current.updatedAt.Format("15:04:05")
	}
	return justify(left, mutedStyle.Render(right), m.width)
}

func (m *Model) stateLabel() string {
	current := m.feeds[m.tab]
	switch {
	case current.stopped:
		return colored(red, "✗ stopped")
	case current.err != nil:
		return colored(amber, "↻ retrying")
	case m.tab == logsTab && m.paused:
		return colored(amber, "‖ paused") + mutedStyle.Render(newLabel(len(m.pending)))
	case current.updatedAt.IsZero():
		return mutedStyle.Render("◌ loading")
	case m.tab == logsTab:
		return colored(green, "● live") + mutedStyle.Render(newLabel(m.unseen))
	default:
		return mutedStyle.Render("every 30s")
	}
}

func newLabel(count int) string {
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("  +%d new", count)
}

func (m *Model) queryLine() string {
	query := mutedStyle.Render("› all logs")
	if m.query != "" {
		query = accentStyle.Render("› ") + termtext.Line(m.query)
	}
	picker := m.rangePicker()
	return justify(ansi.Truncate(query, max(m.width-ansi.StringWidth(picker)-1, 1), "…"), picker, m.width)
}

func (m *Model) rangePicker() string {
	labels := make([]string, 0, len(timeRanges)+1)
	custom := true
	for _, r := range timeRanges {
		style := mutedStyle
		if r.duration == m.since {
			style, custom = accentStyle.Bold(true).Underline(true), false
		}
		labels = append(labels, style.Render(r.label))
	}
	if custom {
		labels = append(labels, accentStyle.Bold(true).Render(m.since.String()))
	}
	return strings.Join(labels, " ")
}

func (m *Model) noticeLine() string {
	switch {
	case m.notice != "":
		return colored(amber, termtext.Line(m.notice))
	case m.feeds[m.tab].err != nil:
		return colored(red, termtext.Line(m.feeds[m.tab].err.Error()))
	case m.tab == logsTab && m.older.loading:
		return mutedStyle.Render("Loading older logs…")
	case m.tab == logsTab && m.missed:
		return colored(amber, "More logs arrive than the API lets the CLI read. Add a filter to see all of them.")
	case m.tab == patternsTab && m.ignoredFilters != "":
		return colored(amber, "Patterns ignore these filters: "+termtext.Line(m.ignoredFilters))
	default:
		return ""
	}
}

func (m *Model) footer() []string {
	switch m.editor {
	case queryEditor:
		return panel("Search · Enter apply · Esc cancel", []string{m.input.View()}, m.width, 3, purple)
	case filterEditor:
		return panel("Add filter · Enter apply · Esc cancel", []string{m.input.View()}, m.width, 3, purple)
	case lastFilterEditor:
		return panel("Edit last filter · Enter apply · Esc cancel", []string{m.input.View()}, m.width, 3, purple)
	}
	var hints [][2]string
	switch m.tab {
	case patternsTab:
		hints = [][2]string{{"d", "show logs"}, {"enter", "details"}}
	case countsTab:
		hints = [][2]string{{"enter", "show logs"}, {"b", "group by"}}
	default:
		hints = [][2]string{{"space", "pause"}, {"enter", "details"}}
	}
	hints = append(hints, [][2]string{{"/", "search"}, {"s l t", "only this service, level, trace"}, {"[ ]", "range"}, {"y", "copy"}, {"o", "web"}, {"tab", "next"}, {"?", "help"}, {"q", "quit"}}...)
	parts := make([]string, len(hints))
	for i, hint := range hints {
		parts[i] = accentStyle.Render(hint[0]) + " " + mutedStyle.Render(hint[1])
	}
	return []string{strings.Join(parts, "  ")}
}

func (m *Model) body() []string {
	height := m.bodyHeight()
	if m.help {
		return panel("Keys · any key to close", helpLines(), m.width, height, purple)
	}
	listWidth, detailWidth := m.columns()
	var list, details []string
	if listWidth > 0 {
		list = panel(m.listTitle(), m.listLines(listWidth-2, height-2), listWidth, height, border)
	}
	if detailWidth > 0 {
		lines := m.detailLines(detailWidth - 4)
		scroll := min(m.detailScroll, m.maxDetailScroll(len(lines)))
		details = panel("Details", indent(lines[scroll:]), detailWidth, height, purple)
	}
	if list == nil {
		return details
	}
	for i := range details {
		list[i] += details[i]
	}
	return list
}

// columns returns the widths of the list and of the details; narrow terminals show one at a time.
func (m *Model) columns() (list, details int) {
	switch {
	case !m.details || m.rowCount() == 0 || m.tab == countsTab:
		return m.width, 0
	case m.width < splitWidth:
		return 0, m.width
	default:
		details = m.width * 2 / 5
		return m.width - details, details
	}
}

func (m *Model) listTitle() string {
	if m.tab == patternsTab {
		return "Most frequent patterns"
	}
	if m.tab == countsTab {
		return fmt.Sprintf("Logs by %s · %d in total", fieldLabel(m.countField), m.countTotal)
	}
	var errorCount, warnCount int
	for _, entry := range m.entries {
		switch severityGroup(entry.Severity) {
		case "error":
			errorCount++
		case "warn":
			warnCount++
		}
	}
	return fmt.Sprintf("Newest first · %d errors · %d warnings", errorCount, warnCount)
}

func (m *Model) tableColumns(width int) []column {
	service := max(min(width/6, 24), 10)
	columns := []column{{"TIME", 12}, {"LEVEL", 5}, {"SERVICE", service}, {"MESSAGE", 0}}
	switch m.tab {
	case patternsTab:
		columns = []column{{"COUNT", 9}, {"CHANGE", 8}, {"LEVEL", 5}, {"SERVICE", service}, {"PATTERN", 0}}
	case countsTab:
		columns = []column{{strings.ToUpper(fieldLabel(m.countField)), width / 3}, {"COUNT", 10}, {"SHARE", 6}, {"", 0}}
	}
	used := 2
	for _, c := range columns[:len(columns)-1] {
		used += c.width + 2
	}
	columns[len(columns)-1].width = max(width-used, 1)
	return columns
}

func (m *Model) rowCells(index int) []cell {
	if m.tab == countsTab {
		return m.countCells(m.counts[index])
	}
	if m.tab == patternsTab {
		pattern := m.patterns[index]
		return []cell{
			{text: strconv.FormatInt(pattern.Total, 10), style: boldStyle},
			changeCell(pattern.ChangePercent),
			severityCell(pattern.MaxSeverity),
			{text: termtext.Line(pattern.Service), style: serviceStyle},
			{text: patternLabel(pattern), style: plainStyle, searchable: true},
		}
	}
	entry := m.entries[index]
	return []cell{
		{text: entry.Timestamp.Local().Format(timeLayout), style: mutedStyle},
		severityCell(entry.Severity),
		{text: termtext.Line(entry.Service), style: serviceStyle},
		{text: termtext.Line(entry.Body), style: plainStyle, searchable: true},
	}
}

func (m *Model) countCells(count api.LogCount) []cell {
	value := cell{text: termtext.Line(count.Value), style: serviceStyle}
	if m.countField == "severity" {
		value = severityCell(count.Value)
	}
	if value.text == "" {
		value = cell{text: "(empty)", style: mutedStyle}
	}
	return []cell{
		value,
		{text: strconv.FormatInt(count.Count, 10), style: boldStyle},
		{text: fmt.Sprintf("%.1f%%", 100*float64(count.Count)/float64(max(m.countTotal, 1))), style: mutedStyle},
		{text: strings.Repeat("█", int(maxBarWidth*count.Count/max(m.counts[0].Count, 1))), style: accentStyle},
	}
}

func patternLabel(pattern api.LogPattern) string {
	label := termtext.Line(pattern.Template)
	if len(pattern.Detectors) > 0 {
		label = "⚑ " + termtext.Line(strings.Join(pattern.Detectors, ", ")) + " · " + label
	}
	return label
}

func changeCell(change *int64) cell {
	switch {
	case change == nil:
		return cell{text: "–", style: mutedStyle}
	case *change > 0:
		return cell{text: fmt.Sprintf("▲ %d%%", *change), style: lipgloss.NewStyle().Foreground(amber)}
	case *change < 0:
		return cell{text: fmt.Sprintf("▼ %d%%", -*change), style: lipgloss.NewStyle().Foreground(green)}
	default:
		return cell{text: "0%", style: mutedStyle}
	}
}

func severityGroup(severity string) string {
	severity = strings.ToLower(severity)
	switch {
	case strings.HasPrefix(severity, "err"), strings.HasPrefix(severity, "fatal"), strings.HasPrefix(severity, "crit"),
		strings.HasPrefix(severity, "alert"), strings.HasPrefix(severity, "emerg"), strings.HasPrefix(severity, "panic"):
		return "error"
	case strings.HasPrefix(severity, "warn"):
		return "warn"
	case strings.HasPrefix(severity, "info"), strings.HasPrefix(severity, "notice"):
		return "info"
	default:
		return ""
	}
}

func severityCell(severity string) cell {
	style := mutedStyle
	switch severityGroup(severity) {
	case "error":
		style = lipgloss.NewStyle().Foreground(red).Bold(true)
	case "warn":
		style = lipgloss.NewStyle().Foreground(amber)
	case "info":
		style = lipgloss.NewStyle().Foreground(green)
	}
	return cell{text: termtext.Line(severity), style: style}
}

func (m *Model) listLines(width, height int) []string {
	columns := m.tableColumns(width)
	header := make([]cell, len(columns))
	for i, c := range columns {
		header[i] = cell{text: c.title, style: mutedStyle.Bold(true)}
	}
	lines := m.rowLines(columns, header, false)
	if m.rowCount() == 0 {
		return append(lines, "", "  "+mutedStyle.Render(m.emptyMessage()))
	}
	selected, offset := m.position()
	for i := *offset; i < m.rowCount() && len(lines) < height; i++ {
		lines = append(lines, m.rowLines(columns, m.rowCells(i), i == *selected)...)
	}
	return lines
}

func (m *Model) emptyMessage() string {
	current := m.feeds[m.tab]
	switch {
	case current.err != nil:
		return "Nothing loaded."
	case current.updatedAt.IsZero():
		return "Loading…"
	case m.tab == patternsTab:
		return "No patterns in this time range."
	case m.tab == countsTab:
		return "No logs in this time range."
	default:
		return "No matching logs yet. New ones appear here."
	}
}

func (m *Model) rowLines(columns []column, cells []cell, selected bool) []string {
	last := len(cells) - 1
	messages := m.messageLines(cells[last].text, columns[last].width)
	lines := make([]string, len(messages))
	for n, message := range messages {
		marker, gap := "  ", "  "
		if selected {
			marker, gap = selectedStyle.Foreground(purple).Render("▌ "), selectedStyle.Render("  ")
		}
		var line strings.Builder
		line.WriteString(marker)
		for i, c := range columns {
			text := cells[i].text
			switch {
			case i == last:
				text = message
			case n > 0:
				text = ""
			}
			style := cells[i].style
			if selected {
				style = style.Background(selectedStyle.GetBackground()).Bold(true)
				if i == last {
					style = style.Foreground(light)
				}
			}
			if text = fit(text, c.width); cells[i].searchable {
				line.WriteString(m.highlight(text, style))
			} else {
				line.WriteString(style.Render(text))
			}
			if i < last {
				line.WriteString(gap)
			}
		}
		lines[n] = line.String()
	}
	return lines
}

// highlight renders text so that the words of the query stand out.
func (m *Model) highlight(text string, style lipgloss.Style) string {
	if m.matches == nil {
		return style.Render(text)
	}
	var out strings.Builder
	end := 0
	for _, match := range m.matches.FindAllStringIndex(text, -1) {
		out.WriteString(style.Render(text[end:match[0]]))
		out.WriteString(matchStyle.Render(text[match[0]:match[1]]))
		end = match[1]
	}
	out.WriteString(style.Render(text[end:]))
	return out.String()
}

func (m *Model) messageLines(message string, width int) []string {
	if !m.wrap || ansi.StringWidth(message) <= width {
		return []string{message}
	}
	lines := strings.Split(ansi.Wrap(message, width, ""), "\n")
	if len(lines) > maxWrappedLines {
		lines[maxWrappedLines-1] = ansi.Truncate(lines[maxWrappedLines-1], width-1, "") + "…"
		lines = lines[:maxWrappedLines]
	}
	return lines
}

// scrollToSelection keeps the selected row on screen, and the details from scrolling past their end.
func (m *Model) scrollToSelection() {
	listWidth, detailWidth := m.columns()
	if detailWidth > 0 {
		m.detailScroll = min(m.detailScroll, m.maxDetailScroll(len(m.detailLines(detailWidth-4))))
	}
	if listWidth == 0 {
		return
	}
	columns := m.tableColumns(listWidth - 2)
	messageWidth := columns[len(columns)-1].width
	available := m.listHeight()
	selectedRow, firstRow := m.position()
	selected := *selectedRow
	offset := min(*firstRow, selected)
	if m.rowCount() == 0 {
		offset = 0
	} else {
		used := 0
		for first := selected; first >= offset; first-- {
			cells := m.rowCells(first)
			used += len(m.messageLines(cells[len(cells)-1].text, messageWidth))
			if used > available {
				offset = min(first+1, selected)
				break
			}
		}
	}
	*firstRow = offset
}

// listHeight is the space for rows inside the panel border and below the column titles.
func (m *Model) listHeight() int {
	return max(m.bodyHeight()-3, 1)
}

func (m *Model) maxDetailScroll(lines int) int {
	return max(lines-(m.bodyHeight()-2), 0)
}

func (m *Model) pageStep() int {
	return max(m.listHeight()/2, 1)
}

func (m *Model) detailLines(width int) []string {
	if m.tab == patternsTab {
		return m.patternDetails(m.patterns[m.selectedPattern], width)
	}
	return m.logDetails(m.entries[m.selected], width)
}

func (m *Model) logDetails(entry api.LogEntry, width int) []string {
	lines := fieldLines([][2]string{
		{"time", entry.Timestamp.Local().Format("2006-01-02 " + timeLayout + " MST")},
		{"level", entry.Severity},
		{"service", entry.Service},
		{"index", entry.Index},
		{"trace", entry.TraceID},
		{"span", entry.SpanID},
		{"pattern", entry.PatternHash},
	}, width)
	lines = append(lines, section("Message", m.messageBlock(entry.Body, width))...)
	lines = append(lines, section("Attributes", attributeLines(entry.Attributes, width))...)
	return append(lines, section("Resource", attributeLines(entry.ResourceAttributes, width))...)
}

func (m *Model) patternDetails(pattern api.LogPattern, width int) []string {
	firstSeen := ""
	if pattern.FirstSeen != nil {
		firstSeen = pattern.FirstSeen.Local().Format("2006-01-02 15:04:05 MST")
	}
	previous := ""
	if pattern.PreviousTotal != nil {
		previous = strconv.FormatInt(*pattern.PreviousTotal, 10)
	}
	lines := fieldLines([][2]string{
		{"service", pattern.Service},
		{"count", strconv.FormatInt(pattern.Total, 10)},
		{"previous", previous},
		{"errors", strconv.FormatInt(pattern.Errors, 10)},
		{"warnings", strconv.FormatInt(pattern.Warnings, 10)},
		{"level", pattern.MaxSeverity},
		{"first seen", firstSeen},
		{"flagged", strings.Join(pattern.Detectors, ", ")},
		{"pattern", pattern.PatternHash},
	}, width)
	return append(lines, section("Example", m.messageBlock(pattern.Template, width))...)
}

func fieldLines(fields [][2]string, width int) []string {
	const labelWidth = 11
	var lines []string
	for _, field := range fields {
		value := termtext.Line(field[1])
		if value == "" {
			continue
		}
		for i, part := range strings.Split(ansi.Hardwrap(value, max(width-labelWidth, 1), true), "\n") {
			label := ""
			if i == 0 {
				label = field[0]
			}
			lines = append(lines, mutedStyle.Render(fit(label, labelWidth))+part)
		}
	}
	return lines
}

func attributeLines(attributes map[string]string, width int) []string {
	var lines []string
	for _, key := range slices.Sorted(maps.Keys(attributes)) {
		text := serviceStyle.Render(termtext.Line(key)) + mutedStyle.Render(" = ") + termtext.Line(attributes[key])
		lines = append(lines, strings.Split(ansi.Wrap(text, width, ""), "\n")...)
	}
	return lines
}

func (m *Model) messageBlock(body string, width int) []string {
	var formatted bytes.Buffer
	if json.Indent(&formatted, []byte(body), "", "  ") == nil && strings.HasPrefix(strings.TrimSpace(body), "{") {
		body = formatted.String()
	}
	lines := strings.Split(ansi.Wrap(strings.TrimSpace(termtext.Clean(body)), width, ""), "\n")
	for i, line := range lines {
		lines[i] = m.highlight(line, plainStyle)
	}
	return lines
}

func section(title string, lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	return append([]string{"", accentStyle.Bold(true).Render(title)}, lines...)
}

func helpLines() []string {
	keys := [][2]string{
		{"space", "Pause or resume; new logs wait in a buffer while paused"},
		{"tab", "Switch between logs, patterns and counts"},
		{"[ ]", "Shorter or longer time range"},
		{"/", "Edit the query; @name inserts a saved query"},
		{"f e x", "Add a filter, edit the last one, remove the last one"},
		{"c", "Clear the query"},
		{"s l t", "Keep only this service, level or trace"},
		{"S L T", "Exclude this service, level or trace"},
		{"j k", "Next or previous row; past the last log, load older ones"},
		{"g G", "First row, where new logs are followed, or last row"},
		{"enter", "Show or hide the details; J and K scroll them"},
		{"y Y u", "Copy the message, the trace ID or the web link"},
		{"d", "Show the logs of the selected pattern"},
		{"b", "Count by service, level or index"},
		{"w", "Wrap long messages"},
		{"o", "Open the selection in Rootly"},
		{"r", "Refresh now"},
		{"q", "Quit"},
	}
	lines := make([]string, len(keys))
	for i, key := range keys {
		lines[i] = " " + accentStyle.Render(fit(key[0], 8)) + key[1]
	}
	return lines
}

func indent(lines []string) []string {
	indented := make([]string, len(lines))
	for i, line := range lines {
		indented[i] = " " + line
	}
	return indented
}

func colored(c interface{ RGBA() (r, g, b, a uint32) }, text string) string {
	return lipgloss.NewStyle().Foreground(c).Render(text)
}

// panel draws a titled border of exactly width by height cells around lines.
func panel(title string, lines []string, width, height int, c interface{ RGBA() (r, g, b, a uint32) }) []string {
	inner := width - 2
	title = ansi.Truncate(title, max(inner-3, 0), "…")
	top := colored(c, "╭─ "+title+" "+strings.Repeat("─", max(inner-3-ansi.StringWidth(title), 0))+"╮")
	out := make([]string, 0, height)
	out = append(out, top)
	for i := 0; i < height-2; i++ {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		out = append(out, colored(c, "│")+fit(line, inner)+colored(c, "│"))
	}
	return append(out, colored(c, "╰"+strings.Repeat("─", inner)+"╯"))
}

// fit cuts or pads text to exactly width cells.
func fit(text string, width int) string {
	text = ansi.Truncate(text, width, "…")
	return text + strings.Repeat(" ", max(width-ansi.StringWidth(text), 0))
}

func justify(left, right string, width int) string {
	gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}
