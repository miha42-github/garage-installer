// Package poller fetches a full status Snapshot across both configured
// nodes concurrently. See PHASE_1_GARAGE_INSTALLER.md §4's error-handling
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
	snap := Snapshot{FetchedAt: time.Now(), NodeResults: make([]NodeResult, len(nodes))}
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
			status, err := n.Source.GetClusterStatus(ctx)
			mwg.Wait()
			res.Alias, res.Err = n.Alias, err
			snap.NodeResults[i] = res
			if err == nil {
				statuses[i] = status
			}
		}(i, n)
	}
	wg.Wait()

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
		if buckets, err := n.Source.ListBuckets(ctx); err == nil {
			snap.Buckets = buckets
		}
		if keys, err := n.Source.ListKeys(ctx); err == nil {
			snap.Keys = keys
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
