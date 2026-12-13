package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/garage"
	"garage-tui/internal/poller"
)

// fakeSource is a poller.NodeSource test double, local to this package so
// these tests never touch a real network — Model.Update/View are pure
// functions of messages, and poller.Node's Source field is already an
// interface for exactly this reason (see poller.go).
type fakeSource struct {
	status    *garage.ClusterStatus
	statusErr error
	health    *garage.ClusterHealth
	buckets   []garage.Bucket
	keys      []garage.Key
}

func (f *fakeSource) GetClusterStatus(context.Context) (*garage.ClusterStatus, error) {
	return f.status, f.statusErr
}
func (f *fakeSource) GetClusterHealth(context.Context) (*garage.ClusterHealth, error) {
	return f.health, nil
}
func (f *fakeSource) ListBuckets(context.Context) ([]garage.Bucket, error) { return f.buckets, nil }
func (f *fakeSource) ListKeys(context.Context) ([]garage.Key, error)       { return f.keys, nil }

func healthyNodes() []poller.Node {
	status := &garage.ClusterStatus{Nodes: []garage.NodeStatus{
		{Hostname: "legacy-node-1", IsUp: true, Role: garage.NodeRole{Zone: "zone1"}},
		{Hostname: "legacy-node-2", IsUp: true, Role: garage.NodeRole{Zone: "zone2"}},
	}}
	health := &garage.ClusterHealth{Status: "healthy", ConnectedNodes: 2, KnownNodes: 2, Partitions: 256, PartitionsQuorum: 256}
	buckets := []garage.Bucket{{ID: "bucket1", GlobalAliases: []string{"vault-data"}}}
	keys := []garage.Key{{ID: "GKabc123", Name: "vault-data-rw-user"}}

	return []poller.Node{
		{Alias: "legacy-node-1", Source: &fakeSource{status: status, health: health, buckets: buckets, keys: keys}},
		{Alias: "legacy-node-2", Source: &fakeSource{status: status, health: health, buckets: buckets, keys: keys}},
	}
}

func degradedNodes() []poller.Node {
	return []poller.Node{
		{Alias: "legacy-node-1", Source: &fakeSource{statusErr: errors.New("ssh: connection refused")}},
		{Alias: "legacy-node-2", Source: &fakeSource{statusErr: errors.New("ssh: connection refused")}},
	}
}

// drive sends msg through Update and returns the resulting Model, failing
// the test if Update doesn't return a tui.Model (it always should).
func drive(t *testing.T, m Model, msg tea.Msg) Model {
	t.Helper()
	next, _ := m.Update(msg)
	got, ok := next.(Model)
	if !ok {
		t.Fatalf("Update(%T) returned %T, want Model", msg, next)
	}
	return got
}

func TestTabSwitch_EachTabRendersItsOwnContentOnly(t *testing.T) {
	// This is the direct analogue of the cross-pane bleed bug that broke
	// the old deno_tui screen: switch through every tab and confirm each
	// one's content is present, and that content unique to OTHER tabs
	// never shows up on a tab it doesn't belong to.
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width, m.height = 120, 40
	m = drive(t, m, snapshotMsg(poller.Fetch(context.Background(), m.nodes)))

	unique := map[tab]string{
		tabOverview: "S3 REQUESTS",
		tabNodes:    "GARAGE UP",
		tabBuckets:  "ALIAS",
		tabKeys:     "EXPIRES",
	}

	for _, target := range tabOrder {
		m.activeTab = target
		content := m.View().Content

		if !strings.Contains(content, unique[target]) {
			t.Errorf("tab %s: view missing its own marker %q\n%s", target.label(), unique[target], content)
		}
		for other, marker := range unique {
			if other == target {
				continue
			}
			if strings.Contains(content, marker) {
				t.Errorf("tab %s: view contains marker %q that belongs to tab %s — cross-tab bleed", target.label(), marker, other.label())
			}
		}
	}
}

func TestTabSwitch_ViaKeyPress(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width, m.height = 120, 40
	m = drive(t, m, snapshotMsg(poller.Fetch(context.Background(), m.nodes)))

	if m.activeTab != tabOverview {
		t.Fatalf("initial activeTab = %v, want tabOverview", m.activeTab)
	}

	m = drive(t, m, tea.KeyPressMsg{Text: "2", Code: '2'})
	if m.activeTab != tabNodes {
		t.Errorf("after pressing 2, activeTab = %v, want tabNodes", m.activeTab)
	}

	m = drive(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	if m.activeTab != tabActivity {
		t.Errorf("after tab, activeTab = %v, want tabActivity", m.activeTab)
	}
	m = drive(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	if m.activeTab != tabBuckets {
		t.Errorf("after a second tab, activeTab = %v, want tabBuckets", m.activeTab)
	}
}

func TestResize_DoesNotPanicAndReflowsWidth(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m = drive(t, m, snapshotMsg(poller.Fetch(context.Background(), m.nodes)))

	sizes := []tea.WindowSizeMsg{{Width: 200, Height: 60}, {Width: 40, Height: 10}, {Width: 120, Height: 40}}
	for _, sz := range sizes {
		m = drive(t, m, sz)
		content := m.View().Content // must not panic at any of these sizes
		if content == "" {
			t.Errorf("View() at size %+v produced empty content", sz)
		}
	}

	if m.width != 120 || m.height != 40 {
		t.Errorf("final width/height = %d/%d, want 120/40", m.width, m.height)
	}
}

func TestFailedPoll_KeepsLastGoodDataVisible(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120

	m = drive(t, m, snapshotMsg(poller.Fetch(context.Background(), m.nodes)))
	if !strings.Contains(m.View().Content, "● healthy") {
		t.Fatalf("expected healthy content after first poll:\n%s", m.View().Content)
	}

	// Swap in a totally-failing set of nodes and poll again — the exact
	// scenario docs/plans/PHASE_1_GARAGE_INSTALLER.md §4 targets: this must never
	// blank the screen.
	m.nodes = degradedNodes()
	m = drive(t, m, snapshotMsg(poller.Fetch(context.Background(), m.nodes)))

	content := m.View().Content
	if !strings.Contains(content, "● healthy") {
		t.Errorf("after a failed poll, last-known-good healthy status vanished:\n%s", content)
	}
	if !strings.Contains(content, "no configured node answered") {
		t.Errorf("after a failed poll, no error banner shown:\n%s", content)
	}
}

func TestFailedPoll_BeforeAnySuccessShowsDiagnosticsNotBlank(t *testing.T) {
	// Even when the very first poll ever attempted fails completely, the
	// per-node SSH errors and a cluster error banner are real, useful
	// content — showing that beats a vague "connecting" placeholder, and
	// it must never be a blank or corrupted screen either way.
	m := NewModel(degradedNodes(), 5*time.Second)
	m.width = 120
	m = drive(t, m, snapshotMsg(poller.Fetch(context.Background(), m.nodes)))

	content := m.View().Content
	if content == "" {
		t.Fatal("View() is empty after the first poll fails, want diagnostic content")
	}
	if !strings.Contains(content, "connection refused") {
		t.Errorf("expected the per-node SSH error to be visible:\n%s", content)
	}
	if !strings.Contains(content, "no configured node answered") {
		t.Errorf("expected the cluster error banner to be visible:\n%s", content)
	}
}

func TestQuit_ProducesEmptyView(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m = drive(t, m, tea.KeyPressMsg{Text: "q", Code: 'q'})
	if !m.quitting {
		t.Fatal("quitting = false after q, want true")
	}
	if m.View().Content != "" {
		t.Errorf("View().Content after quit = %q, want empty", m.View().Content)
	}
}

// A metrics-only poll (Phase 4 cadence) must not wipe the admin API's
// data or flip a node's reachability; it only refreshes what it fetched.
func TestMetricsOnlyPollKeepsAdminData(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120
	m = drive(t, m, snapshotMsg(poller.Fetch(context.Background(), m.nodes)))
	before := len(m.events)

	m.nodes = degradedNodes() // would fail every admin call
	m = drive(t, m, snapshotMsg(poller.FetchWith(context.Background(), m.nodes, poller.Options{})))
	if m.snapshot.Health == nil || m.snapshot.ClusterErr != nil || len(m.snapshot.Buckets) == 0 {
		t.Errorf("metrics-only poll changed admin data: %+v", m.snapshot)
	}
	for _, r := range m.snapshot.NodeResults {
		if r.Err != nil {
			t.Errorf("%s marked unreachable by a poll that didn't ask", r.Alias)
		}
	}
	if len(m.events) != before {
		t.Error("metrics-only poll added an event-log line")
	}
	if m.lastStatusAt.IsZero() || m.lastListsAt.IsZero() {
		t.Error("full poll didn't record when status/lists were fetched")
	}
}

func TestCadence(t *testing.T) {
	c := poller.DefaultCadence
	t0 := time.Unix(1000, 0)
	if o := c.Due(t0, time.Time{}, time.Time{}); !o.Status || !o.Lists {
		t.Errorf("first poll = %+v", o)
	}
	if o := c.Due(t0.Add(2*time.Second), t0, t0); o.Status || o.Lists {
		t.Errorf("2s later = %+v", o)
	}
	if o := c.Due(t0.Add(6*time.Second), t0, t0); !o.Status || o.Lists {
		t.Errorf("6s later = %+v", o)
	}
	if o := c.Due(t0.Add(16*time.Second), t0.Add(10*time.Second), t0); !o.Status || !o.Lists {
		t.Errorf("16s later = %+v", o)
	}
}

func TestMonitorKeys(t *testing.T) {
	m := NewModel(healthyNodes(), 2*time.Second)
	m = drive(t, m, tea.KeyPressMsg{Code: 'v', Text: "v"})
	m = drive(t, m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = drive(t, m, tea.KeyPressMsg{Code: '+', Text: "+"})
	if m.tileStyle != 1 || m.window != 15*time.Minute || m.interval != 3*time.Second {
		t.Errorf("style=%v window=%v interval=%v", m.tileStyle, m.window, m.interval)
	}
	for i := 0; i < 20; i++ {
		m = drive(t, m, tea.KeyPressMsg{Code: '-', Text: "-"})
	}
	if m.interval != time.Second {
		t.Errorf("interval floor = %v", m.interval)
	}
}
