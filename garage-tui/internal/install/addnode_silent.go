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
// anything is contacted.
func checkAddNodeCluster(cfg *config.GarageClusterFile, o AddNodeOptions, resuming bool) error {
	if len(cfg.Nodes) == 2 && !resuming {
		return UsageError{fmt.Sprintf("cluster %s already has two nodes", o.Cluster)}
	}
	if len(cfg.Nodes) != 1 && !resuming {
		return UsageError{"add-node grows a single-node cluster to two"}
	}
	n := cfg.Nodes[0]
	if n.Workdir == "" || n.SSHUser == "" {
		return UsageError{"the cluster file has no workdir or SSH user: not a garage-tui install"}
	}
	if !o.Rollback && strings.EqualFold(n.Host, o.Host) {
		return UsageError{"the new node must be a different machine from " + n.Host}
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
	if o.SSHUser == "" {
		o.SSHUser = "garage"
	}
	if o.Zone == "" {
		o.Zone = "dc2"
	}
	cfg, err := config.Load(file)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no cluster named %q (looked for %s)", o.Cluster, file)
	}
	if err != nil {
		return err
	}
	if err := checkAddNodeCluster(cfg, o, st != nil); err != nil {
		return err
	}
	// Once the cluster file records two nodes, the first is still the one
	// that was already there.
	oldNode := cfg.Nodes[0]

	connect := func(n config.Node) (*sshexec.Client, error) {
		p("connecting to %s@%s", n.SSHUser, n.Host)
		return sshexec.NewClient(n.Host, 0, n.SSHUser)
	}
	oc, err := connect(oldNode)
	if err != nil {
		return err
	}
	defer oc.Close()
	oc.DockerBin, oc.DockerHost = oldNode.DockerBin, oldNode.DockerHost
	oldFacts := facts(oldNode, oc)
	old := &Member{Node: oldNode, Conn: oc, Garage: garage.New(oc), Facts: oldFacts}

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
	if st.redoIfSameID() {
		p("the earlier run recorded the wrong ID for %s: reading it again", st.New.Host)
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
		p("Rollback puts %s back as a single node, as it was when it was stopped.", oldNode.Host)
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
			if !st.Done["canary"] {
				p("%s is still serving as before.", oldNode.Host)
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
	p("Cluster %s now has two nodes, with a copy of the data on each.", o.Cluster)
	p("  Dashboard   garage-tui -cluster %s", o.Cluster)
	p("  Backups     %s on %s, and %s here (both hold secrets)", a.backupDir(), oldNode.Host, backup)
	p("  Writes now need both nodes up; reads continue with one.")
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
	p("")
	p("What will change (cluster %s):", s.Cluster)
	p("  %-12s stops; metadata and config copied; old layout moved aside; replication_factor 1 → 2", a.Old.Node.Host)
	p("  %-12s gets %s with Garage %s, same secrets and region (%s)", s.New.Host, a.New.Facts.Workdir, s.Version, s.Region)
	p("  layout       new: %s in zone %s, %s in zone %s, %d GiB each", a.Old.Node.Host, s.OldZone, s.New.Host, s.NewZone, s.Capacity>>30)
	if inv := s.Inventory; inv != nil {
		p("  must survive %d buckets, %d keys", len(inv.Buckets), len(inv.Keys))
	}
	p("")
	p("The service is DOWN from the stop until the checks pass. Stop applications that write to it first.")
	p("Garage does not officially support changing replication_factor on an existing cluster.")
	p("If it goes wrong, --rollback restores the single node as it was when stopped.")
	p("")
}

// surveyAddNode reads both nodes and changes nothing.
func surveyAddNode(ctx context.Context, o AddNodeOptions, cfg *config.GarageClusterFile, old *Member, nc *sshexec.Client, p func(string, ...any)) (*AddNodeState, *Facts, error) {
	p("survey of %s (read-only):", old.Node.Host)
	toml, err := old.cat(ctx, "garage.toml")
	if err != nil {
		return nil, nil, err
	}
	tc, err := ParseNodeToml(toml)
	if err != nil {
		return nil, nil, err
	}
	if tc.ReplicationFactor != 1 {
		return nil, nil, fmt.Errorf("replication_factor is %d, not 1", tc.ReplicationFactor)
	}
	compose, err := old.cat(ctx, "docker-compose.yml")
	if err != nil {
		return nil, nil, err
	}
	version, err := ComposeVersion(compose)
	if err != nil {
		return nil, nil, err
	}
	if _, err := old.exec(ctx, checkTimeout, "test -f "+sshexec.ShellQuote(old.file("meta/cluster_layout"))); err != nil {
		return nil, nil, fmt.Errorf("no %s: is the workdir right?", old.file("meta/cluster_layout"))
	}
	h, err := old.Garage.GetClusterHealth(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("Garage on %s isn't answering: %w", old.Node.Host, err)
	}
	if h.Status != "healthy" {
		return nil, nil, fmt.Errorf("the cluster is %q; it must be healthy before it is changed", h.Status)
	}
	l, err := old.Garage.GetClusterLayout(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(l.Roles) != 1 || len(l.StagedRoleChanges) != 0 || l.Roles[0].Capacity == nil {
		return nil, nil, fmt.Errorf("expected one storage node and no staged changes; found %d and %d", len(l.Roles), len(l.StagedRoleChanges))
	}
	role := l.Roles[0]
	if role.Zone == o.Zone {
		return nil, nil, UsageError{"--zone must differ from the existing node's zone, " + role.Zone}
	}
	inv, err := TakeInventory(ctx, old.Garage)
	if err != nil {
		return nil, nil, err
	}
	p("  healthy, Garage %s, region %s, zone %s, %d GiB, %d buckets, %d keys", version, tc.Region, role.Zone, *role.Capacity>>30, len(inv.Buckets), len(inv.Keys))

	p("checks on %s:", o.Host)
	workdir := o.Workdir
	if workdir == "" {
		workdir = "~/garage"
	}
	s := Settings{Host: o.Host, SSHUser: o.SSHUser, ClusterName: o.Cluster, Workdir: workdir,
		CapacityGB: int(*role.Capacity >> 30), GarageVersion: version, Region: tc.Region}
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
	host, port, err := net.SplitHostPort(tc.RPCPublicAddr)
	if err != nil {
		return nil, nil, err
	}
	probe := "nc -z -w 5 "
	if facts.Platform.OS == "darwin" {
		probe = "nc -z -G 5 "
	}
	if _, err := run(ctx, nc, checkTimeout, probe+sshexec.ShellQuote(host)+" "+port); err != nil {
		return nil, nil, fmt.Errorf("%s can't reach %s: open the RPC port between the nodes", o.Host, tc.RPCPublicAddr)
	}
	p("  PASS  %-20s reaches %s", "RPC port", old.Node.Host)
	exists, err := run(ctx, nc, checkTimeout, "if [ -e "+sshexec.ShellQuote(path.Join(facts.Workdir, "meta", "node_key"))+" ]; then echo yes; fi")
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(exists) == "yes" {
		return nil, nil, fmt.Errorf("%s already holds Garage metadata in %s; move it aside or use --workdir", o.Host, facts.Workdir)
	}

	oldID, err := old.waitSelf(ctx)
	if err != nil {
		return nil, nil, err
	}
	node := config.Node{
		Name: o.Host, Host: o.Host, SSHUser: o.SSHUser,
		Platform: facts.Platform.OS, Arch: facts.Platform.Arch, DockerKind: facts.DockerKind,
		DockerBin: facts.DockerBin, DockerHost: facts.DockerHost, Workdir: facts.Workdir,
	}
	now := time.Now().UTC()
	return &AddNodeState{
		Cluster: o.Cluster, New: node, NewFacts: *facts,
		NewAddr: net.JoinHostPort(nc.RemoteIP(), fmt.Sprint(Ports.RPC)), OldAddr: tc.RPCPublicAddr, OldID: oldID,
		OldZone: role.Zone, NewZone: o.Zone, Capacity: *role.Capacity,
		Version: version, Region: tc.Region, Stamp: now.Format("20060102t150405"),
		Inventory: &inv, Done: map[string]bool{}, StartedAt: now,
	}, facts, nil
}
