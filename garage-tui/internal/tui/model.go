// Package tui is the Bubble Tea root model for garage-tui. One tea.Model,
// full View() redraw every frame — no incremental diff state anywhere,
// which is deliberate (see PHASE_1_GARAGE_INSTALLER.md §4 and
// NEW_TUI_PLAN.md §3.3 on why that's the property that makes this reliable
// where the deno_tui-based screen wasn't).
package tui

import (
	"time"

	"garage-tui/internal/poller"
)

// maxEvents bounds the rolling event log so it can't grow unboundedly in a
// long-running session.
const maxEvents = 200

// tab identifies which screen is active. All four are read-only in Phase
// 1 (PHASE_1_GARAGE_INSTALLER.md §2) — mutating actions (create/delete
// bucket or key) attach to the buckets/keys screens in Phase 2 without
// needing new tabs.
type tab int

const (
	tabOverview tab = iota
	tabNodes
	tabBuckets
	tabKeys
)

var tabOrder = []tab{tabOverview, tabNodes, tabBuckets, tabKeys}

func (t tab) label() string {
	switch t {
	case tabOverview:
		return "OVERVIEW"
	case tabNodes:
		return "NODES"
	case tabBuckets:
		return "BUCKETS"
	case tabKeys:
		return "KEYS"
	default:
		return "?"
	}
}

// Model is the root Bubble Tea model. All fields are plain data — View()
// derives everything it renders from this struct and nothing else, so
// there's never a "the screen shows something the model doesn't have"
// situation to debug.
type Model struct {
	nodes    []poller.Node
	interval time.Duration

	activeTab tab

	snapshot    poller.Snapshot // always current: NodeResults/ClusterErr/FetchedAt are replaced every poll, but Status/Health/Buckets/Keys are only ever replaced by a poll that actually succeeded (see mergeSnapshot in update.go) — a total poll failure never blanks cluster-wide data that was previously known good.
	lastGoodAt  time.Time       // when Status/Health/Buckets/Keys were last refreshed successfully; distinct from snapshot.FetchedAt, which updates on every poll attempt regardless of success
	hasSnapshot bool            // false until the first poll completes; View() shows "connecting" instead of empty panels
	events      []string

	width, height int
	quitting      bool
}

// NewModel builds the initial Model. interval is the polling period
// (PHASE_1_GARAGE_INSTALLER.md's plan default is 5s).
func NewModel(nodes []poller.Node, interval time.Duration) Model {
	return Model{nodes: nodes, interval: interval}
}

func (m *Model) appendEvent(line string) {
	m.events = append(m.events, line)
	if len(m.events) > maxEvents {
		m.events = m.events[len(m.events)-maxEvents:]
	}
}
