package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"garage-tui/internal/clusterconn"
	"garage-tui/internal/config"
	"garage-tui/internal/hoststats"
	"garage-tui/internal/metrics"
	"garage-tui/internal/poller"
)

// monitorLine is one poll of `garage-tui monitor --json`. Missing values
// are null, never 0 (PHASE_4 §5). No secrets are ever included.
type monitorLine struct {
	At      time.Time `json:"at"`
	Cluster string    `json:"cluster"`
	// The admin API is polled less often (PHASE_4 §3.3); when a line
	// didn't fetch it, its fields below are null.
	StatusFetched bool          `json:"statusFetched"`
	ListsFetched  bool          `json:"listsFetched"`
	ClusterError  *string       `json:"clusterError"`
	Buckets       *int          `json:"buckets"`
	Keys          *int          `json:"keys"`
	Nodes         []monitorNode `json:"nodes"`
}

type monitorNode struct {
	Alias        string             `json:"alias"`
	Reachable    *bool              `json:"reachable"`
	Error        *string            `json:"error"`
	Metrics      *metrics.NodeStats `json:"metrics"`
	MetricsError *string            `json:"metricsError"`
	Host         *hoststats.Stats   `json:"host"`
	HostError    *string            `json:"hostError"`
}

func errString(err error) *string {
	if err == nil {
		return nil
	}
	s := err.Error()
	return &s
}

func toLine(cluster string, snap poller.Snapshot) monitorLine {
	l := monitorLine{At: snap.FetchedAt, Cluster: cluster, StatusFetched: snap.StatusFetched, ListsFetched: snap.ListsFetched,
		ClusterError: errString(snap.ClusterErr), Nodes: []monitorNode{}}
	if snap.ListsFetched && snap.ClusterErr == nil {
		b, k := len(snap.Buckets), len(snap.Keys)
		l.Buckets, l.Keys = &b, &k
	}
	for _, r := range snap.NodeResults {
		var reachable *bool
		if snap.StatusFetched {
			ok := r.Err == nil
			reachable = &ok
		}
		l.Nodes = append(l.Nodes, monitorNode{
			Alias: r.Alias, Reachable: reachable, Error: errString(r.Err),
			Metrics: r.Metrics, MetricsError: errString(r.MetricsErr),
			Host: r.Host, HostError: errString(r.HostErr),
		})
	}
	return l
}

func runMonitor(args []string) int {
	fs := flag.NewFlagSet("monitor", flag.ContinueOnError)
	fs.Usage = usage
	asJSON := fs.Bool("json", false, "print one JSON object per poll (required for now)")
	clusterName := fs.String("cluster", "", "cluster name (~/.garage-installer/clusters/NAME.json)")
	configPath := fs.String("config", "", "cluster config file")
	interval := fs.Duration("i", 2*time.Second, "poll interval")
	count := fs.Int("n", 0, "number of polls (0 = until interrupted)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*asJSON {
		fmt.Fprintln(os.Stderr, "garage-tui monitor: only --json is supported here; the Monitor screen is in the shell (garage-tui)")
		return 2
	}
	if *interval < 500*time.Millisecond || *count < 0 {
		fmt.Fprintln(os.Stderr, "garage-tui monitor: -i must be at least 500ms and -n at least 0")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := monitorJSON(ctx, os.Stdout, *clusterName, *configPath, *interval, *count); err != nil {
		fmt.Fprintln(os.Stderr, "garage-tui monitor:", err)
		return 1
	}
	return 0
}

// resolveCluster picks the cluster file: -cluster, -config, or the
// legacy config.json (read only, as everywhere).
func resolveCluster(name, path string) (label string, cfg *config.GarageClusterFile, err error) {
	switch {
	case name != "" && path != "":
		return "", nil, errors.New("use either -cluster or -config, not both")
	case name != "":
		if path, err = config.ClusterPath(name); err != nil {
			return "", nil, err
		}
		label = name
	case path != "":
		label = path
	default:
		if path, err = config.DefaultPath(); err != nil {
			return "", nil, err
		}
		label = "legacy"
	}
	cfg, err = config.Load(path)
	if err != nil {
		return "", nil, err
	}
	if cfg.ClusterName != "" {
		label = cfg.ClusterName
	}
	return label, cfg, nil
}

func monitorJSON(ctx context.Context, out io.Writer, name, path string, interval time.Duration, count int) error {
	label, cfg, err := resolveCluster(name, path)
	if err != nil {
		return err
	}
	nodes, clients, err := clusterconn.Connect(cfg)
	if err != nil {
		return err
	}
	defer func() {
		for _, c := range clients {
			_ = c.Close()
		}
	}()
	enc := json.NewEncoder(out)
	var lastStatus, lastLists time.Time
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for i := 0; count == 0 || i < count; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-tick.C:
			}
		}
		opts := poller.DefaultCadence.Due(time.Now(), lastStatus, lastLists)
		pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		snap := poller.FetchWith(pctx, nodes, opts)
		cancel()
		if snap.StatusFetched {
			lastStatus = snap.FetchedAt
		}
		if snap.ListsFetched {
			lastLists = snap.FetchedAt
		}
		if ctx.Err() != nil {
			return nil
		}
		if err := enc.Encode(toLine(label, snap)); err != nil {
			return err
		}
	}
	return nil
}
