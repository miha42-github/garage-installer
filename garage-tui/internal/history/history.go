// Package history keeps a few minutes of each monitored value in memory
// (docs/plans/PHASE_4_GARAGE_INSTALLER.md §3.4) and draws sparklines from it. Nothing
// is written to disk: for long-term history, point a real Prometheus at
// Garage's /metrics.
package history

import (
	"math"
	"strings"
	"time"
)

// Keep is how much history each series holds.
const Keep = 15 * time.Minute

// Point is one value; NaN marks a poll that had no value (a gap).
type Point struct {
	At time.Time
	V  float64
}

// Series is one value over time, oldest first.
type Series struct {
	pts []Point
}

// Add appends a value (nil = gap) and drops points older than Keep.
func (s *Series) Add(at time.Time, v *float64) {
	val := math.NaN()
	if v != nil {
		val = *v
	}
	s.pts = append(s.pts, Point{At: at, V: val})
	cut := 0
	for cut < len(s.pts) && at.Sub(s.pts[cut].At) > Keep {
		cut++
	}
	if cut > 0 {
		s.pts = append(s.pts[:0], s.pts[cut:]...)
	}
}

// Window returns the points within d before now (shares storage; don't
// modify).
func (s *Series) Window(now time.Time, d time.Duration) []Point {
	i := 0
	for i < len(s.pts) && now.Sub(s.pts[i].At) > d {
		i++
	}
	return s.pts[i:]
}

// Summary is last/avg/max of the known values in a window.
type Summary struct {
	Last, Avg, Max float64
	HasLast        bool // the most recent point has a value
	N              int  // known values
}

// Summarize ignores gaps for avg/max; HasLast is false when the most
// recent poll had no value, so the UI shows "–" rather than a stale one.
func Summarize(pts []Point) Summary {
	var s Summary
	sum := 0.0
	for _, p := range pts {
		if math.IsNaN(p.V) {
			continue
		}
		if s.N == 0 || p.V > s.Max {
			s.Max = p.V
		}
		sum += p.V
		s.N++
	}
	if s.N > 0 {
		s.Avg = sum / float64(s.N)
	}
	if n := len(pts); n > 0 && !math.IsNaN(pts[n-1].V) {
		s.Last, s.HasLast = pts[n-1].V, true
	}
	return s
}

// Set is a group of named series fed from the same polls.
type Set struct {
	series map[string]*Series
}

// NewSet makes an empty set.
func NewSet() *Set { return &Set{series: map[string]*Series{}} }

// Add records v under name.
func (h *Set) Add(name string, at time.Time, v *float64) {
	s, ok := h.series[name]
	if !ok {
		s = &Series{}
		h.series[name] = s
	}
	s.Add(at, v)
}

// Window is Series.Window by name; nil if the series doesn't exist.
func (h *Set) Window(name string, now time.Time, d time.Duration) []Point {
	if s, ok := h.series[name]; ok {
		return s.Window(now, d)
	}
	return nil
}

var blocks = []rune(" ▁▂▃▄▅▆▇█")

// Sparkline draws pts across [now-d, now] as rows×width cells of block
// characters, scaled so top equals the full height (top <= 0 scales to
// the window's max). Each column shows the highest value that fell in
// its time slice; columns with no value are blank, so gaps and the time
// before the first poll stay visibly empty. Rows are returned top first.
func Sparkline(pts []Point, now time.Time, d time.Duration, width, rows int, top float64) []string {
	if width < 1 || rows < 1 {
		return nil
	}
	cols := make([]float64, width)
	for i := range cols {
		cols[i] = math.NaN()
	}
	start := now.Add(-d)
	for _, p := range pts {
		if math.IsNaN(p.V) || p.At.Before(start) {
			continue
		}
		c := int(float64(p.At.Sub(start)) / float64(d) * float64(width))
		if c >= width {
			c = width - 1
		}
		if c < 0 {
			c = 0
		}
		if math.IsNaN(cols[c]) || p.V > cols[c] {
			cols[c] = p.V
		}
	}
	if top <= 0 {
		for _, v := range cols {
			if !math.IsNaN(v) && v > top {
				top = v
			}
		}
	}
	levels := rows * 8
	out := make([][]rune, rows)
	for r := range out {
		out[r] = []rune(strings.Repeat(" ", width))
	}
	for c, v := range cols {
		if math.IsNaN(v) {
			continue
		}
		lvl := 1 // a known value always shows at least a sliver
		if top > 0 {
			lvl = int(math.Round(v / top * float64(levels)))
		}
		lvl = max(1, min(lvl, levels))
		for r := 0; r < rows; r++ {
			// r = 0 is the top row; bottom row fills first.
			fill := lvl - (rows-1-r)*8
			out[r][c] = blocks[max(0, min(fill, 8))]
		}
	}
	lines := make([]string, rows)
	for r := range out {
		lines[r] = string(out[r])
	}
	return lines
}
