package screens

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"garage-tui/internal/garage"
	"garage-tui/internal/hoststats"
	"garage-tui/internal/poller"
	"garage-tui/internal/tui/meters"
	"garage-tui/internal/tui/style"
)

// Nodes renders one detail card per configured node: SSH reachability
// (from NodeResults, always current even when the cluster-wide query
// failed), plus Garage's own view of that node (zone, capacity, storage
// used, last-seen) when available.
func Nodes(width int, snap poller.Snapshot, hasSnapshot bool) string {
	if !hasSnapshot {
		return style.Dim.Render("Connecting to cluster…")
	}

	byHostname := map[string]garage.NodeStatus{}
	if snap.Status != nil {
		for _, n := range snap.Status.Nodes {
			byHostname[n.Hostname] = n
		}
	}

	// Installs before the compose file set hostname: report the
	// container ID as Garage's hostname. A one-node cluster can still be
	// paired unambiguously.
	single := snap.Status != nil && len(snap.Status.Nodes) == 1 && len(snap.NodeResults) == 1

	var cards []string
	for _, r := range snap.NodeResults {
		gs, ok := byHostname[r.Alias]
		if !ok && single {
			gs = snap.Status.Nodes[0]
		}
		cards = append(cards, renderNodeCard(width, r, gs, r.Err == nil))
	}

	return strings.Join(cards, "\n")
}

func renderNodeCard(width int, r poller.NodeResult, gs garage.NodeStatus, sshOK bool) string {
	var b strings.Builder

	b.WriteString(style.Status(sshOK).Render(reachabilityTag(sshOK)))
	b.WriteString(" ")
	b.WriteString(style.Title.Render(r.Alias))

	if !sshOK {
		b.WriteString("\n")
		b.WriteString(style.Err.Render(fmt.Sprintf("  unreachable: %s", TruncateErr(r.Err, 100))))
		return style.Panel.Width(width - 4).Render(b.String())
	}

	if gs.Hostname == "" {
		b.WriteString("\n")
		b.WriteString(style.Dim.Render("  ssh ok, no garage status yet"))
		for _, l := range hostLines(r) {
			b.WriteString("\n" + ansi.Truncate(l, width-8, "…"))
		}
		return style.Panel.Width(width - 4).Render(b.String())
	}

	b.WriteString("  ")
	b.WriteString(style.Status(gs.IsUp).Render(map[bool]string{true: "GARAGE UP", false: "GARAGE DOWN"}[gs.IsUp]))
	b.WriteString("\n")
	b.WriteString(style.Dim.Render(fmt.Sprintf("  zone: %-8s version: %-10s addr: %s", gs.Role.Zone, gs.GarageVersion, gs.Addr)))
	b.WriteString("\n")
	b.WriteString(style.Dim.Render(fmt.Sprintf("  data:     %s / %s (%.1f%% used)",
		humanBytes(gs.DataPartition.Total-gs.DataPartition.Available), humanBytes(gs.DataPartition.Total), gs.DataPartition.UsedFraction()*100)))
	b.WriteString("\n")
	b.WriteString(style.Dim.Render(fmt.Sprintf("  metadata: %s / %s (%.1f%% used)",
		humanBytes(gs.MetadataPartition.Total-gs.MetadataPartition.Available), humanBytes(gs.MetadataPartition.Total), gs.MetadataPartition.UsedFraction()*100)))
	if gs.LastSeenSecsAgo != nil {
		b.WriteString("\n")
		b.WriteString(style.Dim.Render(fmt.Sprintf("  last seen by cluster: %ds ago", *gs.LastSeenSecsAgo)))
	}
	for _, l := range hostLines(r) {
		b.WriteString("\n" + ansi.Truncate(l, width-8, "…"))
	}

	return style.Panel.Width(width - 4).Render(b.String())
}

// hostLines are the card's host figures, each labelled with where they
// come from (PHASE_4 M6): "host" on Linux; "Mac" and "VM" on a Colima
// node, whose Garage container runs inside the VM; then the container.
func hostLines(r poller.NodeResult) []string {
	h := r.Host
	if h == nil {
		if r.HostErr != nil {
			return []string{style.Dim.Render("  host:      unavailable: " + TruncateErr(r.HostErr, 80))}
		}
		return nil
	}
	label := "host"
	if h.Platform == "darwin" {
		label = "Mac"
	}
	lines := []string{hostLine(label, h)}
	if h.Platform == "darwin" {
		switch {
		case h.VM != nil:
			lines = append(lines, hostLine("VM", h.VM))
		case h.VMError != "":
			lines = append(lines, style.Dim.Render("  VM:        unavailable: "+truncate(h.VMError, 80)))
		}
	}
	if c := h.Container; c != nil {
		cpu := "–"
		if c.CPUPercent != nil {
			cpu = fmt.Sprintf("%.1f%%", *c.CPUPercent)
		}
		mem := meters.Bytes(float64(c.MemBytes))
		if c.MemLimit > 0 {
			mem = meters.UsedOf(float64(c.MemBytes), float64(c.MemLimit))
		}
		lines = append(lines, style.Dim.Render(fmt.Sprintf("  container: CPU %s of one core · MEM %s", cpu, mem)))
	}
	return lines
}

func hostLine(label string, h *hoststats.Stats) string {
	cpu := "–"
	if h.CPUPercent != nil {
		cpu = fmt.Sprintf("%.1f%%", *h.CPUPercent)
	}
	s := fmt.Sprintf("  %-10s CPU %s of %d · MEM %s · load %.2f · net ↓%s ↑%s",
		label+":", cpu, h.CPUs, meters.UsedOf(float64(h.MemUsed), float64(h.MemTotal)), h.Load[0],
		meters.Rate(h.NetRxBps), meters.Rate(h.NetTxBps))
	if h.DiskDevice != "" {
		s += fmt.Sprintf(" · %s r %s w %s", h.DiskDevice, meters.Rate(h.DiskReadB), meters.Rate(h.DiskWriteB))
		if h.DiskBusy != nil {
			s += fmt.Sprintf(" busy %.0f%%", *h.DiskBusy)
		}
	}
	return style.Dim.Render(s)
}

// humanBytes formats a byte count as a short human-readable string.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
