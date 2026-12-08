package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"garage-tui/internal/tui/screens"
	"garage-tui/internal/tui/style"
)

// eventLogLines is how many of the most recent event-log entries are kept
// visible on screen at once. It's a fixed strip shown under every tab's
// content, not a separate tab — a monitoring dashboard's activity feed is
// something you glance at alongside whatever you're looking at, not
// something you switch away to read.
const eventLogLines = 4

func (m Model) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}

	width := m.width
	if width <= 0 {
		width = 80
	}

	header := style.Header.Width(width).Render(" GARAGE TUI · status dashboard ")
	footer := style.Footer.Width(width).Render(m.footerHint())

	content := lipgloss.JoinVertical(lipgloss.Left, header, m.Content(width), footer)

	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

// Content is everything between the header and footer: tab bar, active
// tab (or dialog) and event log. The shell renders this inside its own
// frame.
func (m Model) Content(width int) string {
	parts := []string{renderTabBar(width, m.visibleTabs(), m.activeTab)}
	if m.showMeters() {
		parts = append(parts, lipgloss.NewStyle().PaddingLeft(1).Render(screens.MeterStrip(width-5, m.snapshot)))
	}
	parts = append(parts, m.renderBody(width), renderEventLog(width, m.events))
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

// showMeters: the meter strip heads the Monitor tabs once there's data,
// and gives way on short terminals (PHASE_4 §4.1).
func (m Model) showMeters() bool {
	if !m.hasSnapshot || m.dialog != dialogNone || (m.height > 0 && m.height < 30) {
		return false
	}
	return m.activeTab == tabOverview || m.activeTab == tabNodes || m.activeTab == tabActivity
}

// Hint is the key help for the shell's footer.
func (m Model) Hint() string {
	if m.dialog != dialogNone {
		return "dialog open: [enter] confirm  [esc] cancel"
	}
	extra := ""
	switch m.activeTab {
	case tabOverview, tabNodes:
		extra = fmt.Sprintf("  [v] %s  [w] %s  [+/-] interval", m.tileStyle, windowName(m.window))
	case tabActivity:
		extra = "  " + m.act.Hint()
	case tabBuckets:
		extra = "  [↑↓] select  [c] create  [d] delete  [u] new bucket user"
	case tabKeys:
		extra = "  [↑↓] select  [c] create  [d] delete  [g] grant  [r] revoke"
	}
	return fmt.Sprintf("[←→/tab] tab%s  [esc] menu · refresh %s", extra, m.interval)
}

// footerHint changes while a dialog is open: [q]/[tab]/[1-4] are all
// suspended then (handleDialogKey captures every key first), so showing
// their hints would be actively misleading — e.g. typing "q" as part of
// a bucket name must not look like it's about to quit.
func (m Model) footerHint() string {
	if m.dialog != dialogNone {
		return " dialog open — [Enter] confirm  [Esc] cancel "
	}
	return fmt.Sprintf(" [q] quit  [tab] switch  [1-4] jump · refresh every %s ", m.interval)
}

// renderBody returns the active dialog's view when one is open, otherwise
// the active tab's content. A dialog fully replaces the tab body (rather
// than overlaying it) — this codebase has no compositing/z-index system
// (Phase 1 deliberately avoided reproducing deno_tui's, which is exactly
// what caused its cross-pane bleed bug), so "replace, don't overlay" is
// the simple, robust choice: there's nothing to composite correctly.
func (m Model) renderBody(width int) string {
	switch m.dialog {
	case dialogConfirm:
		return m.confirm.View(width)
	case dialogSecret:
		return m.secret.View(width)
	default:
		return m.renderActiveTab(width)
	}
}

func (m Model) renderActiveTab(width int) string {
	switch m.activeTab {
	case tabNodes:
		return screens.Nodes(width, m.snapshot, m.hasSnapshot)
	case tabBuckets:
		return screens.Buckets(width, m.snapshot, m.hasSnapshot, m.selectedBucket)
	case tabKeys:
		return screens.Keys(width, m.snapshot, m.hasSnapshot, m.selectedKey)
	case tabActivity:
		tables := m.activityTables()
		rows, hidden, waiting := m.act.Prepare(tables)
		// Rows that fit: the terminal minus the shell's chrome, meter
		// strip, table header/note and event log (about 27 lines).
		maxRows := 12
		if m.height > 0 {
			maxRows = max(4, min(40, m.height-27))
		}
		return screens.Activity(width, maxRows, m.act, tables, rows, hidden, waiting)
	default:
		if !m.hasSnapshot || m.hist == nil {
			return screens.Overview(width, m.snapshot, m.hasSnapshot, m.lastGoodAt, time.Now())
		}
		now := time.Now()
		return screens.Tiles(width, m.hist, now, m.window, m.tileStyle) + "\n" + screens.OverviewFooter(width-4, m.snapshot, m.lastGoodAt, now)
	}
}

func renderTabBar(width int, tabs []tab, active tab) string {
	var rendered []string
	for i, t := range tabs {
		label := fmt.Sprintf(" %d %s ", i+1, t.label())
		if t == active {
			rendered = append(rendered, style.Active.Render("["+label+"]"))
		} else {
			rendered = append(rendered, style.Dim.Render(" "+label+" "))
		}
	}
	return lipgloss.NewStyle().Width(width).Render(lipgloss.JoinHorizontal(lipgloss.Top, rendered...))
}

func renderEventLog(width int, events []string) string {
	title := style.Dim.Render("EVENT LOG")

	start := 0
	if len(events) > eventLogLines {
		start = len(events) - eventLogLines
	}
	lines := []string{title}
	for _, e := range events[start:] {
		lines = append(lines, "  "+eventStyle(e).Render(e))
	}
	for len(lines) < eventLogLines+1 {
		lines = append(lines, "")
	}

	return style.Panel.Width(width - 4).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

func windowName(d time.Duration) string { return fmt.Sprintf("%dm", int(d.Minutes())) }

// eventStyle colours an event line by its severity mark (events.go).
func eventStyle(e string) lipgloss.Style {
	switch {
	case strings.Contains(e, "] "+evErr+" "):
		return style.Err
	case strings.Contains(e, "] "+evWarn+" "):
		return style.Warn
	case strings.Contains(e, "] "+evOK+" "):
		return style.OK
	}
	return style.Dim
}
