package metrics

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDeriveFirstScrape(t *testing.T) {
	st := Derive(nil, loadFixture(t))
	if st.IntervalSeconds != nil || st.S3.ReqPerSec != nil || st.S3.P95 != nil || st.Blocks.WriteBytesPerSec != nil {
		t.Errorf("first scrape has rates: %+v", st)
	}
	if st.Version != "v2.6.0" || st.Cluster.Healthy == nil || !*st.Cluster.Healthy || *st.Cluster.PartitionsQuorum != 256 {
		t.Errorf("gauges: version=%q cluster=%+v", st.Version, st.Cluster)
	}
	if len(st.LayoutNodes) != 1 || !st.LayoutNodes[0].Connected || st.LayoutNodes[0].Zone != "dc1" || st.LayoutNodes[0].CapacityBytes != 107374182400 {
		t.Errorf("layout nodes = %+v", st.LayoutNodes)
	}
	if len(st.Disk) != 2 || st.Disk[0].Name != "data" || st.Disk[0].TotalBytes != 2098427068416 {
		t.Errorf("disk = %+v", st.Disk)
	}
	if len(st.S3.Endpoints) != 3 || st.S3.Endpoints[2].Name != "PutObject" || st.S3.Endpoints[2].Total != 1 {
		t.Errorf("endpoints = %+v", st.S3.Endpoints)
	}
	if len(st.Tables) != 12 || len(st.RPC) == 0 {
		t.Errorf("tables=%d rpc=%d", len(st.Tables), len(st.RPC))
	}
	// Nil pointers must serialise as null, not 0.
	b, _ := json.Marshal(st)
	if !strings.Contains(string(b), `"reqPerSec":null`) || !strings.Contains(string(b), `"intervalSeconds":null`) {
		t.Errorf("JSON lacks nulls: %s", b[:200])
	}
}

const prevText = `# TYPE api_s3_request_counter counter
api_s3_request_counter{api_endpoint="GetObject"} 10
# TYPE api_s3_request_duration histogram
api_s3_request_duration_bucket{api_endpoint="GetObject",le="0.01"} 10
api_s3_request_duration_bucket{api_endpoint="GetObject",le="0.1"} 10
api_s3_request_duration_bucket{api_endpoint="GetObject",le="+Inf"} 10
api_s3_request_duration_sum{api_endpoint="GetObject"} 0.05
api_s3_request_duration_count{api_endpoint="GetObject"} 10
`

// 2s later: 20 more GETs, all between 10ms and 100ms; 2 errors (the
// error counter didn't exist before); still no block I/O.
const curText = `# TYPE api_s3_request_counter counter
api_s3_request_counter{api_endpoint="GetObject"} 30
# TYPE api_s3_error_counter counter
api_s3_error_counter{api_endpoint="GetObject"} 2
# TYPE api_s3_request_duration histogram
api_s3_request_duration_bucket{api_endpoint="GetObject",le="0.01"} 10
api_s3_request_duration_bucket{api_endpoint="GetObject",le="0.1"} 30
api_s3_request_duration_bucket{api_endpoint="GetObject",le="+Inf"} 30
api_s3_request_duration_sum{api_endpoint="GetObject"} 1.05
api_s3_request_duration_count{api_endpoint="GetObject"} 30
`

func parseAt(t *testing.T, text string, at time.Time) *Sample {
	t.Helper()
	s, err := Parse(strings.NewReader(text), at)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDeriveRates(t *testing.T) {
	t0 := time.Unix(1000, 0)
	st := Derive(parseAt(t, prevText, t0), parseAt(t, curText, t0.Add(2*time.Second)))
	eq := func(name string, got *float64, want float64) {
		t.Helper()
		if got == nil || *got < want-1e-9 || *got > want+1e-9 {
			t.Errorf("%s = %v, want %v", name, deref(got), want)
		}
	}
	eq("interval", st.IntervalSeconds, 2)
	eq("req/s", st.S3.ReqPerSec, 10)
	eq("err/s", st.S3.ErrPerSec, 1)
	// The interval's 20 observations all fall in (0.01, 0.1]: p50 is the
	// midpoint, not dragged down by the 10 fast ones from before.
	eq("p50", st.S3.P50, 0.055)
	eq("block write/s (none yet)", st.Blocks.WriteBytesPerSec, 0)
	if st.Blocks.WriteP95 != nil {
		t.Errorf("block write p95 = %v, want nil", *st.Blocks.WriteP95)
	}
	if st.Restarted {
		t.Error("restart reported")
	}
	if ep := st.S3.Endpoints[0]; ep.Total != 30 || ep.Errors != 2 {
		t.Errorf("endpoint = %+v", ep)
	}

	// Counters going down means Garage restarted.
	again := Derive(parseAt(t, curText, t0), parseAt(t, prevText, t0.Add(2*time.Second)))
	if !again.Restarted {
		t.Error("restart not detected")
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}
