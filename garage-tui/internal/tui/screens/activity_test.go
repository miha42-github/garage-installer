package screens

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"garage-tui/internal/garage"
	"garage-tui/internal/metrics"
	"garage-tui/internal/poller"
)

func ep(name string, req, p95 float64) metrics.EndpointStats {
	return metrics.EndpointStats{Name: name, Total: req * 100, ReqPerSec: f(req), ErrPerSec: f(0), P50: f(p95 / 2), P95: f(p95)}
}

func activitySnap(eps ...metrics.EndpointStats) poller.Snapshot {
	return poller.Snapshot{
		Status: &garage.ClusterStatus{Nodes: []garage.NodeStatus{{Hostname: "legacy-node-1", ID: "00000000000000e1ffff"}, {Hostname: "legacy-node-2", ID: "00000000000000c1ffff"}}},
		NodeResults: []poller.NodeResult{{Alias: "legacy-node-1", Metrics: &metrics.NodeStats{
			S3:     metrics.APIStats{Endpoints: eps},
			RPC:    []metrics.PeerStats{{From: "00000000000000e1", To: "00000000000000c1", Total: 50, ReqPerSec: f(2), P95: f(0.003), TimeoutsPerSec: f(0)}},
			Tables: []metrics.TableStats{{Name: "object", Items: f(42), GetPerSec: f(1), PutPerSec: f(0), InsertQueue: f(0), GCQueue: f(0), MerkleQueue: f(0)}},
		}}},
		Buckets:    []garage.Bucket{{ID: "b1", GlobalAliases: []string{"vault-data"}}, {ID: "b2", GlobalAliases: []string{"empty"}}},
		BucketInfo: map[string]garage.BucketInfo{"b1": {ID: "b1", Objects: 12, Bytes: 3 << 30}},
	}
}

func press(s ActivityState, tables [NumTables]Table, keys ...string) ActivityState {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "space":
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		default:
			for _, r := range k {
				s, _ = s.HandleKey(tea.KeyPressMsg{Code: r, Text: string(r)}, tables)
			}
			continue
		}
		s, _ = s.HandleKey(msg, tables)
	}
	return s
}

func ids(rows []ActRow) string {
	var out []string
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return strings.Join(out, ",")
}

func TestActivityTables(t *testing.T) {
	tables := BuildTables(activitySnap(ep("GetObject", 12, 0.004), ep("PutObject", 3, 0.020), ep("DeleteObject", 0.5, 0.002)),
		map[string]garage.BucketInfo{"b1": {Objects: 10, Bytes: 2 << 30}})
	var s ActivityState
	rows, hidden, _ := s.Prepare(tables)
	if ids(rows) != "GetObject,PutObject,DeleteObject" || hidden != 0 {
		t.Errorf("default sort (req/s desc) = %s", ids(rows))
	}

	// The M5 acceptance filter.
	s = press(s, tables, "/", "endpoint:Put p95:>10ms", "enter")
	rows, hidden, _ = s.Prepare(tables)
	if ids(rows) != "PutObject" || hidden != 2 {
		t.Errorf("filter → %s (hidden %d)", ids(rows), hidden)
	}
	s = press(s, tables, "f") // off, text kept
	if rows, _, _ := s.Prepare(tables); len(rows) != 3 {
		t.Errorf("filter off → %d rows", len(rows))
	}
	s = press(s, tables, "f")

	// A bad filter is reported, not applied.
	s = press(s, tables, "/")
	s, _ = s.HandleKey(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}, tables)
	s = press(s, tables, "nope:1", "enter")
	out := ansi.Strip(Activity(110, 10, s, tables, nil, 0, 0))
	if !strings.Contains(out, `no column "nope"`) {
		t.Errorf("bad filter not reported:\n%s", out)
	}

	// Sort: s moves to the next column (TOTAL), S reverses.
	s = ActivityState{}
	s = press(s, tables, "s", "S")
	rows, _, _ = s.Prepare(tables)
	if ids(rows) != "DeleteObject,PutObject,GetObject" {
		t.Errorf("total ascending = %s", ids(rows))
	}

	// Other tables: RPC IDs become host names; bucket Δ against baseline.
	s = press(ActivityState{}, tables, "]")
	out = ansi.Strip(Activity(110, 10, s, tables, tables[TableRPC].Rows, 0, 0))
	if !strings.Contains(out, "legacy-node-1") || !strings.Contains(out, "legacy-node-2") || !strings.Contains(out, "~3.0ms") {
		t.Errorf("RPC table:\n%s", out)
	}
	s = press(s, tables, "]", "]")
	rows, _, _ = s.Prepare(tables)
	out = ansi.Strip(Activity(110, 10, s, tables, rows, 0, 0))
	for _, want := range []string{"vault-data", "12", "3.0G", "2", "1.0G", "empty", "–"} {
		if !strings.Contains(out, want) {
			t.Errorf("BUCKETS lacks %q:\n%s", want, out)
		}
	}
	for i, l := range strings.Split(Activity(110, 10, s, tables, rows, 0, 0), "\n") {
		if w := lipgloss.Width(l); w != 106 {
			t.Errorf("line %d is %d cells", i, w)
		}
	}
}

func TestActivityPause(t *testing.T) {
	before := BuildTables(activitySnap(ep("GetObject", 12, 0.004), ep("PutObject", 3, 0.02)), nil)
	s := press(ActivityState{}, before, "space")
	// Next poll: PutObject overtakes GetObject, and a new endpoint appears.
	after := BuildTables(activitySnap(ep("GetObject", 1, 0.004), ep("PutObject", 30, 0.02), ep("HeadObject", 99, 0.001)), nil)
	rows, _, waiting := s.Prepare(after)
	if ids(rows) != "GetObject,PutObject" || waiting != 1 {
		t.Errorf("paused: %s, waiting %d", ids(rows), waiting)
	}
	if v := rows[1].Cells["req"].Num; v != 30 {
		t.Errorf("paused rows didn't update their values: %v", v)
	}
	s = press(s, after, "space")
	if rows, _, _ := s.Prepare(after); ids(rows) != "HeadObject,PutObject,GetObject" {
		t.Errorf("resumed: %s", ids(rows))
	}
}
