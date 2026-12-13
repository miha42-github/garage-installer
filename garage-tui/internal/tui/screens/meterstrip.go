package screens

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"garage-tui/internal/poller"
	"garage-tui/internal/tui/meters"
	"garage-tui/internal/tui/style"
)

// MeterStrip is the htop-style header of the Monitor tabs
// (docs/plans/PHASE_4_GARAGE_INSTALLER.md §4.1): one row of meters per node, then a
// cluster summary line. It renders width cells wide, no border.
func MeterStrip(width int, snap poller.Snapshot) string {
	nameW := 4
	for _, r := range snap.NodeResults {
		nameW = max(nameW, min(len(r.Alias), 16))
	}
	var rows []string
	for _, r := range snap.NodeResults {
		rows = append(rows, nodeMeterRow(width, nameW, r, snap))
	}
	rows = append(rows, style.Dim.Render(strings.Repeat("─", max(width, 0))))
	rows = append(rows, clusterLine(width, snap))
	return strings.Join(rows, "\n")
}

func nodeMeterRow(width, nameW int, r poller.NodeResult, snap poller.Snapshot) string {
	name := style.Title.Render(fmt.Sprintf("%-*s", nameW, truncate(r.Alias, nameW))) + "  "
	if r.Err != nil {
		return fitLine(width, name+style.Err.Render("✖ SSH unreachable")+style.Dim.Render(" ("+rootCause(r.Err)+")")+garageView(r.Alias, snap))
	}
	h := r.Host
	if h == nil {
		why := "host stats: waiting for the first reading"
		if r.HostErr != nil {
			why = "host stats unavailable: " + TruncateErr(r.HostErr, 60)
		}
		return fitLine(width, name+style.Dim.Render(why))
	}

	tail := fmt.Sprintf("  ↓%-5s ↑%-5s up %-6s", meters.Rate(h.NetRxBps), meters.Rate(h.NetTxBps), meters.Duration(h.UptimeSeconds))
	if width < nameW+2+4+3*15+lipgloss.Width(tail) { // too narrow: drop network and uptime
		tail = ""
	}
	barsW := width - (nameW + 2) - lipgloss.Width(tail) - 4 // two gaps of 2
	bw := barsW / 3

	cpuFrac, cpuText := -1.0, ""
	if h.CPUPercent != nil {
		cpuFrac, cpuText = *h.CPUPercent/100, fmt.Sprintf("%.1f%%", *h.CPUPercent)
	}
	memFrac := -1.0
	if h.MemTotal > 0 {
		memFrac = float64(h.MemUsed) / float64(h.MemTotal)
	}
	memText := meters.UsedOf(float64(h.MemUsed), float64(h.MemTotal))
	dataFrac, dataText := dataUsage(r)

	line := name +
		meters.Bar("CPU", cpuFrac, cpuText, bw) + "  " +
		meters.Bar("MEM", memFrac, memText, bw) + "  " +
		meters.Bar("DATA", dataFrac, dataText, barsW-2*bw) +
		style.Dim.Render(tail)
	return fitLine(width, line)
}

// dataUsage prefers Garage's own data-volume metric, falling back to
// nothing (the NODES cards still show the admin API's partition view).
func dataUsage(r poller.NodeResult) (float64, string) {
	if r.Metrics == nil {
		return -1, ""
	}
	for _, v := range r.Metrics.Disk {
		if v.Name == "data" && v.TotalBytes > 0 {
			used := v.TotalBytes - v.AvailBytes
			return used / v.TotalBytes, meters.UsedOf(used, v.TotalBytes)
		}
	}
	return -1, ""
}

// garageView says how the rest of the cluster sees a node we can't SSH
// to, from a reachable node's metrics (PHASE_4 §10 finding 6).
func garageView(alias string, snap poller.Snapshot) string {
	if snap.Status == nil {
		return ""
	}
	id := ""
	for _, n := range snap.Status.Nodes {
		if n.Hostname == alias {
			id = n.ID
		}
	}
	// /metrics labels nodes with the first 16 hex digits of the full ID
	// the admin API returns.
	if id == "" {
		return ""
	}
	for _, other := range snap.NodeResults {
		if other.Metrics == nil {
			continue
		}
		for _, ln := range other.Metrics.LayoutNodes {
			if ln.ID == "" || !strings.HasPrefix(id, ln.ID) {
				continue
			}
			via := style.Dim.Render(" (via " + other.Alias + ")")
			if ln.Connected {
				return style.Dim.Render(" · Garage: ") + style.OK.Render("● connected") + via
			}
			return style.Dim.Render(" · Garage: ") + style.Err.Render("✖ disconnected "+meters.Duration(ln.DisconnectedSeconds)) + via
		}
	}
	return ""
}

func clusterLine(width int, snap poller.Snapshot) string {
	var parts []string
	if h := snap.Health; h != nil {
		ok := h.Status == "healthy"
		mark := style.Status(ok).Render("● " + h.Status)
		if !ok {
			mark = style.Warn.Render("▲ " + h.Status)
		}
		parts = append(parts, style.Dim.Render("HEALTH ")+mark)
		parts = append(parts, style.Dim.Render(fmt.Sprintf("QUORUM %d/%d", h.PartitionsQuorum, h.Partitions)))
	} else {
		parts = append(parts, style.Dim.Render("HEALTH –"))
	}

	var queue, errored float64
	var version string
	var rf *float64
	seen := false
	for _, r := range snap.NodeResults {
		m := r.Metrics
		if m == nil {
			continue
		}
		seen = true
		if m.Blocks.ResyncQueue != nil {
			queue = max(queue, *m.Blocks.ResyncQueue)
		}
		if m.Blocks.ResyncErrored != nil {
			errored += *m.Blocks.ResyncErrored
		}
		if version == "" {
			version, rf = m.Version, m.ReplicationFactor
		}
	}
	if seen {
		resync := fmt.Sprintf("RESYNC %.0f queued · %.0f failed", queue, errored)
		switch {
		case errored > 0:
			parts = append(parts, style.Err.Render(resync))
		case queue > 0:
			parts = append(parts, style.Warn.Render(resync))
		default:
			parts = append(parts, style.Dim.Render(resync))
		}
		g := "GARAGE " + version
		if rf != nil {
			g += fmt.Sprintf(" · rf %.0f", *rf)
		}
		parts = append(parts, style.Dim.Render(g))
	} else {
		parts = append(parts, style.Dim.Render("metrics: "+metricsWhy(snap)))
	}
	return fitLine(width, strings.Join(parts, "   "))
}

func metricsWhy(snap poller.Snapshot) string {
	for _, r := range snap.NodeResults {
		if r.MetricsErr != nil {
			return TruncateErr(r.MetricsErr, 70)
		}
	}
	return "waiting for the first scrape"
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// fitLine cuts (never wraps) a styled line to width cells, then pads it.
func fitLine(width int, s string) string {
	if lipgloss.Width(s) > width {
		s = ansi.Truncate(s, width, "…")
	}
	if pad := width - lipgloss.Width(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// rootCause keeps the last part of a wrapped error ("…: dial tcp
// 192.0.2.48:22: i/o timeout" → "i/o timeout"), which is what fits in
// a meter row and says what went wrong.
func rootCause(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && i+2 < len(s) {
		s = s[i+2:]
	}
	return truncate(s, 40)
}
