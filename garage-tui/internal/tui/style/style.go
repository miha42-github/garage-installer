// Package style holds shared lipgloss style definitions, in one place
// (docs/plans/PHASE_1_GARAGE_INSTALLER.md §3) so both the root tui package and
// tui/screens render with the same palette without an import cycle
// between them (screens can't import tui; both import style instead).
package style

import (
	"strings"

	lipgloss "charm.land/lipgloss/v2"
)

// Palette: Mediumroast's company-dns.mediumroast.io theme, taken from the
// CSS variables in its /static/styles.css (2026-12-07) so the TUI and the
// web app look like one product.
var (
	BgPrimary   = lipgloss.Color("#0F0D0E") // --color-bg-primary
	BgSecondary = lipgloss.Color("#1a1718") // --color-bg-secondary
	BgTertiary  = lipgloss.Color("#3c3b3b") // --color-bg-tertiary (panel borders)
	Copper      = lipgloss.Color("#ca703f") // --color-text-primary
	Muted       = lipgloss.Color("#685f58") // --color-text-secondary, --border-color
	Rust        = lipgloss.Color("#924e29") // --color-text-accent (h1/h2)
	Blue        = lipgloss.Color("#1696c8") // --color-link-primary
	BlueLight   = lipgloss.Color("#41a6ce") // --color-link-visited
	Body        = lipgloss.Color("#c7c1bb") // light body text used for labels
	Green       = lipgloss.Color("#6fbf6f")
	Yellow      = lipgloss.Color("#f0c674")
	Red         = lipgloss.Color("#e07a5f")

	Header = lipgloss.NewStyle().
		Background(BgSecondary).
		Foreground(Copper).
		Bold(true).
		Padding(0, 1)

	Footer = lipgloss.NewStyle().
		Background(BgSecondary).
		Foreground(Muted).
		Padding(0, 1)

	Panel = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(BgTertiary).
		Padding(0, 1)

	// FocusPanel is a Panel that currently has keyboard focus.
	FocusPanel = Panel.BorderForeground(Muted)

	Title   = lipgloss.NewStyle().Foreground(Copper).Bold(true)
	Heading = lipgloss.NewStyle().Foreground(Rust).Bold(true)
	Text    = lipgloss.NewStyle().Foreground(Body)
	Dim     = lipgloss.NewStyle().Foreground(Muted)
	Link    = lipgloss.NewStyle().Foreground(Blue)
	Active  = lipgloss.NewStyle().Foreground(Blue).Bold(true)
	OK      = lipgloss.NewStyle().Foreground(Green).Bold(true)
	Warn    = lipgloss.NewStyle().Foreground(Yellow).Bold(true)
	Err     = lipgloss.NewStyle().Foreground(Red).Bold(true)

	// Selected is the highlighted row in a list: a background bar rather
	// than a ▸ marker, which reads as "expand" in a table.
	Selected = lipgloss.NewStyle().Background(BgTertiary).Foreground(Copper).Bold(true)
)

// SelectRow renders line as the selected row, padded to width so the
// highlight bar spans the whole panel.
func SelectRow(line string, width int) string {
	if w := lipgloss.Width(line); w < width {
		line += strings.Repeat(" ", width-w)
	}
	return Selected.Render(line)
}

// Status picks OK/Err styling by boolean — used everywhere a
// reachability/health flag needs a color.
func Status(ok bool) lipgloss.Style {
	if ok {
		return OK
	}
	return Err
}
