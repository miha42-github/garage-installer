package install

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strings"
	"time"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/sshexec"
)

// AddNodeOptions are the flags of `garage-tui add-node`.
type AddNodeOptions struct {
	Cluster string
	// The joining node.
	Host, SSHUser, Workdir, Zone string
	// Confirm equal to Cluster skips the typed confirmation.
	Confirm  string
	Rollback bool
}

// checkAddNodeCluster refuses clusters add-node can't grow, before
// anything is contacted. An unfinished run has its own node count.
func checkAddNodeCluster(cfg *config.GarageClusterFile, o AddNodeOptions, st *AddNodeState) error {
	if st != nil {
		if len(st.Peers) == 0 || len(cfg.Nodes) < len(st.Peers) {
			return UsageError{"the unfinished add-node was written by another version of garage-tui; finish or roll it back with that one"}
		}
		return nil
	}
	if len(cfg.Nodes) >= 3 {
		return UsageError{fmt.Sprintf("cluster %s already has %d nodes; add-node grows one to two, or two to three", o.Cluster, len(cfg.Nodes))}
	}
	if len(cfg.Nodes) == 0 {
		return UsageError{"the cluster file lists no nodes"}
	}
	for _, n := range cfg.Nodes {
		if n.Workdir == "" || n.SSHUser == "" {
			return UsageError{"the cluster file has no workdir or SSH user: not a garage-tui cluster (see `adopt`)"}
		}
		if !o.Rollback && strings.EqualFold(n.Host, o.Host) {
			return UsageError{"the new node must be a different machine from " + n.Host}
		}
	}
	return nil
}

// RunAddNode is `garage-tui add-node`: survey both nodes, show what will
// change, wait for the cluster's name to be typed, then run the steps.
// Running it again after a failure resumes.
func RunAddNode(ctx context.Context, o AddNodeOptions, in io.Reader, out io.Writer) error {
	p := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }
	switch {
	case o.Cluster == "":
		return UsageError{"--cluster is required"}
	case o.Cluster == "legacy":
		return UsageError{"the legacy cluster (config.json) can't be changed by add-node"}
	}
	file, err := config.ClusterPath(o.Cluster)
	if err != nil {
		return UsageError{err.Error()}
	}
	st, err := LoadAddNodeState(o.Cluster)
	if err != nil {
		return err
	}
	if Unfinished(o.Cluster) == "upgrade" {
		return UsageError{"an upgrade of " + o.Cluster + " is unfinished; finish it, or roll it back, first"}
	}
	if o.Rollback && st == nil {
		return UsageError{"there is no unfinished add-node for " + o.Cluster + " to roll back"}
	}
	if st != nil {
		if o.Host != "" && o.Host != st.New.Host {
			return UsageError{fmt.Sprintf("an unfinished add-node for %s is adding %s; finish it, or --rollback", o.Cluster, st.New.Host)}
		}
		o.Host, o.SSHUser = st.New.Host, st.New.SSHUser
	}
	if o.Host == "" {
		return UsageError{"--host is required"}
	}
	cfg, err := config.Load(file)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no cluster named %q (looked for %s)", o.Cluster, file)
	}
	if err != nil {
		return err
	}
	if err := checkAddNodeCluster(cfg, o, st); err != nil {
		return err
	}
	// Once the cluster file records the new node, the ones that were there
	// are still the first in it.
	oldNodes := cfg.Nodes
	if st != nil {
		oldNodes = cfg.Nodes[:len(st.Peers)]
	}
	if o.SSHUser == "" {
		o.SSHUser = oldNodes[0].SSHUser
	}

	connect := func(n config.Node) (*sshexec.Client, error) {
		p("connecting to %s@%s", n.SSHUser, n.Host)
		return sshexec.NewClient(n.Host, 0, n.SSHUser)
	}
	var old []*Member
	for _, n := range oldNodes {
		c, err := connect(n)
		if err != nil {
			return err
		}
		defer c.Close()
		c.DockerBin, c.DockerHost = n.DockerBin, n.DockerHost
		old = append(old, &Member{Node: n, Conn: c, Garage: garage.New(c), Facts: facts(n, c)})
	}

	newNode := config.Node{Host: o.Host, SSHUser: o.SSHUser}
	if st != nil {
		newNode = st.New
	}
	nc, err := connect(newNode)
	if err != nil {
		if !o.Rollback {
			return err
		}
		p("can't reach %s: %v", newNode.Host, err)
	} else {
		defer nc.Close()
	}

	var newFacts *Facts
	if st == nil {
		if st, newFacts, err = surveyAddNode(ctx, o, cfg, old, nc, p); err != nil {
			return err
		}
	} else {
		newFacts = &st.NewFacts
		p("resuming the add-node of %s started %s", st.New.Host, st.StartedAt.Local().Format("2006-01-02 15:04"))
	}
	a := &AddNode{
		Cluster: cfg, State: st, Old: old,
		Log: func(l string) { p("        %s", l) },
	}
	if nc != nil {
		nc.DockerBin, nc.DockerHost = newFacts.DockerBin, newFacts.DockerHost
		a.New = &Member{Node: st.New, Conn: nc, Garage: garage.New(nc), Facts: newFacts}
	}

	if o.Rollback {
		p("")
		p("Rollback puts %s back as %d node(s), as they were when stopped.", o.Cluster, len(old))
		p("Anything written to the cluster since then is lost. %s's Garage files are moved aside.", st.New.Host)
		if nc == nil {
			p("%s can't be reached: it won't be cleaned up.", st.New.Host)
		}
		if !confirmed(o, in, out) {
			return UsageError{"not confirmed; nothing was changed"}
		}
		return a.Rollback(ctx)
	}

	printAddNodePlan(p, a)
	if !confirmed(o, in, out) {
		return UsageError{"not confirmed; nothing was changed"}
	}

	backup, err := st.clusterBackupPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(backup); errors.Is(err, os.ErrNotExist) {
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if err := writeLocalSecret(backup, b); err != nil {
			return err
		}
	}
	if err := st.Save(); err != nil {
		return err
	}

	steps := a.Steps()
	for i, step := range steps {
		p("  [%d/%d] %s", i+1, len(steps), step.Title)
		if err := step.Run(ctx, a); err != nil {
			p("        FAILED: %s", err)
			p("")
			switch {
			case step.Name == "prepare":
				p("The cluster is still serving as before.")
			case step.Name == "freeze" || step.Name == "canary":
				// Nothing has been stopped, so don't leave it read-only.
				uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
				defer cancel()
				if uerr := a.unfreeze(uctx); uerr != nil {
					p("Writes are still refused: %v. --rollback gives them back.", uerr)
				} else {
					st.Frozen = nil
					delete(st.Done, "freeze")
					if serr := st.Save(); serr != nil {
						return serr
					}
					p("The cluster is still serving as before.")
				}
			case len(st.Frozen) > 0 && !st.Done["unfreeze"]:
				p("Writes stay refused until the run finishes or is rolled back.")
			}
			p("Progress is saved. Run the same command again to resume, or undo it with:")
			p("  garage-tui add-node --cluster %s --rollback", o.Cluster)
			return fmt.Errorf("step %q failed", step.Title)
		}
	}
	if err := st.remove(); err != nil {
		p("note: couldn't remove the checkpoint file: %v", err)
	}
	p("")
	n := st.Replicas()
	p("Cluster %s now has %d nodes, with a copy of the data on each.", o.Cluster, n)
	p("  Dashboard   garage-tui -cluster %s", o.Cluster)
	if cfg.TLS != nil {
		p("  HTTPS       run `garage-tui tls enable --cluster %s` to give the new node a certificate", o.Cluster)
	}
	p("  Backups     %s on each existing node, and %s here (both hold secrets)", a.backupDir(old[0]), backup)
	if n == 3 {
		p("  Reads and writes now continue with any one node down.")
	} else {
		p("  Writes now need both nodes up; reads continue with one.")
	}
	return nil
}

func confirmed(o AddNodeOptions, in io.Reader, out io.Writer) bool {
	if o.Confirm != "" {
		return o.Confirm == o.Cluster
	}
	fmt.Fprintf(out, "Type the cluster name (%s) to proceed: ", o.Cluster)
	line, _ := bufio.NewReader(in).ReadString('\n')
	fmt.Fprintln(out)
	return strings.TrimSpace(line) == o.Cluster
}

func printAddNodePlan(p func(string, ...any), a *AddNode) {
	s := a.State
	rf := s.Replicas()
	p("")
	p("What will change (cluster %s):", s.Cluster)
	for i, m := range a.Old {
		p("  %-12s stops; metadata and config copied; old layout moved aside; replication_factor %d → %d; zone %s", m.Node.Host, rf-1, rf, s.Peers[i].Zone)
	}
	p("  %-12s gets %s with Garage %s, same secrets and region (%s); zone %s, %d GiB", s.New.Host, a.New.Facts.Workdir, s.Version, s.Region, s.NewZone, s.Capacity>>30)
	if a.Cluster.AdoptedFrom != "" {
		p("  Adopted cluster: %s gets a copy of the existing compose file, run as its own user.", s.New.Host)
	}
	if inv := s.Inventory; inv != nil {
		p("  must survive %d buckets, %d keys", len(inv.Buckets), len(inv.Keys))
	}
	p("")
	p("Writes are REFUSED from the start until the checks pass: every access key loses write")
	p("permission, and gets it back at the end. Reads work, except while the nodes are stopped,")
	p("when NOTHING is served.")
	p("Garage does not officially support changing replication_factor on an existing cluster.")
	p("If it goes wrong before it finishes, --rollback restores the nodes as they were when stopped.")
	p("")
}

// surveyAddNode reads every node and changes nothing.
func surveyAddNode(ctx context.Context, o AddNodeOptions, cfg *config.GarageClusterFile, old []*Member, nc *sshexec.Client, p func(string, ...any)) (*AddNodeState, *Facts, error) {
	p("survey of the running cluster (read-only):")
	adopted := cfg.AdoptedFrom != ""
	rf := len(old)
	var tc NodeConfigText
	var version, compose0, secrets0 string
	var peers []ExistingNode
	h, err := old[0].Garage.GetClusterHealth(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("Garage on %s isn't answering: %w", old[0].Node.Host, err)
	}
	if h.Status != "healthy" || h.StorageNodesUp != rf {
		return nil, nil, fmt.Errorf("the cluster is %q with %d of %d nodes up; it must be healthy before it is changed", h.Status, h.StorageNodesUp, rf)
	}
	l, err := old[0].Garage.GetClusterLayout(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(l.Roles) != rf || len(l.StagedRoleChanges) != 0 {
		return nil, nil, fmt.Errorf("expected %d storage node(s) and no staged changes; found %d and %d", rf, len(l.Roles), len(l.StagedRoleChanges))
	}
	var zones []string
	for i, m := range old {
		toml, err := m.cat(ctx, "garage.toml")
		if err != nil {
			return nil, nil, err
		}
		parse := ParseNodeToml
		if adopted {
			parse = parseToml
		}
		c, err := parse(toml)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", m.Node.Host, err)
		}
		if c.ReplicationFactor != rf {
			return nil, nil, fmt.Errorf("%s: replication_factor is %d, not %d", m.Node.Host, c.ReplicationFactor, rf)
		}
		// Compared, never printed: the new node gets the first node's file.
		secrets := tomlValue(toml, "rpc_secret") + tomlValue(toml, "admin_token") + tomlValue(toml, "metrics_token")
		compose, err := m.cat(ctx, "docker-compose.yml")
		if err != nil {
			return nil, nil, err
		}
		u := &Upgrade{Cluster: cfg}
		v, err := u.composeVersion(compose)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", m.Node.Host, err)
		}
		if i == 0 {
			tc, version, compose0, secrets0 = c, v, compose, secrets
		} else if v != version || c.Region != tc.Region || secrets != secrets0 {
			return nil, nil, fmt.Errorf("%s and %s differ in version, region or secrets; sort that out first", old[0].Node.Host, m.Node.Host)
		}
		if _, err := m.exec(ctx, checkTimeout, "test -f "+sshexec.ShellQuote(m.file("meta/cluster_layout"))); err != nil {
			return nil, nil, fmt.Errorf("no %s: is the workdir right?", m.file("meta/cluster_layout"))
		}
		if err := composeManages(ctx, m); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", m.Node.Host, err)
		}
		out, err := m.exec(ctx, 2*time.Minute, spaceCommand(m))
		if err != nil {
			return nil, nil, err
		}
		metaKB, freeKB, err := parseSpace(out)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", m.Node.Host, err)
		}
		if freeKB < 2*metaKB+100*1024 {
			return nil, nil, fmt.Errorf("%s: not enough free disk to copy the metadata", m.Node.Host)
		}
		id, err := m.waitSelf(ctx)
		if err != nil {
			return nil, nil, err
		}
		role := l.RoleFor(id)
		if role == nil || role.Capacity == nil {
			return nil, nil, fmt.Errorf("%s has no storage role in the layout", m.Node.Host)
		}
		peers = append(peers, ExistingNode{ID: id, Addr: c.RPCPublicAddr, Zone: role.Zone, Capacity: *role.Capacity})
		zones = append(zones, role.Zone)
		p("  %-12s Garage %s, zone %s, %d GiB, metadata %d MiB", m.Node.Host, v, role.Zone, *role.Capacity>>30, metaKB/1024)
	}
	// Every existing node must already hold everything, or moving the layout
	// aside could leave the only copy of something unlisted.
	if rf > 1 {
		d, _, err := (&AddNode{}).behind(ctx, old)
		if err != nil {
			return nil, nil, err
		}
		if d != "" {
			return nil, nil, fmt.Errorf("the nodes' copies differ (%s); wait for them to sync first", d)
		}
	}
	if o.Zone == "" {
		o.Zone = NextZone(zones)
	}
	capacity := peers[0].Capacity
	for _, peer := range peers {
		if peer.Zone == o.Zone {
			return nil, nil, UsageError{"--zone must differ from the existing zones: " + strings.Join(zones, ", ")}
		}
		capacity = min(capacity, peer.Capacity)
	}
	inv, err := TakeInventory(ctx, old[0].Garage)
	if err != nil {
		return nil, nil, err
	}
	p("  healthy, region %s, %d buckets, %d keys", tc.Region, len(inv.Buckets), len(inv.Keys))

	p("checks on %s:", o.Host)
	workdir := o.Workdir
	if workdir == "" {
		// The same place as on the other nodes.
		workdir = "~/garage"
		if adopted {
			workdir = old[0].Node.Workdir
		}
	}
	s := Settings{Host: o.Host, SSHUser: o.SSHUser, ClusterName: o.Cluster, Workdir: workdir,
		CapacityGB: int(capacity >> 30), GarageVersion: version, Region: tc.Region}
	facts, checks := Preflight(ctx, nc, s, Options{})
	for _, c := range checks {
		p("  %-4s  %-20s %s", c.Status, c.Name, c.Detail)
		if c.Fix != "" && (c.Status == Fail || c.Status == Warn) {
			p("        → %s", c.Fix)
		}
	}
	if Blocking(checks) {
		return nil, nil, errors.New("checks failed; nothing was changed")
	}
	if adopted && strings.Contains(compose0, "network_mode: host") && facts.Platform.OS == "darwin" {
		return nil, nil, errors.New("the cluster uses host networking, which a Mac can't; the new node must be Linux")
	}
	probe := "nc -z -w 5 "
	if facts.Platform.OS == "darwin" {
		probe = "nc -z -G 5 "
	}
	for i, peer := range peers {
		host, port, err := net.SplitHostPort(peer.Addr)
		if err != nil {
			return nil, nil, err
		}
		if _, err := run(ctx, nc, checkTimeout, probe+sshexec.ShellQuote(host)+" "+port); err != nil {
			return nil, nil, fmt.Errorf("%s can't reach %s: open the RPC port between the nodes", o.Host, peer.Addr)
		}
		p("  PASS  %-20s reaches %s", "RPC port", old[i].Node.Host)
	}
	exists, err := run(ctx, nc, checkTimeout, "if [ -e "+sshexec.ShellQuote(path.Join(facts.Workdir, "meta", "node_key"))+" ]; then echo yes; fi")
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(exists) == "yes" {
		return nil, nil, fmt.Errorf("%s already holds Garage metadata in %s; move it aside or use --workdir", o.Host, facts.Workdir)
	}

	node := config.Node{
		Name: o.Host, Host: o.Host, SSHUser: o.SSHUser,
		Platform: facts.Platform.OS, Arch: facts.Platform.Arch, DockerKind: facts.DockerKind,
		DockerBin: facts.DockerBin, DockerHost: facts.DockerHost, Workdir: facts.Workdir,
	}
	now := time.Now().UTC()
	return &AddNodeState{
		Cluster: o.Cluster, New: node, NewFacts: *facts,
		NewAddr: net.JoinHostPort(nc.RemoteIP(), fmt.Sprint(Ports.RPC)), NewZone: o.Zone, Peers: peers, Capacity: capacity,
		Version: version, Region: tc.Region, Stamp: now.Format("20060102t150405"),
		Inventory: &inv, Done: map[string]bool{}, StartedAt: now,
	}, facts, nil
}
