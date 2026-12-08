package screens

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"garage-tui/internal/history"
	"garage-tui/internal/hoststats"
	"garage-tui/internal/metrics"
	"garage-tui/internal/poller"
	"garage-tui/internal/tui/style"
)

func nodeResult(req, p95, q, rx float64) poller.NodeResult {
	return poller.NodeResult{
		Metrics: &metrics.NodeStats{
			S3:     metrics.APIStats{ReqPerSec: f(req), ErrPerSec: f(0), P95: f(p95)},
			Blocks: metrics.BlockStats{ResyncQueue: f(q), ResyncErrored: f(0)},
		},
		Host: &hoststats.Stats{NetRxBps: f(rx), NetTxBps: f(rx / 2), DiskReadB: f(0), DiskWriteB: f(1e6), DiskBusy: f(12)},
	}
}

func TestRecordTilesAggregates(t *testing.T) {
	h := history.NewSet()
	at := time.Unix(1000, 0)
	RecordTiles(h, poller.Snapshot{FetchedAt: at, NodeResults: []poller.NodeResult{
		nodeResult(10, 0.020, 3, 1000),
		nodeResult(5, 0.200, 7, 3000),
		{Alias: "down"}, // contributes nothing
	}})
	last := func(name string) float64 {
		s := history.Summarize(h.Window(name, at, time.Minute))
		if !s.HasLast {
			t.Fatalf("%s: no value", name)
		}
		return s.Last
	}
	for name, want := range map[string]float64{
		sS3Req: 15, sS3P95: 0.2, sResyncQ: 7, sNetRx: 4000, sNetTotal: 6000, sDiskWrite: 2e6, sDiskTotal: 2e6, sDiskBusy: 12,
	} {
		if got := last(name); got != want {
			t.Errorf("%s = %v, want %v (sum rates, worst p95/busy, longest queue)", name, got, want)
		}
	}
	// A poll where nobody reports a value is a gap, not a zero.
	RecordTiles(h, poller.Snapshot{FetchedAt: at.Add(2 * time.Second), NodeResults: []poller.NodeResult{{Alias: "down"}}})
	if s := history.Summarize(h.Window(sS3Req, at.Add(2*time.Second), time.Minute)); s.HasLast || s.N != 1 {
		t.Errorf("gap recorded as a value: %+v", s)
	}
}

func TestTilesRender(t *testing.T) {
	h := history.NewSet()
	t0 := time.Unix(1000, 0)
	for i := 0; i < 40; i++ {
		RecordTiles(h, poller.Snapshot{FetchedAt: t0.Add(time.Duration(i*2) * time.Second),
			NodeResults: []poller.NodeResult{nodeResult(float64(i), 0.004, float64(i+1), 2048)}})
	}
	now := t0.Add(78 * time.Second)
	for _, width := range []int{96, 70} {
		for _, ts := range []TileStyle{TileGraph, TileBar, TileText} {
			out := Tiles(width, h, now, 5*time.Minute, ts)
			for i, l := range strings.Split(out, "\n") {
				if w := lipgloss.Width(l); w != width-4 {
					t.Errorf("width %d %s: line %d is %d cells: %q", width, ts, i, w, ansi.Strip(l))
				}
			}
			plain := ansi.Strip(out)
			for _, want := range []string{"S3 REQUESTS", "39 req/s", "~4.0ms", "NETWORK", "RESYNC", "40 queued", "avg ", "5m"} {
				if !strings.Contains(plain, want) {
					t.Errorf("width %d %s: missing %q in\n%s", width, ts, want, plain)
				}
			}
			if ts == TileBar && !strings.Contains(plain, "100% of peak") {
				t.Errorf("bar style lacks the peak label:\n%s", plain)
			}
		}
	}
	// The resync queue grew for the whole last minute: RESYNC is a warning.
	out := Tiles(96, h, now, 5*time.Minute, TileGraph)
	if !strings.Contains(out, style.Warn.Render("40 queued")) {
		t.Errorf("growing queue not highlighted:\n%s", out)
	}
}

func TestTilesNoData(t *testing.T) {
	plain := ansi.Strip(Tiles(96, history.NewSet(), time.Unix(1000, 0), time.Minute, TileGraph))
	if !strings.Contains(plain, "no data yet") || strings.Contains(plain, " 0 req/s") {
		t.Errorf("empty history:\n%s", plain)
	}
}
