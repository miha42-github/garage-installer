// Package clusterconn opens SSH connections to every node of a cluster
// file and builds the poller's node list. The shell and `monitor --json`
// both use it, so they see a cluster the same way.
package clusterconn

import (
	"fmt"
	"strings"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/hoststats"
	"garage-tui/internal/metrics"
	"garage-tui/internal/poller"
	"garage-tui/internal/sshexec"
)

// DefaultAdminPort is Garage's admin port when the cluster file has none.
const DefaultAdminPort = 3903

// Connect dials every node. A node that can't be reached over SSH is
// still returned, as a poller.Unreachable, so screens show it rather
// than drop it. err is set only when no node could be reached; the
// caller owns (and must Close) the returned clients.
func Connect(cfg *config.GarageClusterFile) (nodes []poller.Node, clients []*sshexec.Client, err error) {
	port := cfg.Cluster.Ports.Admin
	if port == 0 {
		port = DefaultAdminPort
	}
	var errs []string
	for _, n := range cfg.Nodes {
		cl, cerr := sshexec.NewClient(n.Host, 0, n.SSHUser)
		if cerr != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", n.Host, cerr))
			nodes = append(nodes, poller.Node{Alias: n.Host, Source: poller.Unreachable{Err: fmt.Errorf("SSH: %w", cerr)}})
			continue
		}
		cl.DockerBin, cl.DockerHost = n.DockerBin, n.DockerHost
		clients = append(clients, cl)
		node := poller.Node{
			Alias:   n.Host,
			Source:  garage.New(cl),
			Metrics: &metrics.Scraper{Dialer: cl, AdminPort: port, Token: cfg.Cluster.MetricsToken},
		}
		if n.Platform != "darwin" { // macOS host stats come in Phase 4 M6
			node.Host = &hoststats.Collector{Runner: cl, DockerCommand: cl.DockerCommand, DataDir: dataDir(cfg, n), Container: "garage"}
		}
		nodes = append(nodes, node)
	}
	if len(clients) == 0 {
		return nodes, nil, fmt.Errorf("couldn't reach any node: %s", strings.Join(errs, "; "))
	}
	return nodes, clients, nil
}

// dataDir is where Garage keeps object data on the node, used to find
// the disk whose I/O we show. garage-tui installs put it in
// <workdir>/data; the legacy file records it as cluster.dataDir.
func dataDir(cfg *config.GarageClusterFile, n config.Node) string {
	switch {
	case n.Workdir != "":
		return strings.TrimRight(n.Workdir, "/") + "/data"
	case cfg.Cluster.DataDir != "":
		return cfg.Cluster.DataDir
	case cfg.Cluster.Workdir != "":
		return strings.TrimRight(cfg.Cluster.Workdir, "/") + "/data"
	}
	return ""
}
