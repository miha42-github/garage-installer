package screens

import (
	"fmt"
	"strings"

	"garage-tui/internal/poller"
	"garage-tui/internal/tui/style"
)

// Keys renders a table of access keys with a selection cursor. selected
// is clamped by the caller (see ClampSelection) — assumes
// 0 <= selected < len(snap.Keys) whenever snap.Keys is non-empty.
//
// [c]reate and [d]elete are wired in tui/update.go — same "screens never
// call garage.Client" rule as Buckets (PHASE_2_GARAGE_INSTALLER.md §3
// point 5).
func Keys(width int, snap poller.Snapshot, hasSnapshot bool, selected int) string {
	if !hasSnapshot {
		return style.Dim.Render("Connecting to cluster…")
	}
	if snap.ClusterErr != nil && snap.Keys == nil {
		return style.Err.Render(fmt.Sprintf("✖ %v", snap.ClusterErr))
	}
	if len(snap.Keys) == 0 {
		return style.Dim.Render("No keys.  [c] create")
	}

	// Key names are user-chosen and effectively unbounded (unlike
	// Garage's fixed-format "GK"+24-hex-char IDs) — capped for the same
	// reason the Buckets screen's alias column is: a long one would push
	// ID/CREATED/EXPIRES out of alignment (found live during the
	// Buckets screen's M3 verification; applied here up front instead of
	// waiting to hit it again).
	const nameWidth = 26

	var b strings.Builder
	b.WriteString(style.Title.Render(fmt.Sprintf("   %-*s %-27s %-18s %s", nameWidth, "NAME", "ID", "CREATED", "EXPIRES")))
	b.WriteString("\n")
	for i, k := range snap.Keys {
		expiry := "never"
		if k.Expiration != nil {
			expiry = k.Expiration.Format("2006-01-02 15:04")
			if k.Expired {
				expiry = style.Err.Render(expiry + " (expired)")
			}
		}
		name := k.Name
		if len(name) > nameWidth {
			name = name[:nameWidth-1] + "…"
		}
		cursor := "  "
		line := fmt.Sprintf("%s %-*s %-27s %-18s %s", cursor, nameWidth, name, k.ID, k.Created.Format("2006-01-02 15:04"), expiry)
		if i == selected {
			line = style.Title.Render(fmt.Sprintf("%s %-*s %-27s %-18s %s", "▸", nameWidth, name, k.ID, k.Created.Format("2006-01-02 15:04"), expiry))
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(style.Dim.Render("[j/k] move  [c] create  [d] delete  [g] grant  [r] revoke"))

	return style.Panel.Width(width - 4).Render(strings.TrimRight(b.String(), "\n"))
}
