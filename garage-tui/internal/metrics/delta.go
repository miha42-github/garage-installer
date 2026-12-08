package metrics

import (
	"math"
	"sort"
	"strconv"
)

// Bucket is one cumulative histogram bucket: Count observations <= LE.
type Bucket struct {
	LE    float64
	Count float64
}

// Histogram is a histogram's state, summed over every series matching a
// label filter (so "all S3 endpoints" is one histogram).
type Histogram struct {
	Buckets []Bucket // sorted by LE, last is +Inf
	Sum     float64
	Count   float64
}

// Histogram collects the family's buckets matching want. ok is false if
// the family has no series.
func (s *Sample) Histogram(name string, want Labels) (Histogram, bool) {
	f, ok := s.Families[name]
	if !ok {
		return Histogram{}, false
	}
	byLE := map[float64]float64{}
	var h Histogram
	found := false
	for _, se := range f.Series {
		if !se.Labels.Matches(want) {
			continue
		}
		switch se.Name {
		case name + "_bucket":
			le, err := parseFloat(se.Labels["le"])
			if err != nil {
				continue
			}
			byLE[le] += se.Value
			found = true
		case name + "_sum":
			h.Sum += se.Value
		case name + "_count":
			h.Count += se.Value
		}
	}
	if !found {
		return Histogram{}, false
	}
	for le, c := range byLE {
		h.Buckets = append(h.Buckets, Bucket{LE: le, Count: c})
	}
	sort.Slice(h.Buckets, func(i, j int) bool { return h.Buckets[i].LE < h.Buckets[j].LE })
	return h, true
}

// Sub returns h - prev: the observations made between two scrapes.
// reset is true if any count went down (Garage restarted); the result
// is then h itself, i.e. everything since the restart.
func (h Histogram) Sub(prev Histogram) (d Histogram, reset bool) {
	if h.Count < prev.Count {
		return h, true
	}
	old := map[float64]float64{}
	for _, b := range prev.Buckets {
		old[b.LE] = b.Count
	}
	d = Histogram{Sum: h.Sum - prev.Sum, Count: h.Count - prev.Count}
	for _, b := range h.Buckets {
		c := b.Count - old[b.LE]
		if c < 0 {
			return h, true
		}
		d.Buckets = append(d.Buckets, Bucket{LE: b.LE, Count: c})
	}
	return d, false
}

// Quantile estimates the q-quantile (0..1) the way Prometheus's
// histogram_quantile does: find the bucket the rank falls in and
// interpolate linearly inside it. ok is false when there are no
// observations. If the rank falls in the +Inf bucket, the highest
// finite bound is returned, since nothing better is known.
func (h Histogram) Quantile(q float64) (float64, bool) {
	if len(h.Buckets) == 0 || q < 0 || q > 1 {
		return 0, false
	}
	total := h.Buckets[len(h.Buckets)-1].Count
	if total <= 0 {
		return 0, false
	}
	rank := q * total
	lower, below := 0.0, 0.0
	for i, b := range h.Buckets {
		if b.Count >= rank {
			if math.IsInf(b.LE, 1) {
				if i == 0 {
					return 0, false
				}
				return h.Buckets[i-1].LE, true
			}
			inBucket := b.Count - below
			if inBucket <= 0 {
				return b.LE, true
			}
			return lower + (b.LE-lower)*(rank-below)/inBucket, true
		}
		lower, below = b.LE, b.Count
	}
	return lower, true
}

// Mean is Sum/Count, ok false with no observations.
func (h Histogram) Mean() (float64, bool) {
	if h.Count <= 0 {
		return 0, false
	}
	return h.Sum / h.Count, true
}

// Rate is the per-second increase of a counter (summed over series
// matching want) between prev and cur. ok is false if the counter is
// missing from cur or the scrapes aren't in order. reset is true when
// the counter went down (Garage restarted), and the rate is then
// computed from zero.
//
// A counter missing from prev but present in cur was created between
// the scrapes (Garage creates series on first use), so it counts from 0.
func Rate(prev, cur *Sample, name string, want Labels) (rate float64, ok, reset bool) {
	c, ok := cur.Sum(name, want)
	if !ok || prev == nil {
		return 0, false, false
	}
	dt := cur.At.Sub(prev.At).Seconds()
	if dt <= 0 {
		return 0, false, false
	}
	p, _ := prev.Sum(name, want)
	if c < p {
		return c / dt, true, true
	}
	return (c - p) / dt, true, false
}

// FormatLE renders a bucket bound the way the exposition does, for
// tests and debugging.
func FormatLE(le float64) string {
	if math.IsInf(le, 1) {
		return "+Inf"
	}
	return strconv.FormatFloat(le, 'g', -1, 64)
}
