package screens

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"garage-tui/internal/history"
	"garage-tui/internal/poller"
	"garage-tui/internal/tui/meters"
	"garage-tui/internal/tui/style"
)

// TileStyle is how tiles draw their history (the `v` key).
type TileStyle int

const (
	TileGraph TileStyle = iota // sparkline (default)
	TileBar                    // htop bar: now against the window's max
	TileText                   // numbers only
)

func (s TileStyle) String() string {
	return [...]string{"graph", "bar", "text"}[s]
}

// Series names recorded by RecordTiles.
const (
	sS3Req      = "s3.req"
	sS3Err      = "s3.err"
	sS3P95      = "s3.p95"
	sDiskRead   = "disk.read"
	sDiskWrite  = "disk.write"
	sDiskTotal  = "disk.total"
	sDiskBusy   = "disk.busy"
	sNetRx      = "net.rx"
	sNetTx      = "net.tx"
	sNetTotal   = "net.total"
	sResyncQ    = "resync.queue"
	sResyncFail = "resync.failed"
)

// RecordTiles adds one poll's cluster-wide values to h: rates summed
// across nodes, latency and disk busy as the worst node, the resync queue
// as the longest. A value no node reported is recorded as a gap.
func RecordTiles(h *history.Set, snap poller.Snapshot) {
	at := snap.FetchedAt
	var (
		req, errs, rd, wr, rx, tx, q, failed agg
		p95, busy                            agg
	)
	for _, r := range snap.NodeResults {
		if m := r.Metrics; m != nil {
			req.add(m.S3.ReqPerSec)
			errs.add(m.S3.ErrPerSec)
			p95.max(m.S3.P95)
			q.max(m.Blocks.ResyncQueue)
			failed.add(m.Blocks.ResyncErrored)
		}
		if hs := r.Host; hs != nil {
			rd.add(hs.DiskReadB)
			wr.add(hs.DiskWriteB)
			busy.max(hs.DiskBusy)
			rx.add(hs.NetRxBps)
			tx.add(hs.NetTxBps)
		}
	}
	h.Add(sS3Req, at, req.get())
	h.Add(sS3Err, at, errs.get())
	h.Add(sS3P95, at, p95.get())
	h.Add(sDiskRead, at, rd.get())
	h.Add(sDiskWrite, at, wr.get())
	h.Add(sDiskTotal, at, sum2(rd.get(), wr.get()))
	h.Add(sDiskBusy, at, busy.get())
	h.Add(sNetRx, at, rx.get())
	h.Add(sNetTx, at, tx.get())
	h.Add(sNetTotal, at, sum2(rx.get(), tx.get()))
	h.Add(sResyncQ, at, q.get())
	h.Add(sResyncFail, at, failed.get())
}

type agg struct {
	v  float64
	ok bool
}

func (a *agg) add(p *float64) {
	if p != nil {
		a.v += *p
		a.ok = true
	}
}

func (a *agg) max(p *float64) {
	if p != nil && (!a.ok || *p > a.v) {
		a.v, a.ok = *p, true
	}
}

func (a agg) get() *float64 {
	if !a.ok {
		return nil
	}
	v := a.v
	return &v
}

func sum2(a, b *float64) *float64 {
	if a == nil || b == nil {
		return nil
	}
	v := *a + *b
	return &v
}

// trend reports whether a series has been above zero and not falling
// for the last minute.
type trend func(series string) bool

// tile is one OVERVIEW box (PHASE_4 §4.2).
type tile struct {
	title  string
	series string  // what the sparkline/bar shows
	top    float64 // fixed scale (e.g. 100 for %), 0 = window max
	// now renders the headline reading and picks its colour; ok=false
	// means there's nothing to show right now.
	now  func(at func(string) history.Summary, h trend) (text string, lvl lipgloss.Style, ok bool)
	unit func(v float64) string // for avg/max
	idle string                 // shown instead of "–" when there's simply nothing happening
}

func rate(v float64) string {
	switch {
	case v == 0:
		return "0"
	case v < 0.1:
		return fmt.Sprintf("%.2f", v)
	case v < 10:
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.0f", v)
}

func ms(v float64) string {
	ms := v * 1000
	if ms < 10 {
		return fmt.Sprintf("%.1fms", ms)
	}
	if ms < 1000 {
		return fmt.Sprintf("%.0fms", ms)
	}
	return fmt.Sprintf("%.1fs", v)
}

func bytesPS(v float64) string { return meters.Bytes(v) }

var tiles = []tile{
	{
		title: "S3 REQUESTS", series: sS3Req,
		now: func(at func(string) history.Summary, _ trend) (string, lipgloss.Style, bool) {
			s := at(sS3Req)
			return rate(s.Last) + " req/s", style.Text, s.HasLast
		},
		unit: func(v float64) string { return rate(v) },
	},
	{
		title: "S3 LATENCY p95", series: sS3P95, idle: "– no requests",
		now: func(at func(string) history.Summary, _ trend) (string, lipgloss.Style, bool) {
			s := at(sS3P95)
			lvl := style.OK
			switch {
			case s.Last > 1:
				lvl = style.Err
			case s.Last > 0.25:
				lvl = style.Warn
			}
			return "~" + ms(s.Last), lvl, s.HasLast
		},
		unit: ms,
	},
	{
		title: "S3 ERRORS", series: sS3Err,
		now: func(at func(string) history.Summary, _ trend) (string, lipgloss.Style, bool) {
			e, r := at(sS3Err), at(sS3Req)
			lvl := style.OK
			switch {
			case e.Last > 0 && r.Last > 0 && e.Last/r.Last > 0.01:
				lvl = style.Err
			case e.Last > 0:
				lvl = style.Warn
			}
			return rate(e.Last) + " err/s", lvl, e.HasLast
		},
		unit: func(v float64) string { return rate(v) },
	},
	{
		title: "DISK I/O", series: sDiskTotal,
		now: func(at func(string) history.Summary, _ trend) (string, lipgloss.Style, bool) {
			r, w, b := at(sDiskRead), at(sDiskWrite), at(sDiskBusy)
			lvl := style.Text
			busy := ""
			if b.HasLast {
				busy = fmt.Sprintf(" %.0f%%", b.Last)
				lvl = meters.Level(b.Last / 100)
			}
			return "r " + meters.Bytes(r.Last) + " w " + meters.Bytes(w.Last) + busy, lvl, r.HasLast && w.HasLast
		},
		unit: bytesPS,
	},
	{
		title: "NETWORK", series: sNetTotal,
		now: func(at func(string) history.Summary, _ trend) (string, lipgloss.Style, bool) {
			rx, tx := at(sNetRx), at(sNetTx)
			return "↓" + meters.Bytes(rx.Last) + " ↑" + meters.Bytes(tx.Last), style.Text, rx.HasLast && tx.HasLast
		},
		unit: bytesPS,
	},
	{
		title: "RESYNC", series: sResyncQ,
		now: func(at func(string) history.Summary, growing trend) (string, lipgloss.Style, bool) {
			q, f := at(sResyncQ), at(sResyncFail)
			text, lvl := fmt.Sprintf("%.0f queued", q.Last), style.Text
			// A queue right after deletes or writes is normal; only one
			// that keeps growing for a minute is a warning (PHASE_4 §4.2).
			if growing(sResyncQ) {
				lvl = style.Warn
			}
			if f.Last > 0 {
				text, lvl = fmt.Sprintf("%.0f queued · %.0f failed", q.Last, f.Last), style.Err
			}
			return text, lvl, q.HasLast
		},
		unit: func(v float64) string { return fmt.Sprintf("%.0f", v) },
	},
}

// Tiles renders the OVERVIEW grid: two rows of three tiles, each with its
// reading now, avg/max over the window, and the window's history drawn
// as ts says.
func Tiles(width int, h *history.Set, now time.Time, window time.Duration, ts TileStyle) string {
	inner := width - 4 // match the other panels' width
	cols := 3
	if inner < 75 {
		cols = 2
	}
	tw := inner / cols
	summary := func(name string) history.Summary { return history.Summarize(h.Window(name, now, window)) }
	growing := func(name string) bool { return growingFor(h, name, now) }

	var rows []string
	for i := 0; i < len(tiles); i += cols {
		var row []string
		for j := i; j < i+cols && j < len(tiles); j++ {
			w := tw
			if j == i+cols-1 {
				w = inner - tw*(cols-1)
			}
			row = append(row, renderTile(tiles[j], w, h, now, window, ts, summary, growing))
		}
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, row...))
	}
	return strings.Join(rows, "\n")
}

func renderTile(t tile, w int, h *history.Set, now time.Time, window time.Duration, ts TileStyle, at func(string) history.Summary, growing trend) string {
	iw := w - 4 // border + padding
	pts := h.Window(t.series, now, window)
	sum := history.Summarize(pts)

	text, lvl, ok := t.now(at, growing)
	if !ok {
		text, lvl = "–", style.Dim
		if t.idle != "" && sum.N == 0 && len(pts) > 0 {
			text = t.idle
		}
	}
	title := style.Heading.Render(t.title)
	head := title + strings.Repeat(" ", max(1, iw-lipgloss.Width(title)-lipgloss.Width(text))) + lvl.Render(text)

	var body []string
	switch ts {
	case TileGraph:
		top := t.top
		if top <= 0 {
			top = sum.Max
		}
		for _, l := range history.Sparkline(pts, now, window, iw, 2, top) {
			body = append(body, lvl.Render(l))
		}
	case TileBar:
		// now against the window's peak: how busy compared with recently.
		frac, label := -1.0, ""
		if sum.HasLast {
			frac = 0
			if sum.Max > 0 {
				frac = sum.Last / sum.Max
			}
			label = fmt.Sprintf("%.0f%% of peak", frac*100)
		}
		body = append(body, meters.Bar("", frac, label, iw), "")
	default:
		body = append(body, "", "")
	}

	foot := "no data yet"
	if sum.N > 0 {
		foot = "avg " + t.unit(sum.Avg) + "  max " + t.unit(sum.Max)
	}
	win := windowLabel(window)
	foot = foot + strings.Repeat(" ", max(1, iw-lipgloss.Width(foot)-len(win))) + win

	content := strings.Join(append(append([]string{fitLine(iw, head)}, body...), style.Dim.Render(fitLine(iw, foot))), "\n")
	return style.Panel.Width(w).Render(content)
}

func windowLabel(d time.Duration) string {
	if d >= time.Minute {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return d.String()
}

// OverviewFooter is the line under the tiles: counts, plus the stale-data
// banner when the admin API stopped answering.
func OverviewFooter(width int, snap poller.Snapshot, lastGoodAt, now time.Time) string {
	parts := []string{}
	if snap.Health != nil {
		parts = append(parts, fmt.Sprintf("nodes %d/%d connected", snap.Health.ConnectedNodes, snap.Health.KnownNodes))
	}
	if snap.Buckets != nil || snap.Keys != nil {
		parts = append(parts, fmt.Sprintf("buckets %d · keys %d", len(snap.Buckets), len(snap.Keys)))
	}
	line := style.Dim.Render(" " + strings.Join(parts, "   "))
	if snap.ClusterErr != nil {
		line = style.Err.Render(" ✖ " + TruncateErr(snap.ClusterErr, 80))
		if !lastGoodAt.IsZero() {
			line += style.Dim.Render(fmt.Sprintf(" · showing data as of %s (%s ago)", lastGoodAt.Format("15:04:05"), relativeDuration(now.Sub(lastGoodAt))))
		}
	}
	return fitLine(width, line)
}

// growingFor reports whether a series has been above zero and not
// falling for the last minute.
func growingFor(h *history.Set, name string, now time.Time) bool {
	pts := h.Window(name, now, time.Minute)
	if len(pts) < 2 || now.Sub(pts[0].At) < 50*time.Second {
		return false // not a minute of history yet
	}
	for _, p := range pts {
		if !(p.V > 0) { // NaN or zero
			return false
		}
	}
	return pts[len(pts)-1].V >= pts[0].V
}

// ResyncGrowing is the RESYNC tile's warning condition, for events.
func ResyncGrowing(h *history.Set, now time.Time) bool { return growingFor(h, sResyncQ, now) }
