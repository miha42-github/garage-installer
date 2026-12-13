// Package meters draws htop-style meters (docs/plans/PHASE_4_GARAGE_INSTALLER.md §4.1):
// a bar whose fill colour follows the value (green, yellow over 70 %,
// red over 90 %) with the reading right-aligned inside it, like
// htop's CPU[|||||     23.0%]. Unknown values draw an empty bar with "–",
// never a zero.
package meters

import (
	"fmt"
	"math"
	"strings"

	"charm.land/lipgloss/v2"

	"garage-tui/internal/tui/style"
)

// Level picks the colour for a fraction 0..1.
func Level(frac float64) lipgloss.Style {
	switch {
	case frac >= 0.9:
		return style.Err
	case frac >= 0.7:
		return style.Warn
	default:
		return style.OK
	}
}

// Bar renders label[fill   text] in exactly width cells. frac < 0 or
// NaN means unknown. width includes the label and brackets.
func Bar(label string, frac float64, text string, width int) string {
	inner := width - len([]rune(label)) - 2
	if inner < 1 {
		return strings.Repeat(" ", max(width, 0))
	}
	known := frac >= 0 && !math.IsNaN(frac)
	if !known {
		text = "–"
	}
	if frac > 1 {
		frac = 1
	}
	tr := []rune(text)
	if len(tr) > inner {
		tr = tr[len(tr)-inner:]
	}
	fill := 0
	if known {
		fill = int(math.Round(frac * float64(inner)))
		if fill == 0 && frac > 0 {
			fill = 1 // anything above zero shows
		}
	}
	textAt := inner - len(tr)
	var b strings.Builder
	b.WriteString(style.Text.Render(label) + style.Dim.Render("["))
	lvl := Level(frac)
	for i := 0; i < inner; {
		if i >= textAt {
			b.WriteString(style.Text.Render(string(tr)))
			break
		}
		// Runs of the same kind render as one styled span.
		j := i
		if i < fill {
			for j < inner && j < fill && j < textAt {
				j++
			}
			b.WriteString(lvl.Render(strings.Repeat("|", j-i)))
		} else {
			for j < inner && j < textAt {
				j++
			}
			b.WriteString(strings.Repeat(" ", j-i))
		}
		i = j
	}
	b.WriteString(style.Dim.Render("]"))
	return b.String()
}

// Bytes formats a byte count compactly: 512B, 4.7K, 1.2M, 756G, 2.0T.
func Bytes(n float64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%.0fB", n)
	}
	exp := 0
	for n >= unit && exp < 5 {
		n /= unit
		exp++
	}
	suffix := string("KMGTP"[exp-1])
	if n >= 100 {
		return fmt.Sprintf("%.0f%s", n, suffix)
	}
	return fmt.Sprintf("%.1f%s", n, suffix)
}

// UsedOf formats "used/total" with one unit, htop style: 4.7/756G.
func UsedOf(used, total float64) string {
	t := Bytes(total)
	unit := t[len(t)-1:]
	div := 1.0
	switch unit {
	case "K":
		div = 1 << 10
	case "M":
		div = 1 << 20
	case "G":
		div = 1 << 30
	case "T":
		div = 1 << 40
	case "P":
		div = 1 << 50
	}
	u := used / div
	if u >= 100 {
		return fmt.Sprintf("%.0f/%s", u, t)
	}
	return fmt.Sprintf("%.1f/%s", u, t)
}

// Rate formats bytes per second without the "/s": 1.2M, 340K, 0B.
func Rate(p *float64) string {
	if p == nil {
		return "–"
	}
	return Bytes(*p)
}

// Duration formats an uptime or age compactly: 41d, 1d21h, 3h05m, 4m12s.
func Duration(seconds float64) string {
	s := int64(seconds)
	switch {
	case s >= 7*86400:
		return fmt.Sprintf("%dd", s/86400)
	case s >= 86400:
		return fmt.Sprintf("%dd%02dh", s/86400, s%86400/3600)
	case s >= 3600:
		return fmt.Sprintf("%dh%02dm", s/3600, s%3600/60)
	case s >= 60:
		return fmt.Sprintf("%dm%02ds", s/60, s%60)
	}
	return fmt.Sprintf("%ds", s)
}
