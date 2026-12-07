package screens

import (
	"errors"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"garage-tui/internal/garage"
	"garage-tui/internal/hoststats"
	"garage-tui/internal/metrics"
	"garage-tui/internal/poller"
)

func f(v float64) *float64 { return &v }

func stripSnapshot() poller.Snapshot {
	fullLegacy2 := "00000000000000c1" + strings.Repeat("9", 48)
	return poller.Snapshot{
		Health: &garage.ClusterHealth{Status: "healthy", Partitions: 256, PartitionsQuorum: 256},
		Status: &garage.ClusterStatus{Nodes: []garage.NodeStatus{
			{Hostname: "legacy-node-1", ID: "00000000000000e1" + strings.Repeat("8", 48)},
			{Hostname: "legacy-node-2", ID: fullLegacy2},
		}},
		NodeResults: []poller.NodeResult{
			{
				Alias: "legacy-node-1",
				Host: &hoststats.Stats{CPUPercent: f(23.4), MemUsed: 5 << 30, MemTotal: 16 << 30,
					NetRxBps: f(1.2e6), NetTxBps: f(340e3), UptimeSeconds: 41 * 86400},
				Metrics: &metrics.NodeStats{Version: "v2.1.0", ReplicationFactor: f(2),
					Disk:        []metrics.Volume{{Name: "data", AvailBytes: 400 << 30, TotalBytes: 500 << 30}},
					Blocks:      metrics.BlockStats{ResyncQueue: f(3), ResyncErrored: f(0)},
					LayoutNodes: []metrics.LayoutNode{{ID: "00000000000000c1", Connected: true}}},
			},
			{Alias: "legacy-node-2", Err: errors.New("SSH: connecting to x@legacy-node-2.lan:22: dial tcp 10.0.0.2:22: i/o timeout")},
		},
	}
}

func TestMeterStrip(t *testing.T) {
	for _, width := range []int{120, 89, 60} {
		out := MeterStrip(width, stripSnapshot())
		lines := strings.Split(out, "\n")
		if len(lines) != 4 {
			t.Fatalf("width %d: %d lines:\n%s", width, len(lines), out)
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w != width {
				t.Errorf("width %d: line %d is %d cells: %q", width, i, w, ansi.Strip(l))
			}
		}
		plain := ansi.Strip(out)
		for _, want := range []string{"legacy-node-1", "CPU[", "23.4%", "MEM[", "DATA[", "100/500G", "legacy-node-2", "✖ SSH unreachable (i/o timeout)", "HEALTH ● healthy", "QUORUM 256/256", "RESYNC 3 queued"} {
			if !strings.Contains(plain, want) {
				t.Errorf("width %d: missing %q in\n%s", width, want, plain)
			}
		}
		if width >= 89 {
			for _, want := range []string{"↓1.1M", "↑332K", "up 41d", "Garage: ● connected (via legacy-node-1)"} {
				if !strings.Contains(plain, want) {
					t.Errorf("width %d: missing %q in\n%s", width, want, plain)
				}
			}
		}
	}
}

func TestMeterStripWaitingAndUnknown(t *testing.T) {
	snap := poller.Snapshot{NodeResults: []poller.NodeResult{
		{Alias: "n1", Host: &hoststats.Stats{MemTotal: 1 << 30}}, // first reading: no CPU yet
		{Alias: "n2", HostErr: errors.New("host stats aren't supported on Darwin yet")},
		{Alias: "n3"},
	}}
	plain := ansi.Strip(MeterStrip(100, snap))
	for _, want := range []string{"CPU[", "–]", "host stats unavailable: host stats aren't supported on Darwin yet", "waiting for the first reading", "HEALTH –", "metrics: waiting for the first scrape"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q in\n%s", want, plain)
		}
	}
}
