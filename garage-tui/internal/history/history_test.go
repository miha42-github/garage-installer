package history

import (
	"math"
	"strings"
	"testing"
	"time"
)

func f(v float64) *float64 { return &v }

func TestSeriesKeepsFifteenMinutes(t *testing.T) {
	var s Series
	t0 := time.Unix(0, 0)
	for i := 0; i <= 20*60; i += 2 {
		s.Add(t0.Add(time.Duration(i)*time.Second), f(float64(i)))
	}
	now := t0.Add(20 * time.Minute)
	all := s.Window(now, time.Hour)
	if got := now.Sub(all[0].At); got > Keep {
		t.Errorf("oldest point is %v old, keep is %v", got, Keep)
	}
	if w := s.Window(now, time.Minute); len(w) != 31 || w[0].V != 1140 {
		t.Errorf("1m window = %d points from %v", len(w), w[0].V)
	}
}

func TestSummarize(t *testing.T) {
	t0 := time.Unix(0, 0)
	var s Series
	s.Add(t0, f(2))
	s.Add(t0.Add(time.Second), nil)
	s.Add(t0.Add(2*time.Second), f(4))
	sum := Summarize(s.Window(t0.Add(2*time.Second), time.Minute))
	if !sum.HasLast || sum.Last != 4 || sum.Avg != 3 || sum.Max != 4 || sum.N != 2 {
		t.Errorf("summary = %+v", sum)
	}
	s.Add(t0.Add(3*time.Second), nil)
	if sum := Summarize(s.Window(t0.Add(3*time.Second), time.Minute)); sum.HasLast {
		t.Error("a gap as the latest point still reports a last value")
	}
	if sum := Summarize(nil); sum.N != 0 || sum.HasLast {
		t.Errorf("empty = %+v", sum)
	}
}

func TestSparkline(t *testing.T) {
	t0 := time.Unix(0, 0)
	pts := []Point{
		{t0.Add(0 * time.Second), 0},
		{t0.Add(2 * time.Second), 4},
		{t0.Add(4 * time.Second), math.NaN()},
		{t0.Add(6 * time.Second), 8},
	}
	// 8 s window, 4 columns of 2 s: values 0, 4, gap, 8 → one row.
	got := Sparkline(pts, t0.Add(8*time.Second), 8*time.Second, 4, 1, 0)
	if len(got) != 1 || got[0] != "▁▄ █" {
		t.Errorf("1 row = %q", got)
	}
	two := Sparkline(pts, t0.Add(8*time.Second), 8*time.Second, 4, 2, 0)
	if strings.Join(two, "|") != "   █|▁█ █" {
		t.Errorf("2 rows = %q", two)
	}
	// A fixed top (e.g. 100 %) doesn't rescale to the window's max.
	if got := Sparkline(pts, t0.Add(8*time.Second), 8*time.Second, 4, 1, 16); got[0] != "▁▂ ▄" {
		t.Errorf("fixed top = %q", got)
	}
	if got := Sparkline(nil, t0, time.Minute, 5, 1, 0); got[0] != "     " {
		t.Errorf("no data = %q", got)
	}
}

func TestSet(t *testing.T) {
	h := NewSet()
	h.Add("a", time.Unix(1, 0), f(1))
	if len(h.Window("a", time.Unix(2, 0), time.Minute)) != 1 || h.Window("b", time.Unix(2, 0), time.Minute) != nil {
		t.Error("set lookup")
	}
}
