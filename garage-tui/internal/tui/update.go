package tui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/poller"
)

// snapshotMsg carries a completed poll result. There is no separate
// "error" message type: poller.Snapshot already carries per-node and
// cluster-wide errors as data (see poller.go), so a failed poll is just a
// Snapshot whose error fields are set — Update never has to choose between
// "replace the model" and "the model is now an error," which is exactly
// what keeps a failed poll from ever blanking the screen.
type snapshotMsg poller.Snapshot

// tickMsg fires the next poll. Polling is poll -> wait interval -> poll
// (not a fixed-rate ticker running independently of fetch time) so a slow
// or hanging node can never cause overlapping poll cycles to pile up.
type tickMsg time.Time

func (m Model) Init() tea.Cmd {
	return m.pollCmd()
}

func (m Model) pollCmd() tea.Cmd {
	nodes := m.nodes
	return func() tea.Msg {
		snap := poller.Fetch(context.Background(), nodes)
		return snapshotMsg(snap)
	}
}

func (m Model) tickCmd() tea.Cmd {
	return tea.Tick(m.interval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			m.quitting = true
			return m, tea.Quit
		case "1":
			m.activeTab = tabOverview
		case "2":
			m.activeTab = tabNodes
		case "3":
			m.activeTab = tabBuckets
		case "4":
			m.activeTab = tabKeys
		case "tab":
			m.activeTab = tabOrder[(int(m.activeTab)+1)%len(tabOrder)]
		case "shift+tab":
			m.activeTab = tabOrder[(int(m.activeTab)-1+len(tabOrder))%len(tabOrder)]
		}
		return m, nil

	case snapshotMsg:
		snap := poller.Snapshot(msg)
		m.snapshot = mergeSnapshot(m.snapshot, snap)
		if snap.ClusterErr == nil {
			m.lastGoodAt = snap.FetchedAt
		}
		m.hasSnapshot = true
		m.appendEvent(summarizeSnapshot(snap))
		return m, m.tickCmd()

	case tickMsg:
		return m, m.pollCmd()
	}

	return m, nil
}

// mergeSnapshot folds a newly-completed poll into the previous one:
// per-node reachability and the poll timestamp are always current, but
// cluster-wide fields (Status/Health/Buckets/Keys) only get replaced when
// the new poll actually succeeded — a total-failure poll keeps whatever
// cluster-wide data was last known good instead of wiping it to nil. This
// is the concrete mechanism behind PHASE_1_GARAGE_INSTALLER.md §4's "never
// blank the screen" rule.
func mergeSnapshot(old, next poller.Snapshot) poller.Snapshot {
	merged := next // NodeResults, ClusterErr, FetchedAt always come from the latest poll
	if next.ClusterErr != nil {
		merged.Status = old.Status
		merged.Health = old.Health
		merged.Buckets = old.Buckets
		merged.Keys = old.Keys
	}
	return merged
}

// summarizeSnapshot produces one event-log line per poll cycle.
func summarizeSnapshot(snap poller.Snapshot) string {
	ts := snap.FetchedAt.Format("15:04:05")
	if snap.ClusterErr != nil {
		return fmt.Sprintf("[%s] poll failed: %v", ts, snap.ClusterErr)
	}

	var down []string
	for _, r := range snap.NodeResults {
		if r.Err != nil {
			down = append(down, r.Alias)
		}
	}
	if len(down) > 0 {
		return fmt.Sprintf("[%s] poll ok, unreachable: %v", ts, down)
	}
	return fmt.Sprintf("[%s] poll ok, all nodes reachable", ts)
}
