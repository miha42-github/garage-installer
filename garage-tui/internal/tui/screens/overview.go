// Package screens renders each tab's content as a plain string, given the
// current data — no widget state of its own, no incremental redraw. Every
// call is a fresh render from whatever poller.Snapshot it's handed
// (docs/plans/PHASE_1_GARAGE_INSTALLER.md §4). Phase 1 has one screen (Overview);
// nodes/buckets/keys screens follow the same shape in Phase 1's milestone
// M4.
package screens

import (
	"fmt"
	"strings"
	"time"

	"garage-tui/internal/poller"
	"garage-tui/internal/tui/style"
)

// Overview renders the cluster-wide status panel: health/quorum, per-node
// reachability, bucket/key counts, and staleness/error banners.
func Overview(width int, snap poller.Snapshot, hasSnapshot bool, lastGoodAt time.Time, now time.Time) string {
	if !hasSnapshot {
		return style.Dim.Render("Connecting to cluster…")
	}

	var b strings.Builder

	writeHealthLine(&b, snap)
	b.WriteString("\n")
	writeNodeReachability(&b, snap)
	b.WriteString("\n")
	writeCounts(&b, snap)

	if snap.ClusterErr != nil {
		b.WriteString("\n\n")
		b.WriteString(style.Err.Render(fmt.Sprintf("✖ %v", snap.ClusterErr)))
		if !lastGoodAt.IsZero() {
			b.WriteString("\n")
			b.WriteString(style.Dim.Render(fmt.Sprintf("  showing data as of %s (%s ago)", lastGoodAt.Format("15:04:05"), relativeDuration(now.Sub(lastGoodAt)))))
		}
	}

	return style.Panel.Width(width - 4).Render(b.String())
}

func writeHealthLine(b *strings.Builder, snap poller.Snapshot) {
	if snap.Health == nil {
		b.WriteString(style.Dim.Render("CLUSTER HEALTH: unknown (no data yet)"))
		return
	}

	healthy := snap.Health.Status == "healthy"
	b.WriteString(style.Title.Render("CLUSTER HEALTH  "))
	b.WriteString(style.Status(healthy).Render(strings.ToUpper(snap.Health.Status)))
	b.WriteString(style.Dim.Render(fmt.Sprintf(
		"   nodes %d/%d connected   partitions %d/%d at quorum",
		snap.Health.ConnectedNodes, snap.Health.KnownNodes,
		snap.Health.PartitionsQuorum, snap.Health.Partitions,
	)))
}

func writeNodeReachability(b *strings.Builder, snap poller.Snapshot) {
	b.WriteString(style.Title.Render("NODES"))
	b.WriteString("\n")

	statusByHostname := map[string]bool{}
	if snap.Status != nil {
		for _, n := range snap.Status.Nodes {
			statusByHostname[n.Hostname] = n.IsUp
		}
	}

	for _, r := range snap.NodeResults {
		sshOK := r.Err == nil
		b.WriteString("  ")
		b.WriteString(style.Status(sshOK).Render(reachabilityTag(sshOK)))
		b.WriteString(fmt.Sprintf(" %-12s", r.Alias))
		switch {
		case !sshOK:
			b.WriteString(style.Err.Render(fmt.Sprintf("  %s", TruncateErr(r.Err, 70))))
		case snap.Status != nil:
			if isUp, ok := statusByHostname[r.Alias]; ok {
				b.WriteString(style.Dim.Render("  garage: "))
				b.WriteString(style.Status(isUp).Render(map[bool]string{true: "up", false: "down"}[isUp]))
			}
		}
		b.WriteString("\n")
	}
}

// TruncateErr renders err as a single line capped at max characters. Real
// SSH/docker errors here can be long, multi-clause, and occasionally
// contain the remote command's stderr verbatim (see
// docs/plans/PHASE_1_GARAGE_INSTALLER.md's live degrade test, which hit exactly
// this: a "container ... is not running" message from the Docker daemon
// wrapped across several lines and pushed the rest of the panel around).
// Truncating the string itself — rather than relying on the panel's width
// wrapping — guarantees a single line regardless of terminal width.
func TruncateErr(err error, max int) string {
	const ellipsis = "…"
	s := strings.Join(strings.Fields(err.Error()), " ") // collapse embedded newlines/repeated whitespace
	if len(s) <= max {
		return s
	}
	cut := max - len(ellipsis)
	if cut < 0 {
		cut = 0
	}
	return s[:cut] + ellipsis
}

func reachabilityTag(ok bool) string {
	if ok {
		return "●"
	}
	return "✖"
}

func writeCounts(b *strings.Builder, snap poller.Snapshot) {
	b.WriteString(style.Dim.Render(fmt.Sprintf("buckets: %d   keys: %d", len(snap.Buckets), len(snap.Keys))))
}

// relativeDuration formats d as a short "Ns"/"Nm"/"Nh" string for
// staleness banners.
func relativeDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
}
