// Package tui is the Bubble Tea root model for garage-tui. One tea.Model,
// full View() redraw every frame — no incremental diff state anywhere,
// which is deliberate (see docs/plans/PHASE_1_GARAGE_INSTALLER.md §4 and
// docs/plans/archive/NEW_TUI_PLAN.md §3.3 on why that's the property that makes this reliable
// where the deno_tui-based screen wasn't).
package tui

import (
	"garage-tui/internal/history"
	"time"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/garage"
	"garage-tui/internal/poller"
	"garage-tui/internal/tui/screens"
)

// maxEvents bounds the rolling event log so it can't grow unboundedly in a
// long-running session.
const maxEvents = 200

// tab identifies which screen is active. All four are read-only in Phase
// 1 (docs/plans/PHASE_1_GARAGE_INSTALLER.md §2) — mutating actions (create/delete
// bucket or key) attach to the buckets/keys screens in Phase 2 without
// needing new tabs.
type tab int

const (
	tabOverview tab = iota
	tabNodes
	tabBuckets
	tabKeys
	tabActivity
)

var tabOrder = []tab{tabOverview, tabNodes, tabActivity, tabBuckets, tabKeys}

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
	case tabActivity:
		return "ACTIVITY"
	default:
		return "?"
	}
}

// dialogMode identifies whether a modal dialog is capturing all keyboard
// input. When it's anything other than dialogNone, update.go routes
// tea.KeyPressMsg to the active dialog FIRST — tab-switching, quit, and
// every other normal keybinding are suspended until it's dismissed. This
// mirrors the old deno_tui Config pane's key-capture-first pattern
// (docs/plans/PHASE_2_GARAGE_INSTALLER.md §4), which is the one part of that screen
// that worked correctly.
type dialogMode int

const (
	dialogNone dialogMode = iota
	dialogConfirm
	dialogSecret
)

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

	// List selection for the BUCKETS/KEYS tabs (Phase 2). Clamped on
	// every new snapshot (see clampSelections in update.go) since the
	// underlying list can shrink — most obviously right after a delete
	// this same session performed.
	selectedBucket int
	selectedKey    int

	// dialog state (docs/plans/PHASE_2_GARAGE_INSTALLER.md §3/§4). Only one of
	// confirm/secret is ever meaningful at a time, selected by dialog.
	dialog      dialogMode
	confirm     screens.ConfirmDialog
	secret      screens.SecretReveal
	onConfirmed func(value string) tea.Cmd // called once, when the active confirm dialog is submitted; cleared after

	width, height int
	quitting      bool

	// Shell embedding: tabs restricts which tabs exist (Monitor shows
	// OVERVIEW/NODES, Manage shows BUCKETS/KEYS); embedded makes q/Esc
	// hand focus back to the shell instead of quitting; gen tags this
	// model's poll/tick messages so a replaced model's in-flight polls are
	// ignored rather than doubling up on the new one.
	tabs     []tab
	embedded bool
	gen      uint64

	// Phase 4 monitoring: history behind the OVERVIEW tiles, how they're
	// drawn (`v`) and over what window (`w`), and when the slower admin
	// API data was last fetched (poller.Cadence).
	hist                      *history.Set
	window                    time.Duration
	tileStyle                 screens.TileStyle
	lastStatusAt, lastListsAt time.Time

	// ACTIVITY tab state, and each bucket's size when first seen this
	// session (its Δ columns).
	act        screens.ActivityState
	bucketBase map[string]garage.BucketInfo

	resyncGrowing bool // last poll's RESYNC warning state, for its events
}

var genCounter uint64

// View modes for the shell.
const (
	ModeAll = iota
	ModeMonitor
	ModeManage
)

// NewEmbedded builds a dashboard for the shell. Switch what it shows with
// SetMode; polling runs once per model regardless of mode.
func NewEmbedded(nodes []poller.Node, interval time.Duration) Model {
	genCounter++
	m := Model{nodes: nodes, interval: interval, embedded: true, gen: genCounter, hist: history.NewSet(), window: 5 * time.Minute}
	m.SetMode(ModeMonitor)
	return m
}

// SetMode picks which tabs are visible.
func (m *Model) SetMode(mode int) {
	switch mode {
	case ModeMonitor:
		m.tabs = []tab{tabOverview, tabNodes, tabActivity}
	case ModeManage:
		m.tabs = []tab{tabBuckets, tabKeys}
	default:
		m.tabs = tabOrder
	}
	for _, t := range m.tabs {
		if t == m.activeTab {
			return
		}
	}
	m.activeTab = m.tabs[0]
}

func (m Model) visibleTabs() []tab {
	if len(m.tabs) == 0 {
		return tabOrder
	}
	return m.tabs
}

// NewModel builds the initial Model. interval is the polling period
// (docs/plans/PHASE_1_GARAGE_INSTALLER.md's plan default is 5s).
func NewModel(nodes []poller.Node, interval time.Duration) Model {
	return Model{nodes: nodes, interval: interval, hist: history.NewSet(), window: 5 * time.Minute}
}

func (m *Model) appendEvent(line string) {
	m.events = append(m.events, line)
	if len(m.events) > maxEvents {
		m.events = m.events[len(m.events)-maxEvents:]
	}
}

// openConfirm makes dlg the active modal dialog. onConfirmed is invoked
// with whatever the user typed once they submit it (Enter, with valid
// input per dlg's mode) — see ConfirmDialog.HandleKey for what "valid"
// means for each mode. The dialog is closed automatically right before
// onConfirmed runs.
func (m *Model) openConfirm(dlg screens.ConfirmDialog, onConfirmed func(value string) tea.Cmd) {
	m.dialog = dialogConfirm
	m.confirm = dlg
	m.onConfirmed = onConfirmed
}

// openSecret makes s the active modal secret-reveal screen. Any key
// dismisses it (handled in update.go) — there is no "confirm" step here,
// only "I have seen this and am closing it."
func (m *Model) openSecret(s screens.SecretReveal) {
	m.dialog = dialogSecret
	m.secret = s
}

func (m *Model) closeDialog() {
	m.dialog = dialogNone
	m.confirm = screens.ConfirmDialog{}
	m.secret = screens.SecretReveal{}
	m.onConfirmed = nil
}

// adminClient returns a *garage.Client to issue a mutation through.
// Mutating verbs (CreateBucket, DeleteKey, ...) are cluster-wide RPCs —
// same as GetClusterHealth/ListBuckets in Phase 1, any reachable node can
// answer them — so unlike the poller's per-node fan-out, this only needs
// ONE working connection, preferring a node the last poll found
// reachable and falling back to the first configured node otherwise (so
// a mutation can still be attempted even before the first poll
// completes, or if every node LOOKED reachable-via-SSH last poll but the
// snapshot is stale).
//
// The type assertion below is safe because main.go only ever constructs
// poller.Node.Source via garage.New(...) — poller.NodeSource is narrower
// than *garage.Client on purpose (docs/plans/PHASE_1_GARAGE_INSTALLER.md §2's Runner
// interface does the same narrowing one layer down), but the concrete
// value underneath is always the full client.
func (m Model) adminClient() (*garage.Client, bool) {
	for _, r := range m.snapshot.NodeResults {
		if r.Err != nil {
			continue
		}
		for _, n := range m.nodes {
			if n.Alias == r.Alias {
				if gc, ok := n.Source.(*garage.Client); ok {
					return gc, true
				}
			}
		}
	}
	if len(m.nodes) > 0 {
		if gc, ok := m.nodes[0].Source.(*garage.Client); ok {
			return gc, true
		}
	}
	return nil, false
}

// findBucketByAlias looks up a bucket in the current snapshot by its
// display alias (screens's DisplayName() — the first global alias, or
// the bucket falls back to matching by ID for alias-less buckets). Used
// by the KEYS screen's grant/revoke flow, which asks for a bucket by
// name rather than requiring a picker widget (docs/plans/PHASE_2_GARAGE_INSTALLER.md
// §5 M5).
func (m Model) findBucketByAlias(alias string) (garage.Bucket, bool) {
	for _, b := range m.snapshot.Buckets {
		if b.DisplayName() == alias || b.ID == alias {
			return b, true
		}
	}
	return garage.Bucket{}, false
}
