package screens

import (
	"fmt"
	"strings"

	"garage-tui/internal/poller"
	"garage-tui/internal/tui/style"
)

// Keys renders a read-only table of access keys. Create/delete/permission
// actions are Phase 2 (PHASE_1_GARAGE_INSTALLER.md §8).
func Keys(width int, snap poller.Snapshot, hasSnapshot bool) string {
	if !hasSnapshot {
		return style.Dim.Render("Connecting to cluster…")
	}
	if snap.ClusterErr != nil && snap.Keys == nil {
		return style.Err.Render(fmt.Sprintf("✖ %v", snap.ClusterErr))
	}
	if len(snap.Keys) == 0 {
		return style.Dim.Render("No keys.")
	}

	// Garage key IDs ("GK" + 24 hex chars, 26 chars total) are meant to be
	// copy-pasted, so — unlike bucket IDs on the Buckets screen — this
	// column is sized to fit one in full rather than truncating it.
	var b strings.Builder
	b.WriteString(style.Title.Render(fmt.Sprintf("%-28s %-27s %-18s %s", "NAME", "ID", "CREATED", "EXPIRES")))
	b.WriteString("\n")
	for _, k := range snap.Keys {
		expiry := "never"
		if k.Expiration != nil {
			expiry = k.Expiration.Format("2006-01-02 15:04")
			if k.Expired {
				expiry = style.Err.Render(expiry + " (expired)")
			}
		}
		b.WriteString(fmt.Sprintf("%-28s %-27s %-18s %s\n", k.Name, k.ID, k.Created.Format("2006-01-02 15:04"), expiry))
	}

	return style.Panel.Width(width - 4).Render(strings.TrimRight(b.String(), "\n"))
}
