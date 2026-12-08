package metrics

import (
	"context"
	"sort"
	"strconv"
	"sync"
	"time"
)

// NodeStats is what one node's /metrics says, digested: gauges as they
// are, counters as per-second rates over the last poll interval, and
// histograms as percentiles of the observations made in that interval.
// It's the model behind the Monitor screens and `monitor --json`.
//
// Pointers are nil when there is nothing to report, so JSON shows null
// rather than a misleading 0: rates on the first poll (no previous
// scrape yet), percentiles when nothing was observed in the interval,
// gauges the node doesn't export. A counter that doesn't exist yet
// (Garage creates them on first use, PHASE_4 §10) means "none so far", so
// its rate is 0 once there's a previous scrape.
type NodeStats struct {
	At              time.Time `json:"at"`
	IntervalSeconds *float64  `json:"intervalSeconds"`
	// Restarted is true when counters went down since the last scrape:
	// Garage restarted, and rates count from the restart.
	Restarted         bool     `json:"restarted"`
	Version           string   `json:"version,omitempty"`
	ReplicationFactor *float64 `json:"replicationFactor"`

	Cluster     ClusterGauges `json:"cluster"`
	LayoutNodes []LayoutNode  `json:"layoutNodes"`
	Disk        []Volume      `json:"disk"`
	Blocks      BlockStats    `json:"blocks"`
	S3          APIStats      `json:"s3"`
	RPC         []PeerStats   `json:"rpc"`
	Tables      []TableStats  `json:"tables"`
}

// ClusterGauges is the node's view of the cluster.
type ClusterGauges struct {
	Healthy          *bool    `json:"healthy"`
	Available        *bool    `json:"available"`
	ConnectedNodes   *float64 `json:"connectedNodes"`
	KnownNodes       *float64 `json:"knownNodes"`
	StorageNodes     *float64 `json:"storageNodes"`
	StorageNodesOK   *float64 `json:"storageNodesOk"`
	Partitions       *float64 `json:"partitions"`
	PartitionsQuorum *float64 `json:"partitionsQuorum"`
	PartitionsAllOK  *float64 `json:"partitionsAllOk"`
}

// LayoutNode is one layout member as this node sees it. This is Garage's
// own connectivity, independent of whether we can SSH to that node.
type LayoutNode struct {
	ID                  string  `json:"id"`
	Zone                string  `json:"zone"`
	CapacityBytes       float64 `json:"capacityBytes"`
	Gateway             bool    `json:"gateway"`
	Connected           bool    `json:"connected"`
	DisconnectedSeconds float64 `json:"disconnectedSeconds"`
}

// Volume is free/total space of the data or metadata volume.
type Volume struct {
	Name       string  `json:"name"`
	AvailBytes float64 `json:"availBytes"`
	TotalBytes float64 `json:"totalBytes"`
}

// BlockStats covers block storage and replication.
type BlockStats struct {
	ResyncQueue   *float64 `json:"resyncQueue"`
	ResyncErrored *float64 `json:"resyncErrored"`
	RCSize        *float64 `json:"refcountSize"`
	// Disk bytes, after Garage's deduplication: not the same as bytes
	// uploaded over S3.
	ReadBytesPerSec  *float64 `json:"readBytesPerSec"`
	WriteBytesPerSec *float64 `json:"writeBytesPerSec"`
	ReadP95          *float64 `json:"readP95Seconds"`
	WriteP95         *float64 `json:"writeP95Seconds"`
}

// APIStats is the S3 API, total and per endpoint.
type APIStats struct {
	ReqPerSec *float64        `json:"reqPerSec"`
	ErrPerSec *float64        `json:"errPerSec"`
	P50       *float64        `json:"p50Seconds"`
	P95       *float64        `json:"p95Seconds"`
	P99       *float64        `json:"p99Seconds"`
	Endpoints []EndpointStats `json:"endpoints"`
}

// EndpointStats is one S3 endpoint (GetObject, PutObject, …).
type EndpointStats struct {
	Name      string   `json:"name"`
	Total     float64  `json:"total"`
	Errors    float64  `json:"errors"`
	ReqPerSec *float64 `json:"reqPerSec"`
	ErrPerSec *float64 `json:"errPerSec"`
	P50       *float64 `json:"p50Seconds"`
	P95       *float64 `json:"p95Seconds"`
}

// PeerStats is RPC traffic from one node to another, all RPC endpoints
// together.
type PeerStats struct {
	From           string   `json:"from"`
	To             string   `json:"to"`
	Total          float64  `json:"total"`
	ReqPerSec      *float64 `json:"reqPerSec"`
	TimeoutsPerSec *float64 `json:"timeoutsPerSec"`
	P95            *float64 `json:"p95Seconds"`
}

// TableStats is one of Garage's internal metadata tables.
type TableStats struct {
	Name        string   `json:"name"`
	Items       *float64 `json:"items"`
	GetPerSec   *float64 `json:"getPerSec"`
	PutPerSec   *float64 `json:"putPerSec"`
	InsertQueue *float64 `json:"insertQueue"`
	GCQueue     *float64 `json:"gcQueue"`
	MerkleQueue *float64 `json:"merkleQueue"`
}

func ptr(v float64) *float64 { return &v }

func gauge(s *Sample, name string, want Labels) *float64 {
	if v, ok := s.Value(name, want); ok {
		return ptr(v)
	}
	return nil
}

func flag(s *Sample, name string) *bool {
	if v, ok := s.Value(name, nil); ok {
		b := v != 0
		return &b
	}
	return nil
}

// Derive digests cur, using prev (may be nil) for rates and interval
// percentiles.
func Derive(prev, cur *Sample) NodeStats {
	st := NodeStats{At: cur.At, LayoutNodes: []LayoutNode{}, Disk: []Volume{}, RPC: []PeerStats{}, Tables: []TableStats{}}
	if prev != nil && cur.At.After(prev.At) {
		st.IntervalSeconds = ptr(cur.At.Sub(prev.At).Seconds())
	} else {
		prev = nil
	}

	// rate: nil without a previous scrape; 0 for a counter not created yet.
	rate := func(name string, want Labels) *float64 {
		if prev == nil {
			return nil
		}
		r, ok, reset := Rate(prev, cur, name, want)
		if reset {
			st.Restarted = true
		}
		if !ok {
			return ptr(0)
		}
		return &r
	}
	quant := func(name string, want Labels, q float64) *float64 {
		h, ok := cur.Histogram(name, want)
		if !ok || prev == nil {
			return nil
		}
		if ph, ok := prev.Histogram(name, want); ok {
			var reset bool
			if h, reset = h.Sub(ph); reset {
				st.Restarted = true
			}
		}
		if v, ok := h.Quantile(q); ok {
			return &v
		}
		return nil
	}

	if f := cur.Families["garage_build_info"]; f != nil && len(f.Series) > 0 {
		st.Version = f.Series[0].Labels["version"]
	}
	st.ReplicationFactor = gauge(cur, "garage_replication_factor", nil)

	st.Cluster = ClusterGauges{
		Healthy:          flag(cur, "cluster_healthy"),
		Available:        flag(cur, "cluster_available"),
		ConnectedNodes:   gauge(cur, "cluster_connected_nodes", nil),
		KnownNodes:       gauge(cur, "cluster_known_nodes", nil),
		StorageNodes:     gauge(cur, "cluster_storage_nodes", nil),
		StorageNodesOK:   gauge(cur, "cluster_storage_nodes_ok", nil),
		Partitions:       gauge(cur, "cluster_partitions", nil),
		PartitionsQuorum: gauge(cur, "cluster_partitions_quorum", nil),
		PartitionsAllOK:  gauge(cur, "cluster_partitions_all_ok", nil),
	}

	if f := cur.Families["cluster_layout_node_connected"]; f != nil {
		for _, se := range f.Series {
			capb, _ := strconv.ParseFloat(se.Labels["role_capacity"], 64)
			n := LayoutNode{ID: se.Labels["id"], Zone: se.Labels["role_zone"], CapacityBytes: capb,
				Gateway: se.Labels["role_gateway"] == "1", Connected: se.Value != 0}
			if d, ok := cur.Value("cluster_layout_node_disconnected_time", Labels{"id": n.ID}); ok {
				n.DisconnectedSeconds = d
			}
			st.LayoutNodes = append(st.LayoutNodes, n)
		}
		sort.Slice(st.LayoutNodes, func(i, j int) bool { return st.LayoutNodes[i].ID < st.LayoutNodes[j].ID })
	}

	for _, vol := range cur.LabelValues("garage_local_disk_total", "volume") {
		t, _ := cur.Value("garage_local_disk_total", Labels{"volume": vol})
		a, _ := cur.Value("garage_local_disk_avail", Labels{"volume": vol})
		st.Disk = append(st.Disk, Volume{Name: vol, AvailBytes: a, TotalBytes: t})
	}

	st.Blocks = BlockStats{
		ResyncQueue:      gauge(cur, "block_resync_queue_length", nil),
		ResyncErrored:    gauge(cur, "block_resync_errored_blocks", nil),
		RCSize:           gauge(cur, "block_rc_size", nil),
		ReadBytesPerSec:  rate("block_bytes_read", nil),
		WriteBytesPerSec: rate("block_bytes_written", nil),
		ReadP95:          quant("block_read_duration", nil, 0.95),
		WriteP95:         quant("block_write_duration", nil, 0.95),
	}

	st.S3 = APIStats{
		ReqPerSec: rate("api_s3_request_counter", nil),
		ErrPerSec: rate("api_s3_error_counter", nil),
		P50:       quant("api_s3_request_duration", nil, 0.50),
		P95:       quant("api_s3_request_duration", nil, 0.95),
		P99:       quant("api_s3_request_duration", nil, 0.99),
		Endpoints: []EndpointStats{},
	}
	for _, ep := range cur.LabelValues("api_s3_request_counter", "api_endpoint") {
		l := Labels{"api_endpoint": ep}
		total, _ := cur.Sum("api_s3_request_counter", l)
		errs, _ := cur.Sum("api_s3_error_counter", l)
		st.S3.Endpoints = append(st.S3.Endpoints, EndpointStats{
			Name: ep, Total: total, Errors: errs,
			ReqPerSec: rate("api_s3_request_counter", l),
			ErrPerSec: rate("api_s3_error_counter", l),
			P50:       quant("api_s3_request_duration", l, 0.50),
			P95:       quant("api_s3_request_duration", l, 0.95),
		})
	}

	if f := cur.Families["rpc_request_counter"]; f != nil {
		type pair struct{ from, to string }
		seen := map[pair]bool{}
		var pairs []pair
		for _, se := range f.Series {
			p := pair{se.Labels["from"], se.Labels["to"]}
			if !seen[p] {
				seen[p] = true
				pairs = append(pairs, p)
			}
		}
		sort.Slice(pairs, func(i, j int) bool {
			if pairs[i].from != pairs[j].from {
				return pairs[i].from < pairs[j].from
			}
			return pairs[i].to < pairs[j].to
		})
		for _, p := range pairs {
			l := Labels{"from": p.from, "to": p.to}
			total, _ := cur.Sum("rpc_request_counter", l)
			st.RPC = append(st.RPC, PeerStats{
				From: p.from, To: p.to, Total: total,
				ReqPerSec:      rate("rpc_request_counter", l),
				TimeoutsPerSec: rate("rpc_timeout_counter", l),
				P95:            quant("rpc_duration", l, 0.95),
			})
		}
	}

	for _, tn := range cur.LabelValues("table_size", "table_name") {
		l := Labels{"table_name": tn}
		st.Tables = append(st.Tables, TableStats{
			Name:        tn,
			Items:       gauge(cur, "table_size", l),
			GetPerSec:   rate("table_get_request_counter", l),
			PutPerSec:   rate("table_put_request_counter", l),
			InsertQueue: gauge(cur, "table_insert_queue_length", l),
			GCQueue:     gauge(cur, "table_gc_todo_queue_length", l),
			MerkleQueue: gauge(cur, "table_merkle_updater_todo_queue_length", l),
		})
	}
	return st
}

// Scraper polls one node's /metrics and remembers the previous scrape,
// so each Poll returns rates over the interval since the last one.
type Scraper struct {
	Dialer    Dialer
	AdminPort int
	Token     string // may be empty (the legacy cluster has none)

	mu   sync.Mutex
	prev *Sample
}

// Poll scrapes and digests. On error the previous scrape is kept, so the
// next successful poll still has something to compute rates from.
func (s *Scraper) Poll(ctx context.Context) (*NodeStats, error) {
	cur, err := Fetch(ctx, s.Dialer, s.AdminPort, s.Token)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	prev := s.prev
	s.prev = cur
	s.mu.Unlock()
	st := Derive(prev, cur)
	return &st, nil
}
