package metrics

import (
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

// testdata/garage-v2.6.0-single.txt is a real scrape of linux-node
// right after a garage-tui install (smoke test only), node ID replaced.
func loadFixture(t *testing.T) *Sample {
	t.Helper()
	f, err := os.Open("testdata/garage-v2.6.0-single.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, err := Parse(f, time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestParseGarageFixture(t *testing.T) {
	s := loadFixture(t)
	if got := len(s.Families); got != 35 {
		t.Errorf("families = %d, want 35", got)
	}
	types := map[string]string{
		"api_s3_request_counter":  "counter",
		"api_s3_request_duration": "histogram",
		"cluster_healthy":         "gauge",
		"rpc_duration":            "histogram",
	}
	for name, want := range types {
		if f := s.Families[name]; f == nil || f.Type != want {
			t.Errorf("%s: type %v, want %s", name, f, want)
		}
	}
	// Histogram sub-series must fold into their family, not become their own.
	for _, bad := range []string{"api_s3_request_duration_bucket", "rpc_duration_count", "table_put_request_duration_sum"} {
		if _, ok := s.Families[bad]; ok {
			t.Errorf("%s parsed as its own family", bad)
		}
	}
	if v, ok := s.Value("cluster_partitions_quorum", nil); !ok || v != 256 {
		t.Errorf("cluster_partitions_quorum = %v %v", v, ok)
	}
	if v, ok := s.Value("garage_local_disk_total", Labels{"volume": "data"}); !ok || v != 2098427068416 {
		t.Errorf("disk total = %v %v", v, ok)
	}
	if v, ok := s.Value("cluster_layout_node_connected", Labels{"id": "00000000000000a1", "role_zone": "dc1"}); !ok || v != 1 {
		t.Errorf("node connected = %v %v", v, ok)
	}
	if v, ok := s.Sum("api_s3_request_counter", nil); !ok || v != 3 {
		t.Errorf("S3 requests = %v %v, want 3", v, ok)
	}
	if got := strings.Join(s.LabelValues("api_s3_request_counter", "api_endpoint"), ","); got != "DeleteObject,GetObject,PutObject" {
		t.Errorf("endpoints = %s", got)
	}
	if v, ok := s.Value("garage_build_info", Labels{"version": "v2.6.0"}); !ok || v != 1 {
		t.Errorf("build info = %v %v", v, ok)
	}
	// Created on first use: no errors yet, and the smoke object was small
	// enough to be stored inline, so no block I/O.
	for _, absent := range []string{"api_s3_error_counter", "block_bytes_written", "block_bytes_read", "rpc_timeout_counter"} {
		if s.Has(absent) {
			t.Errorf("%s unexpectedly present", absent)
		}
	}

	h, ok := s.Histogram("api_s3_request_duration", Labels{"api_endpoint": "PutObject"})
	if !ok || h.Count != 1 || len(h.Buckets) != 34 || !math.IsInf(h.Buckets[33].LE, 1) {
		t.Fatalf("PutObject histogram = %+v %v", h, ok)
	}
	// The one PutObject took 4.9ms: bucket (0.003, 0.005], midpoint 0.004.
	if q, ok := h.Quantile(0.5); !ok || math.Abs(q-0.004) > 1e-9 {
		t.Errorf("p50 = %v %v, want 0.004", q, ok)
	}
	all, _ := s.Histogram("api_s3_request_duration", nil)
	if all.Count != 3 {
		t.Errorf("all-endpoint count = %v, want 3", all.Count)
	}
}

func TestParseEdgeCases(t *testing.T) {
	in := `# HELP odd_count A gauge whose name ends in _count.
# TYPE odd_count gauge
odd_count 7
# TYPE esc gauge
esc{path="a\"b\\c\nd",x="1"} 2.5 1712345678000
bare 3
inf{le="+Inf"} +Inf
`
	s, err := Parse(strings.NewReader(in), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := s.Value("odd_count", nil); !ok || v != 7 {
		t.Errorf("odd_count = %v %v", v, ok)
	}
	if v, ok := s.Value("esc", Labels{"path": "a\"b\\c\nd"}); !ok || v != 2.5 {
		t.Errorf("escaped labels: %v %v %+v", v, ok, s.Families["esc"])
	}
	if f := s.Families["bare"]; f == nil || f.Type != "untyped" {
		t.Errorf("bare = %+v", f)
	}
	if v, _ := s.Value("inf", nil); !math.IsInf(v, 1) {
		t.Errorf("inf = %v", v)
	}
	for _, bad := range []string{"novalue\n", `x{a="1" 2` + "\n", `x{a=1} 2` + "\n", "x abc\n"} {
		if _, err := Parse(strings.NewReader(bad), time.Now()); err == nil {
			t.Errorf("Parse(%q) succeeded", bad)
		}
	}
}

func hist(les []float64, counts []float64, sum float64) Histogram {
	h := Histogram{Sum: sum, Count: counts[len(counts)-1]}
	for i := range les {
		h.Buckets = append(h.Buckets, Bucket{LE: les[i], Count: counts[i]})
	}
	return h
}

func TestQuantile(t *testing.T) {
	inf := math.Inf(1)
	h := hist([]float64{0.1, 0.2, 0.4, inf}, []float64{10, 50, 90, 100}, 25)
	cases := []struct{ q, want float64 }{
		{0.05, 0.05}, // rank 5 of 10 in (0, 0.1]
		{0.5, 0.2},   // rank 50 ends exactly at 0.2
		{0.7, 0.3},   // rank 70: halfway through (0.2, 0.4]
		{0.99, 0.4},  // in +Inf: highest finite bound
	}
	for _, c := range cases {
		if got, ok := h.Quantile(c.q); !ok || math.Abs(got-c.want) > 1e-9 {
			t.Errorf("Quantile(%v) = %v %v, want %v", c.q, got, ok, c.want)
		}
	}
	if _, ok := (Histogram{Buckets: []Bucket{{inf, 0}}}).Quantile(0.5); ok {
		t.Error("empty histogram gave a quantile")
	}
	if m, ok := h.Mean(); !ok || m != 0.25 {
		t.Errorf("mean = %v", m)
	}
}

func TestHistogramSub(t *testing.T) {
	inf := math.Inf(1)
	prev := hist([]float64{0.1, inf}, []float64{4, 5}, 1)
	cur := hist([]float64{0.1, inf}, []float64{6, 9}, 3)
	d, reset := cur.Sub(prev)
	if reset || d.Count != 4 || d.Sum != 2 || d.Buckets[0].Count != 2 || d.Buckets[1].Count != 4 {
		t.Errorf("Sub = %+v reset=%v", d, reset)
	}
	restarted := hist([]float64{0.1, inf}, []float64{1, 1}, 0.05)
	if d, reset := restarted.Sub(prev); !reset || d.Count != 1 {
		t.Errorf("restart: %+v reset=%v", d, reset)
	}
}

func TestRate(t *testing.T) {
	at := time.Unix(1000, 0)
	mk := func(t0 time.Time, body string) *Sample {
		s, err := Parse(strings.NewReader("# TYPE c counter\n"+body), t0)
		if err != nil {
			panic(err)
		}
		return s
	}
	prev := mk(at, "c{e=\"a\"} 10\nc{e=\"b\"} 5\n")
	cur := mk(at.Add(2*time.Second), "c{e=\"a\"} 20\nc{e=\"b\"} 9\n")
	if r, ok, reset := Rate(prev, cur, "c", nil); !ok || reset || r != 7 {
		t.Errorf("rate all = %v %v %v, want 7", r, ok, reset)
	}
	if r, ok, _ := Rate(prev, cur, "c", Labels{"e": "a"}); !ok || r != 5 {
		t.Errorf("rate a = %v %v, want 5", r, ok)
	}
	// Created between scrapes: counts from zero.
	empty := mk(at, "")
	if r, ok, _ := Rate(empty, cur, "c", Labels{"e": "b"}); !ok || r != 4.5 {
		t.Errorf("new series rate = %v %v, want 4.5", r, ok)
	}
	// Garage restarted: counter went down.
	after := mk(at.Add(2*time.Second), "c{e=\"a\"} 4\nc{e=\"b\"} 0\n")
	if r, ok, reset := Rate(prev, after, "c", nil); !ok || !reset || r != 2 {
		t.Errorf("reset rate = %v %v %v, want 2 reset", r, ok, reset)
	}
	if _, ok, _ := Rate(prev, cur, "missing", nil); ok {
		t.Error("rate of a missing counter reported ok")
	}
	if _, ok, _ := Rate(cur, prev, "c", nil); ok {
		t.Error("out-of-order scrapes reported ok")
	}
}

// testdata/garage-v2.1.0-dual.txt is a real scrape of legacy-node-1 (the
// legacy 2-node cluster, Garage v2.1.0), node IDs replaced: e1 is
// legacy-node-1, c1 is legacy-node-2.
func TestParseLegacyDualFixture(t *testing.T) {
	f, err := os.Open("testdata/garage-v2.1.0-dual.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, err := Parse(f, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := len(s.Families); got != 46 {
		t.Errorf("families = %d, want 46", got)
	}
	if v, ok := s.Value("cluster_connected_nodes", nil); !ok || v != 2 {
		t.Errorf("connected nodes = %v %v", v, ok)
	}
	// Garage's own view of legacy-node-2, available even when SSH to it isn't.
	if v, ok := s.Value("cluster_layout_node_connected", Labels{"id": "00000000000000c1"}); !ok || v != 1 {
		t.Errorf("legacy-node-2 connected = %v %v", v, ok)
	}
	if got := s.LabelValues("rpc_duration", "to"); len(got) != 2 {
		t.Errorf("rpc peers = %v", got)
	}
	if h, ok := s.Histogram("rpc_duration", Labels{"from": "00000000000000e1", "to": "00000000000000c1"}); !ok || h.Count == 0 {
		t.Errorf("legacy1→legacy2 RPC histogram = %+v %v", h, ok)
	}
}
