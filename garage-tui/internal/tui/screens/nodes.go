package screens

import (
	"fmt"
	"strings"

	"garage-tui/internal/garage"
	"garage-tui/internal/poller"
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

	var cards []string
	for _, r := range snap.NodeResults {
		cards = append(cards, renderNodeCard(width, r, byHostname[r.Alias], r.Err == nil))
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
		b.WriteString(style.Err.Render(fmt.Sprintf("  unreachable: %s", truncateErr(r.Err, 100))))
		return style.Panel.Width(width - 4).Render(b.String())
	}

	if gs.Hostname == "" {
		b.WriteString("\n")
		b.WriteString(style.Dim.Render("  ssh ok, no garage status yet"))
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

	return style.Panel.Width(width - 4).Render(b.String())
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
