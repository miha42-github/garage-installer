// Package poller fetches a full status Snapshot across both configured
// nodes concurrently. See docs/plans/PHASE_1_GARAGE_INSTALLER.md §4's error-handling
// philosophy: a failed fetch never blanks previously-good data — that's
// enforced by the caller (internal/tui/update.go) merging Snapshot.Err
// into the model rather than replacing the whole model, but this package
// keeps NodeResult independent per node so one dead node can never mask
// data successfully fetched from the other.
package poller

import (
	"context"
	"fmt"
	"sync"
	"time"

	"garage-tui/internal/garage"
	"garage-tui/internal/hoststats"
	"garage-tui/internal/metrics"
)

// NodeResult is the outcome of polling one configured node directly. SSH
// or command failure on one node is normal, expected, and exactly the
// signal this whole tool exists to surface — it is never treated as a
// fatal error for the overall Snapshot.
type NodeResult struct {
	Alias string // the config.json node.host value, e.g. "legacy-node-1"
	Err   error  // non-nil if this node itself could not be reached/queried

	// Metrics is this node's /metrics digest (PHASE_4 §3.1); nil when the
	// node has no scraper or the scrape failed (MetricsErr says why). A
	// scrape failure doesn't make the node unreachable: Err is only about
	// the admin API.
	Metrics    *metrics.NodeStats
	MetricsErr error

	// Host is the node's CPU/memory/network/disk and Garage container
	// (PHASE_4 §3.2); nil when the node has no collector or it failed.
	Host    *hoststats.Stats
	HostErr error
}

// Snapshot is one poll cycle's result. Cluster-wide data (Health, Buckets,
// Keys) is fetched once from whichever configured node answers first —
// they's cluster-wide RPCs, identical no matter which node answers them,
// so fetching from every node would be redundant, not more correct.
type Snapshot struct {
	FetchedAt time.Time

	NodeResults []NodeResult // one per configured node, SSH/command-level reachability
	Status      *garage.ClusterStatus
	Health      *garage.ClusterHealth
	Buckets     []garage.Bucket
	Keys        []garage.Key

	// ClusterErr is set if NO configured node could answer the
	// cluster-wide queries (Status/Health/Buckets/Keys are all nil in
	// that case). Per-node SSH failures alone don't set this — only total
	// failure across every node does.
	ClusterErr error

	// What this poll asked for (Options). A poll that skipped the admin
	// API leaves Status/Health/Err untouched as far as the merge in the
	// TUI is concerned; one that skipped the lists leaves Buckets/Keys.
	StatusFetched bool
	ListsFetched  bool

	// BucketInfo is object count/size per bucket ID, fetched with the
	// lists from sources that support it (Phase 4 ACTIVITY → Buckets).
	BucketInfo map[string]garage.BucketInfo
}

// BucketInfoSource is the optional extra a NodeSource can offer;
// *garage.Client does.
type BucketInfoSource interface {
	GetBucketInfo(ctx context.Context, id string) (*garage.BucketInfo, error)
}

// maxBucketInfo bounds the per-poll GetBucketInfo calls: each is a
// docker exec over SSH.
const maxBucketInfo = 50

// Options picks what a poll fetches. Metrics and host stats are always
// fetched: they're cheap. The admin API calls are each a `docker exec`
// over SSH (PHASE_4 §11 finding 1), so they run less often.
type Options struct {
	Status bool // GetClusterStatus per node + GetClusterHealth
	Lists  bool // ListBuckets + ListKeys (only with Status)
}

// All fetches everything.
var All = Options{Status: true, Lists: true}

// Cadence decides what each poll fetches (PHASE_4 §3.3): metrics on every
// poll, status every Status, lists every Lists.
type Cadence struct {
	Status, Lists time.Duration
}

// DefaultCadence is PHASE_4 §3.3's.
var DefaultCadence = Cadence{Status: 5 * time.Second, Lists: 15 * time.Second}

// Due returns what a poll at now should fetch, given when status and
// lists were last fetched (zero = never).
func (c Cadence) Due(now, lastStatus, lastLists time.Time) Options {
	o := Options{
		Status: lastStatus.IsZero() || now.Sub(lastStatus) >= c.Status,
		Lists:  lastLists.IsZero() || now.Sub(lastLists) >= c.Lists,
	}
	if o.Lists {
		o.Status = true
	}
	return o
}

// NodeSource is a per-node client capable of both a raw reachability probe
// (JSONAPI via GetClusterStatus, used per-node) and the cluster-wide
// queries. In production this is *garage.Client wrapping *sshexec.Client;
// tests substitute fakes.
type NodeSource interface {
	GetClusterStatus(ctx context.Context) (*garage.ClusterStatus, error)
	GetClusterHealth(ctx context.Context) (*garage.ClusterHealth, error)
	ListBuckets(ctx context.Context) ([]garage.Bucket, error)
	ListKeys(ctx context.Context) ([]garage.Key, error)
}

// MetricsSource polls one node's /metrics; *metrics.Scraper is the real
// one. It keeps the previous scrape itself, so rates span poll intervals.
type MetricsSource interface {
	Poll(ctx context.Context) (*metrics.NodeStats, error)
}

// HostSource polls one node's host stats; *hoststats.Collector is the
// real one.
type HostSource interface {
	Poll(ctx context.Context) (*hoststats.Stats, error)
}

// Node pairs a configured node's alias with its clients. Metrics and
// Host may be nil (unreachable nodes, unsupported platforms, tests).
type Node struct {
	Alias   string
	Source  NodeSource
	Metrics MetricsSource
	Host    HostSource
}

// Fetch polls every node concurrently. Per-node status queries always run
// against every node (that's the per-node reachability signal); the
// cluster-wide queries (Health/Buckets/Keys) run once, against the first
// node that successfully answered GetClusterStatus in the concurrent pass
// — reusing that result rather than querying GetClusterStatus a second
// time on the same node.
func Fetch(ctx context.Context, nodes []Node) Snapshot {
	return FetchWith(ctx, nodes, All)
}

// FetchWith is Fetch limited to opts.
func FetchWith(ctx context.Context, nodes []Node, opts Options) Snapshot {
	snap := Snapshot{FetchedAt: time.Now(), NodeResults: make([]NodeResult, len(nodes)), StatusFetched: opts.Status, ListsFetched: opts.Status && opts.Lists}
	statuses := make([]*garage.ClusterStatus, len(nodes))

	var wg sync.WaitGroup
	for i, n := range nodes {
		wg.Add(1)
		go func(i int, n Node) {
			defer wg.Done()
			var res NodeResult
			var mwg sync.WaitGroup
			if n.Metrics != nil {
				mwg.Add(1)
				go func() {
					defer mwg.Done()
					res.Metrics, res.MetricsErr = n.Metrics.Poll(ctx)
				}()
			}
			if n.Host != nil {
				mwg.Add(1)
				go func() {
					defer mwg.Done()
					res.Host, res.HostErr = n.Host.Poll(ctx)
				}()
			}
			var status *garage.ClusterStatus
			var err error
			if opts.Status {
				status, err = n.Source.GetClusterStatus(ctx)
			}
			mwg.Wait()
			res.Alias, res.Err = n.Alias, err
			snap.NodeResults[i] = res
			if err == nil {
				statuses[i] = status
			}
		}(i, n)
	}
	wg.Wait()
	if !opts.Status {
		return snap
	}

	for i, status := range statuses {
		if status == nil {
			continue
		}
		snap.Status = status
		n := nodes[i]

		// Best-effort: a node that answered GetClusterStatus but fails one
		// of the other three still leaves the ones that succeeded
		// populated, rather than discarding everything because of a
		// partial failure on an otherwise-reachable node.
		if health, err := n.Source.GetClusterHealth(ctx); err == nil {
			snap.Health = health
		}
		if snap.ListsFetched {
			if buckets, err := n.Source.ListBuckets(ctx); err == nil {
				snap.Buckets = buckets
				if bi, ok := n.Source.(BucketInfoSource); ok {
					snap.BucketInfo = map[string]garage.BucketInfo{}
					for j, b := range buckets {
						if j >= maxBucketInfo {
							break
						}
						if info, err := bi.GetBucketInfo(ctx, b.ID); err == nil {
							snap.BucketInfo[b.ID] = *info
						}
					}
				}
			}
			if keys, err := n.Source.ListKeys(ctx); err == nil {
				snap.Keys = keys
			}
		}
		return snap
	}

	snap.ClusterErr = fmt.Errorf("no configured node answered GetClusterStatus (%d node(s) tried)", len(nodes))
	return snap
}

// Unreachable is a NodeSource for a node that couldn't be connected to
// at all (SSH failed). Every call returns the connection error, so the
// node still appears on the NODES screen as unreachable instead of
// silently disappearing from the dashboard.
type Unreachable struct{ Err error }

func (u Unreachable) GetClusterStatus(context.Context) (*garage.ClusterStatus, error) {
	return nil, u.Err
}
func (u Unreachable) GetClusterHealth(context.Context) (*garage.ClusterHealth, error) {
	return nil, u.Err
}
func (u Unreachable) ListBuckets(context.Context) ([]garage.Bucket, error) { return nil, u.Err }
func (u Unreachable) ListKeys(context.Context) ([]garage.Key, error)       { return nil, u.Err }
