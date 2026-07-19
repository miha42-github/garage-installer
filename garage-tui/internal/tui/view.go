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
	tabBar := renderTabBar(width, m.activeTab)
	body := m.renderActiveTab(width)
	eventLog := renderEventLog(width, m.events)
	footer := style.Footer.Width(width).Render(fmt.Sprintf(" [q] quit  [tab] switch  [1-4] jump · refresh every %s ", m.interval))

	content := lipgloss.JoinVertical(lipgloss.Left, header, tabBar, body, eventLog, footer)

	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

func (m Model) renderActiveTab(width int) string {
	switch m.activeTab {
	case tabNodes:
		return screens.Nodes(width, m.snapshot, m.hasSnapshot)
	case tabBuckets:
		return screens.Buckets(width, m.snapshot, m.hasSnapshot)
	case tabKeys:
		return screens.Keys(width, m.snapshot, m.hasSnapshot)
	default:
		return screens.Overview(width, m.snapshot, m.hasSnapshot, m.lastGoodAt, time.Now())
	}
}

func renderTabBar(width int, active tab) string {
	var rendered []string
	for i, t := range tabOrder {
		label := fmt.Sprintf(" %d %s ", i+1, t.label())
		if t == active {
			rendered = append(rendered, style.Title.Render("["+label+"]"))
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
