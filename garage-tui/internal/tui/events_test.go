package tui

import (
	"errors"
	"strings"
	"testing"

	"garage-tui/internal/garage"
	"garage-tui/internal/metrics"
	"garage-tui/internal/poller"
)

func fp(v float64) *float64 { return &v }

func snapOf(results ...poller.NodeResult) poller.Snapshot {
	return poller.Snapshot{StatusFetched: true, NodeResults: results,
		Health: &garage.ClusterHealth{Status: "healthy", ConnectedNodes: 2, KnownNodes: 2, Partitions: 256, PartitionsQuorum: 256},
		Status: &garage.ClusterStatus{Nodes: []garage.NodeStatus{
			{Hostname: "legacy-node-1", ID: "00000000000000e1" + strings.Repeat("0", 48)},
			{Hostname: "legacy-node-2", ID: "00000000000000c1" + strings.Repeat("0", 48)},
		}}}
}

func stats(connectedLegacy2 bool, errRate float64, errTotal float64) *metrics.NodeStats {
	return &metrics.NodeStats{
		LayoutNodes: []metrics.LayoutNode{{ID: "00000000000000e1", Connected: true}, {ID: "00000000000000c1", Connected: connectedLegacy2}},
		Blocks:      metrics.BlockStats{ResyncErrored: fp(0)},
		S3:          metrics.APIStats{Endpoints: []metrics.EndpointStats{{Name: "HeadObject", Total: 10, Errors: errTotal, ErrPerSec: fp(errRate)}}},
		Disk:        []metrics.Volume{{Name: "data", AvailBytes: 50, TotalBytes: 100}},
	}
}

func joined(ev []string) string { return strings.Join(ev, "\n") }

func TestEventsFirstAndSteady(t *testing.T) {
	down := errors.New("SSH: connecting to x@legacy-node-2.lan:22: dial tcp 10.0.0.2:22: i/o timeout")
	s1 := snapOf(poller.NodeResult{Alias: "legacy-node-1", Metrics: stats(true, 0, 0)}, poller.NodeResult{Alias: "legacy-node-2", Err: down})
	ev := joined(detectEvents(poller.Snapshot{}, s1, true, false, false))
	for _, want := range []string{"● connected: 1 of 2 node(s) answering", "✖ legacy-node-2 unreachable: i/o timeout"} {
		if !strings.Contains(ev, want) {
			t.Errorf("first events lack %q:\n%s", want, ev)
		}
	}
	if ev := detectEvents(s1, s1, false, false, false); len(ev) != 0 {
		t.Errorf("a steady cluster logged %v", ev)
	}
}

// The M5 acceptance scenario: the garage container is stopped, then
// started again.
func TestEventsContainerStoppedAndStarted(t *testing.T) {
	ok := snapOf(poller.NodeResult{Alias: "linux-node", Metrics: stats(true, 0, 0)})
	ok.Status = nil
	stopped := poller.Snapshot{StatusFetched: true, ClusterErr: errors.New("no configured node answered GetClusterStatus (1 node(s) tried)"),
		NodeResults: []poller.NodeResult{{Alias: "linux-node",
			Err:        errors.New("running GetClusterStatus: Error response from daemon: container abc is not running"),
			MetricsErr: errors.New(`scraping 127.0.0.1:3903/metrics: Get "http://127.0.0.1:3903/metrics": connect: connection refused`)}}}
	ev := joined(detectEvents(ok, stopped, false, false, false))
	for _, want := range []string{"✖ linux-node unreachable: container abc is not running", "✖ admin API not answering", "✖ linux-node: metrics scrape failed: connection refused"} {
		if !strings.Contains(ev, want) {
			t.Errorf("stop events lack %q:\n%s", want, ev)
		}
	}
	back := ok
	back.NodeResults = []poller.NodeResult{{Alias: "linux-node", Metrics: stats(true, 0, 0)}}
	back.NodeResults[0].Metrics.Restarted = true
	ev = joined(detectEvents(stopped, back, false, false, false))
	for _, want := range []string{"● linux-node reachable again", "● admin API answering again", "● linux-node: metrics scrape working again", "▲ linux-node: Garage restarted"} {
		if !strings.Contains(ev, want) {
			t.Errorf("restart events lack %q:\n%s", want, ev)
		}
	}
}

func TestEventsGarageViewErrorsResync(t *testing.T) {
	a := snapOf(poller.NodeResult{Alias: "legacy-node-1", Metrics: stats(true, 0, 0)})
	b := snapOf(poller.NodeResult{Alias: "legacy-node-1", Metrics: stats(false, 0.5, 1)})
	b.NodeResults[0].Metrics.Blocks.ResyncErrored = fp(3)
	b.NodeResults[0].Metrics.Disk[0].AvailBytes = 5
	ev := joined(detectEvents(a, b, false, true, false))
	for _, want := range []string{
		"✖ Garage on legacy-node-1 lost its connection to legacy-node-2",
		"▲ legacy-node-1: S3 errors on HeadObject 0.50/s, the first since Garage started",
		"✖ legacy-node-1: 3 block(s) failed to resync",
		"▲ legacy-node-1: data volume only 5% free",
		"▲ resync queue has been growing for a minute",
	} {
		if !strings.Contains(ev, want) {
			t.Errorf("events lack %q:\n%s", want, ev)
		}
	}
	// The same burst continuing logs nothing new.
	if ev := detectEvents(b, b, false, true, true); len(ev) != 0 {
		t.Errorf("continuing state logged %v", ev)
	}
}
