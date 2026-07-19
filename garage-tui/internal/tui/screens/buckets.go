package screens

import (
	"fmt"
	"strings"

	"garage-tui/internal/poller"
	"garage-tui/internal/tui/style"
)

// Buckets renders a read-only table of buckets. Create/delete actions are
// Phase 2 (PHASE_1_GARAGE_INSTALLER.md §8) — this screen is where they'll
// attach, not a placeholder to be replaced.
func Buckets(width int, snap poller.Snapshot, hasSnapshot bool) string {
	if !hasSnapshot {
		return style.Dim.Render("Connecting to cluster…")
	}
	if snap.ClusterErr != nil && snap.Buckets == nil {
		return style.Err.Render(fmt.Sprintf("✖ %v", snap.ClusterErr))
	}
	if len(snap.Buckets) == 0 {
		return style.Dim.Render("No buckets.")
	}

	var b strings.Builder
	b.WriteString(style.Title.Render(fmt.Sprintf("%-30s %-24s %s", "ALIAS", "ID", "CREATED")))
	b.WriteString("\n")
	for _, bucket := range snap.Buckets {
		id := bucket.ID
		if len(id) > 20 {
			id = id[:20] + "…"
		}
		b.WriteString(fmt.Sprintf("%-30s %-24s %s\n", bucket.DisplayName(), id, bucket.Created.Format("2006-01-02 15:04")))
	}

	return style.Panel.Width(width - 4).Render(strings.TrimRight(b.String(), "\n"))
}
