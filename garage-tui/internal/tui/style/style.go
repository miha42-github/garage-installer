// Package style holds shared lipgloss style definitions, in one place
// (PHASE_1_GARAGE_INSTALLER.md §3) so both the root tui package and
// tui/screens render with the same palette without an import cycle
// between them (screens can't import tui; both import style instead).
package style

import lipgloss "charm.land/lipgloss/v2"

// Palette loosely follows the old deno_tui screen's amber-on-black look
// (src/tui/colors.ts) for visual continuity — a styling choice, not an
// architectural one, easy to change independently of everything else.
var (
	Amber      = lipgloss.Color("#c8a228")
	AmberMuted = lipgloss.Color("#7a6a10")
	AmberFaint = lipgloss.Color("#5a5000")
	Green      = lipgloss.Color("#4ecb6e")
	Red        = lipgloss.Color("#cb4e4e")

	Header = lipgloss.NewStyle().
		Background(lipgloss.Color("#111100")).
		Foreground(Amber).
		Bold(true).
		Padding(0, 1)

	Footer = lipgloss.NewStyle().
		Background(lipgloss.Color("#111100")).
		Foreground(AmberFaint).
		Padding(0, 1)

	Panel = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(AmberFaint).
		Padding(0, 1)

	Title = lipgloss.NewStyle().Foreground(Amber).Bold(true)
	Dim   = lipgloss.NewStyle().Foreground(AmberMuted)
	OK    = lipgloss.NewStyle().Foreground(Green).Bold(true)
	Err   = lipgloss.NewStyle().Foreground(Red).Bold(true)
)

// Status picks OK/Err styling by boolean — used everywhere a
// reachability/health flag needs a color.
func Status(ok bool) lipgloss.Style {
	if ok {
		return OK
	}
	return Err
}
