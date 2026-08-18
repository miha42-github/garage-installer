package screens

import (
	"fmt"
	"strings"

	"garage-tui/internal/poller"
	"garage-tui/internal/tui/style"
)

// Buckets renders a table of buckets with a selection cursor. selected is
// clamped by the caller (see ClampSelection) — this function assumes
// 0 <= selected < len(snap.Buckets) whenever snap.Buckets is non-empty.
//
// [c]reate and [d]elete are wired in tui/update.go, not here — this
// package stayed the "plain render function of state" shape from Phase 1
// throughout Phase 2 too; screens never call garage.Client themselves
// (PHASE_2_GARAGE_INSTALLER.md §3 point 5).
func Buckets(width int, snap poller.Snapshot, hasSnapshot bool, selected int) string {
	if !hasSnapshot {
		return style.Dim.Render("Connecting to cluster…")
	}
	if snap.ClusterErr != nil && snap.Buckets == nil {
		return style.Err.Render(fmt.Sprintf("✖ %v", snap.ClusterErr))
	}
	if len(snap.Buckets) == 0 {
		return style.Dim.Render("No buckets.  [c] create")
	}

	// Bucket aliases are user-chosen and effectively unbounded in length
	// (unlike Garage's fixed-format key IDs on the Keys screen) — cap the
	// column instead of letting a long one push ID/CREATED out of
	// alignment. Found live: a 40-char alias wrapped the whole row.
	const aliasWidth = 30

	var b strings.Builder
	b.WriteString(style.Title.Render(fmt.Sprintf("   %-*s %-24s %s", aliasWidth, "ALIAS", "ID", "CREATED")))
	b.WriteString("\n")
	for i, bucket := range snap.Buckets {
		id := bucket.ID
		if len(id) > 20 {
			id = id[:20] + "…"
		}
		alias := bucket.DisplayName()
		if len(alias) > aliasWidth {
			alias = alias[:aliasWidth-1] + "…"
		}
		cursor := "  "
		line := fmt.Sprintf("%s %-*s %-24s %s", cursor, aliasWidth, alias, id, bucket.Created.Format("2006-01-02 15:04"))
		if i == selected {
			line = fmt.Sprintf("%s %-*s %-24s %s", "▸", aliasWidth, alias, id, bucket.Created.Format("2006-01-02 15:04"))
			line = style.Title.Render(line)
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(style.Dim.Render("[j/k] move  [c] create  [d] delete  [u] create bucket user"))

	return style.Panel.Width(width - 4).Render(strings.TrimRight(b.String(), "\n"))
}

// ClampSelection keeps selected in range for a list of length n — used
// whenever a new snapshot arrives (the list can shrink after a delete
// elsewhere, or on the very first poll when it starts at 0 for an
// initially-empty list).
func ClampSelection(selected, n int) int {
	if n == 0 {
		return 0
	}
	if selected < 0 {
		return 0
	}
	if selected >= n {
		return n - 1
	}
	return selected
}
