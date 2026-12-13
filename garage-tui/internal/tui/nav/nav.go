// Package nav holds the messages sections of the garage-tui shell use to
// talk to the shell (internal/tui/shell). Sections never quit the program
// themselves; they ask the shell to take focus back.
package nav

// BackMsg asks the shell to return focus to its menu.
type BackMsg struct{}

// InstalledMsg reports that a new cluster was installed and saved, so the
// shell can refresh its cluster list and select it.
type InstalledMsg struct {
	Cluster string
	// TLS asks the shell to turn HTTPS on for it next.
	TLS bool
}

// UninstalledMsg reports that a cluster's config file was moved aside.
type UninstalledMsg struct{ Cluster string }

// ChangedMsg reports that a cluster file may have changed (or that one was
// added), so the shell should reload it. Cluster may be empty.
type ChangedMsg struct{ Cluster string }

// Back is a tea.Cmd-compatible function returning BackMsg.
func Back() any { return BackMsg{} }
