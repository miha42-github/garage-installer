package install

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/sshexec"
)

// Adopt gives a cluster installed by the Deno wizard a garage-tui cluster
// file (PHASE_3 §16.3, D1). It reads the wizard's config.json and every node,
// and writes only the new local file: nothing on a node changes, and
// config.json is left as it is.

// AdoptedFromWizard is config.GarageClusterFile.AdoptedFrom for these.
const AdoptedFromWizard = "deno-wizard"

// AdoptOptions are the flags of `garage-tui adopt`.
type AdoptOptions struct {
	Name string // the new cluster file's name
	User string // the service user on every node
	From string // the wizard's file; empty is ~/.garage-installer/config.json
}

// AdoptNode is what was read from one node.
type AdoptNode struct {
	Node          config.Node // host, user, platform, Docker and workdir
	Toml, Compose string
}

// tomlValue reads `key = value` or `key = "value"` from garage.toml.
func tomlValue(toml, key string) string {
	m := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(key) + `[ \t]*=[ \t]*"?([^"\r\n]*?)"?[ \t]*$`).FindStringSubmatch(toml)
	if m == nil {
		return ""
	}
	return m[1]
}

// AdoptedFile builds the new cluster file from what the nodes run, refusing if
// they disagree with each other. Errors never carry a secret.
//
// Secrets come from the nodes, not the wizard's file, which can be left over
// from an earlier install (StaleSecrets says so).
func AdoptedFile(name string, old *config.GarageClusterFile, nodes []AdoptNode) (*config.GarageClusterFile, error) {
	if len(nodes) == 0 || len(nodes) != len(old.Nodes) {
		return nil, errors.New("every node of the cluster is needed")
	}
	var version, region, metrics, rpc, admin string
	var rf int
	out := &config.GarageClusterFile{
		ClusterName: name, AdoptedFrom: AdoptedFromWizard, InstalledAt: old.InstalledAt,
		DeploymentType: map[int]string{1: "single", 2: "dual", 3: "triple"}[len(nodes)],
		Cluster:        old.Cluster,
	}
	for i, n := range nodes {
		host := n.Node.Host
		secret, token := tomlValue(n.Toml, "rpc_secret"), tomlValue(n.Toml, "admin_token")
		if secret == "" || token == "" {
			return nil, fmt.Errorf("%s: no rpc_secret and admin_token in garage.toml", host)
		}
		if i == 0 {
			rpc, admin = secret, token
		} else if secret != rpc || token != admin {
			return nil, fmt.Errorf("%s: its secrets differ from %s's", host, nodes[0].Node.Host)
		}
		m := imageRE.FindStringSubmatch(n.Compose)
		if m == nil {
			return nil, fmt.Errorf("%s: docker-compose.yml has no %s image line", host, Image)
		}
		var f int
		if _, err := fmt.Sscan(tomlValue(n.Toml, "replication_factor"), &f); err != nil {
			return nil, fmt.Errorf("%s: no replication_factor in garage.toml", host)
		}
		r := tomlValue(n.Toml, "s3_region")
		if i == 0 {
			version, region, rf, metrics = m[1], r, f, tomlValue(n.Toml, "metrics_token")
		} else if m[1] != version || r != region || f != rf {
			return nil, fmt.Errorf("%s differs from %s: %s/%s/%d against %s/%s/%d (version/region/replication)", host, nodes[0].Node.Host, m[1], r, f, version, region, rf)
		}
		node := n.Node
		node.Name = host // monitoring pairs Garage's hostnames with node names
		out.Nodes = append(out.Nodes, node)
	}
	w := out.Nodes[0].Workdir
	out.Cluster.Workdir, out.Cluster.DataDir, out.Cluster.MetaDir = w, path.Join(w, "data"), path.Join(w, "meta")
	out.Cluster.GarageVersion, out.Cluster.Region, out.Cluster.ReplicationFactor = version, region, rf
	out.Cluster.MetricsToken = metrics
	out.Cluster.RPCSecret, out.Cluster.AdminToken = rpc, admin
	return out, nil
}

// StaleSecrets reports that the wizard's file doesn't hold the secrets the
// cluster runs with.
func StaleSecrets(old, adopted *config.GarageClusterFile) bool {
	return old.Cluster.RPCSecret != adopted.Cluster.RPCSecret || old.Cluster.AdminToken != adopted.Cluster.AdminToken
}

// RunAdopt is `garage-tui adopt`.
func RunAdopt(ctx context.Context, o AdoptOptions, out io.Writer) error {
	p := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }
	switch {
	case o.Name == "":
		return UsageError{"--name is required"}
	case o.Name == "legacy":
		return UsageError{"choose a name other than legacy, which means the wizard's file"}
	case o.User == "":
		return UsageError{"--user is required: the account that runs the containers"}
	}
	dest, err := config.ClusterPath(o.Name)
	if err != nil {
		return UsageError{err.Error()}
	}
	if _, err := os.Stat(dest); err == nil {
		return UsageError{"a cluster named " + o.Name + " already exists"}
	}
	from := o.From
	if from == "" {
		if from, err = config.DefaultPath(); err != nil {
			return err
		}
	}
	original, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	old, err := config.Load(from)
	if err != nil {
		return err
	}

	var nodes []AdoptNode
	var first *sshexec.Client
	p("reading each node (nothing on them is changed):")
	for _, n := range old.Nodes {
		c, err := sshexec.NewClient(n.Host, 0, o.User)
		if err != nil {
			return err
		}
		defer c.Close()
		facts, checks := Preflight(ctx, c, Settings{Host: n.Host, SSHUser: o.User, ClusterName: o.Name, Workdir: old.Cluster.Workdir,
			CapacityGB: 1, GarageVersion: old.Cluster.GarageVersion, Region: config.LegacyRegion}, Options{Resuming: true})
		if facts.DockerBin == "" || facts.Docker.ServerVersion == "" {
			for _, k := range checks {
				if k.Status == Fail {
					p("  FAIL  %-20s %s", k.Name, k.Detail)
				}
			}
			return fmt.Errorf("%s: %s can't use Docker there", n.Host, o.User)
		}
		c.DockerBin, c.DockerHost = facts.DockerBin, facts.DockerHost
		m := &Member{Node: n, Conn: c, Garage: garage.New(c), Facts: facts}
		toml, err := m.cat(ctx, "garage.toml")
		if err != nil {
			return err
		}
		compose, err := m.cat(ctx, "docker-compose.yml")
		if err != nil {
			return err
		}
		nodes = append(nodes, AdoptNode{Toml: toml, Compose: compose, Node: config.Node{
			Host: n.Host, SSHUser: o.User, Platform: facts.Platform.OS, Arch: facts.Platform.Arch,
			DockerKind: facts.DockerKind, DockerBin: facts.DockerBin, DockerHost: facts.DockerHost, Workdir: facts.Workdir,
		}})
		if first == nil {
			first = c
		}
		p("  %-20s Docker %s, %s", n.Host, facts.Docker.ServerVersion, facts.Workdir)
	}
	cfg, err := AdoptedFile(o.Name, old, nodes)
	if err != nil {
		return err
	}

	g := garage.New(first)
	l, err := g.GetClusterLayout(ctx)
	if err != nil {
		return err
	}
	if len(l.Roles) != len(cfg.Nodes) {
		return fmt.Errorf("Garage has %d storage nodes but the wizard's file lists %d", len(l.Roles), len(cfg.Nodes))
	}
	h, err := g.GetClusterHealth(ctx)
	if err != nil {
		return err
	}
	inv, err := TakeInventory(ctx, g)
	if err != nil {
		return err
	}
	p("  Garage %s, region %s, replication factor %d, %s, %d buckets, %d keys",
		cfg.Cluster.GarageVersion, cfg.Cluster.Region, cfg.Cluster.ReplicationFactor, h.Status, len(inv.Buckets), len(inv.Keys))

	if StaleSecrets(old, cfg) {
		p("  note: %s holds different secrets from the ones the nodes run with; the nodes' are recorded", from)
	}
	file, err := config.SaveNew(cfg)
	if err != nil {
		return err
	}
	if now, err := os.ReadFile(from); err != nil || sha256.Sum256(now) != sha256.Sum256(original) {
		return fmt.Errorf("%s changed while adopting; check it", from)
	}
	p("")
	p("Wrote %s (holds the cluster's secrets, readable only by you).", file)
	p("%s is unchanged.", strings.TrimSpace(from))
	p("Dashboard:  garage-tui -cluster %s", o.Name)
	p("Uninstall is refused for adopted clusters.")
	return nil
}
