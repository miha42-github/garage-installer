package tui

import (
	"fmt"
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
	return lipgloss.JoinVertical(lipgloss.Left, renderTabBar(width, m.visibleTabs(), m.activeTab), m.renderBody(width), renderEventLog(width, m.events))
}

// Hint is the key help for the shell's footer.
func (m Model) Hint() string {
	if m.dialog != dialogNone {
		return "dialog open: [enter] confirm  [esc] cancel"
	}
	extra := ""
	switch m.activeTab {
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
	default:
		return screens.Overview(width, m.snapshot, m.hasSnapshot, m.lastGoodAt, time.Now())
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
		lines = append(lines, style.Dim.Render("  "+e))
	}
	for len(lines) < eventLogLines+1 {
		lines = append(lines, "")
	}

	return style.Panel.Width(width - 4).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}
