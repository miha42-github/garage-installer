package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/sshexec"
)

// UpgradeOptions are the flags of `garage-tui upgrade`.
type UpgradeOptions struct {
	Cluster string
	// Version is the release to move to; empty or "latest" asks Docker Hub.
	Version string
	// Confirm equal to Cluster skips the typed confirmation.
	Confirm  string
	OneNode  bool
	Rollback bool
}

// RunUpgrade is `garage-tui upgrade`: survey every node, show what will
// change, wait for the cluster's name to be typed, then run the steps.
// Running it again after a failure resumes.
func RunUpgrade(ctx context.Context, o UpgradeOptions, in io.Reader, out io.Writer) error {
	p := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }
	switch {
	case o.Cluster == "":
		return UsageError{"--cluster is required"}
	case o.Cluster == "legacy":
		return UsageError{"the legacy cluster (config.json) can't be upgraded by garage-tui yet"}
	}
	file, err := config.ClusterPath(o.Cluster)
	if err != nil {
		return UsageError{err.Error()}
	}
	st, err := LoadUpgradeState(o.Cluster)
	if err != nil {
		return err
	}
	if o.Rollback && st == nil {
		return UsageError{"there is no unfinished upgrade of " + o.Cluster + " to roll back"}
	}
	if Unfinished(o.Cluster) == "add-node" {
		return UsageError{"an add-node of " + o.Cluster + " is unfinished; finish it, or roll it back, first"}
	}
	if st != nil && o.Version != "" && o.Version != "latest" && o.Version != st.To {
		return UsageError{fmt.Sprintf("an unfinished upgrade of %s is moving to %s; finish it, or --rollback", o.Cluster, st.To)}
	}
	cfg, err := config.Load(file)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no cluster named %q (looked for %s)", o.Cluster, file)
	}
	if err != nil {
		return err
	}
	if len(cfg.Nodes) == 0 {
		return UsageError{"the cluster file lists no node"}
	}

	var members []*Member
	for _, n := range cfg.Nodes {
		if n.Workdir == "" || n.SSHUser == "" {
			return UsageError{"the cluster file has no workdir or SSH user: not a garage-tui install"}
		}
		p("connecting to %s@%s", n.SSHUser, n.Host)
		c, err := sshexec.NewClient(n.Host, 0, n.SSHUser)
		if err != nil {
			return err
		}
		defer c.Close()
		c.DockerBin, c.DockerHost = n.DockerBin, n.DockerHost
		members = append(members, &Member{Node: n, Conn: c, Garage: garage.New(c), Facts: facts(n, c)})
	}

	resuming := st != nil
	if st == nil {
		if st, err = surveyUpgrade(ctx, o, cfg, members, p); err != nil {
			return err
		}
	} else {
		p("resuming the upgrade of %s from %s to %s started %s", o.Cluster, st.From, st.To, st.StartedAt.Local().Format("2006-01-02 15:04"))
	}
	u := &Upgrade{Cluster: cfg, State: st, Nodes: members, OneNode: o.OneNode, Log: func(l string) { p("        %s", l) }}
	confirm := AddNodeOptions{Cluster: o.Cluster, Confirm: o.Confirm}

	if o.Rollback {
		p("")
		p("Rollback stops every node, puts upgraded ones back on %s with the metadata copied", st.From)
		p("before their upgrade, and starts them. If every node was upgraded, anything written")
		p("since is lost.")
		if !confirmed(confirm, in, out) {
			return UsageError{"not confirmed; nothing was changed"}
		}
		return u.Rollback(ctx)
	}

	p("")
	p("What will change (cluster %s): Garage %s → %s", st.Cluster, st.From, st.To)
	for _, m := range members {
		p("  %-20s stops, metadata is copied, starts on %s", m.Node.Host, st.To)
	}
	if cfg.AdoptedFrom != "" {
		p("  Adopted cluster: only the image tag in each docker-compose.yml changes.")
	}
	p("  A test bucket and key are created for the run and removed at the end.")
	p("")
	if len(members) > 1 {
		p("One node at a time. Reads continue; WRITES FAIL while a node is restarting.")
	} else {
		p("The service is DOWN while the node restarts.")
	}
	p("Garage can't be downgraded in place: --rollback restores the metadata copies.")
	p("")
	if !confirmed(confirm, in, out) {
		return UsageError{"not confirmed; nothing was changed"}
	}
	if !resuming {
		base, err := config.BaseDir()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if err := writeLocalSecret(filepath.Join(base, "backups", o.Cluster+".before-upgrade-"+st.Stamp+".json"), b); err != nil {
			return err
		}
	}
	if err := st.Save(); err != nil {
		return err
	}

	steps := u.Steps()
	for i, step := range steps {
		p("  [%d/%d] %s", i+1, len(steps), step.Title)
		if err := step.Run(ctx, u); err != nil {
			again := "garage-tui upgrade --cluster " + o.Cluster
			if errors.Is(err, ErrPaused) {
				p("        %v", err)
				p("")
				p("Continue with:  %s", again)
				p("Or undo it:     %s --rollback", again)
				return nil
			}
			p("        FAILED: %s", err)
			p("")
			p("Progress is saved. Run the same command again to resume, or undo it with:")
			p("  %s --rollback", again)
			return fmt.Errorf("step %q failed", step.Title)
		}
	}
	if err := st.remove(); err != nil {
		p("note: couldn't remove the checkpoint file: %v", err)
	}
	p("")
	p("Cluster %s now runs Garage %s.", o.Cluster, st.To)
	p("  Each node keeps its pre-upgrade copy in backups/upgrade-%s (holds secrets).", st.Stamp)
	return nil
}

// surveyUpgrade reads every node and changes nothing.
func surveyUpgrade(ctx context.Context, o UpgradeOptions, cfg *config.GarageClusterFile, members []*Member, p func(string, ...any)) (*UpgradeState, error) {
	p("survey (read-only):")
	u := &Upgrade{Cluster: cfg}
	adopted := cfg.AdoptedFrom != ""
	from, region := "", ""
	for i, m := range members {
		if !adopted {
			if err := verifyWorkdir(ctx, m.Conn, m.Facts.Workdir); err != nil {
				return nil, fmt.Errorf("%s: %w", m.Node.Host, err)
			}
		}
		compose, err := m.cat(ctx, "docker-compose.yml")
		if err != nil {
			return nil, err
		}
		v, err := u.composeVersion(compose)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", m.Node.Host, err)
		}
		if from != "" && v != from {
			return nil, fmt.Errorf("the nodes run different versions (%s and %s); sort that out first", from, v)
		}
		from = v
		// The region is what the nodes run with, whatever the cluster file says.
		toml, err := m.cat(ctx, "garage.toml")
		if err != nil {
			return nil, err
		}
		r := tomlValue(toml, "s3_region")
		if r == "" || (i > 0 && r != region) {
			return nil, fmt.Errorf("%s: s3_region is %q, expected the same value on every node", m.Node.Host, r)
		}
		region = r
		if err := composeManages(ctx, m); err != nil {
			return nil, fmt.Errorf("%s: %w", m.Node.Host, err)
		}
		// The metadata is copied onto the same disk.
		out, err := m.exec(ctx, 2*time.Minute, spaceCommand(m))
		if err != nil {
			return nil, err
		}
		need, free, err := parseSpace(out)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", m.Node.Host, err)
		}
		if free < 2*need+1<<20 {
			return nil, fmt.Errorf("%s: %d MiB free, too little to copy %d MiB of metadata safely", m.Node.Host, free>>10, need>>10)
		}
		p("  %-20s Garage %s, metadata %d MiB, %d GiB free", m.Node.Host, v, need>>10, free>>20)
	}
	to := o.Version
	if to == "" || to == "latest" {
		var err error
		if to, err = LatestGarageVersion(ctx); err != nil {
			return nil, fmt.Errorf("finding the latest release (or pass --version): %w", err)
		}
	}
	if err := CheckUpgrade(from, to); err != nil {
		return nil, UsageError{err.Error()}
	}
	h, err := members[0].Garage.GetClusterHealth(ctx)
	if err != nil {
		return nil, fmt.Errorf("Garage on %s isn't answering: %w", members[0].Node.Host, err)
	}
	if h.Status != "healthy" || h.StorageNodesUp != len(members) {
		return nil, fmt.Errorf("the cluster is %q with %d of %d nodes up; it must be healthy before it is changed", h.Status, h.StorageNodesUp, len(members))
	}
	inv, err := TakeInventory(ctx, members[0].Garage)
	if err != nil {
		return nil, err
	}
	p("  healthy, %d of %d nodes, %d buckets, %d keys", h.StorageNodesUp, len(members), len(inv.Buckets), len(inv.Keys))
	now := time.Now().UTC()
	return &UpgradeState{
		Cluster: o.Cluster, From: from, To: to, Region: region,
		Stamp: now.Format("20060102t150405"), Done: map[string]bool{}, StartedAt: now,
	}, nil
}

// spaceCommand prints the size of a node's metadata and the free space in its
// workdir, both in KiB, which parseSpace reads.
func spaceCommand(m *Member) string {
	return fmt.Sprintf("du -sk %s | cut -f1; df -Pk %s | tail -1 | awk '{print $4}'",
		sshexec.ShellQuote(m.file("meta")), sshexec.ShellQuote(m.Facts.Workdir))
}

// parseSpace reads the two KiB figures: metadata size, then free space.
func parseSpace(out string) (need, free int64, err error) {
	f := strings.Fields(out)
	if len(f) != 2 {
		return 0, 0, fmt.Errorf("couldn't read disk space from %q", TruncateOneLine(out, 80))
	}
	if need, err = strconv.ParseInt(f[0], 10, 64); err == nil {
		free, err = strconv.ParseInt(f[1], 10, 64)
	}
	return need, free, err
}

// composeManages confirms that `up -d` would replace the running container with
// one on the same files and folders: compose must own it, and resolve its
// volumes to what is mounted now. Otherwise Garage could start on empty ones.
func composeManages(ctx context.Context, m *Member) error {
	running, err := m.exec(ctx, checkTimeout, m.Facts.dockerCmd("inspect -f '{{.Id}}' garage"))
	if err != nil {
		return fmt.Errorf("no garage container: %w", err)
	}
	owned, err := m.exec(ctx, time.Minute, m.Facts.composeCmd("ps -q garage"))
	if err != nil {
		return err
	}
	if strings.TrimSpace(owned) != strings.TrimSpace(running) {
		return errors.New("the garage container doesn't belong to the compose file in the workdir")
	}
	mounts, err := m.exec(ctx, checkTimeout, m.Facts.dockerCmd("inspect -f '{{json .Mounts}}' garage"))
	if err != nil {
		return err
	}
	resolved, err := m.exec(ctx, time.Minute, m.Facts.composeCmd("config --format json"))
	if err != nil {
		return err
	}
	return SameMounts([]byte(mounts), []byte(resolved))
}

// SameMounts compares `docker inspect` mounts with the garage service's
// volumes in `docker compose config --format json`.
func SameMounts(inspect, config []byte) error {
	var mounted []struct{ Source, Destination string }
	if err := json.Unmarshal(inspect, &mounted); err != nil {
		return fmt.Errorf("reading the container's mounts: %w", err)
	}
	var file struct {
		Services map[string]struct {
			Volumes []struct{ Source, Target string }
		}
	}
	if err := json.Unmarshal(config, &file); err != nil {
		return fmt.Errorf("reading the compose file: %w", err)
	}
	want := file.Services["garage"].Volumes
	if len(want) == 0 || len(want) != len(mounted) {
		return fmt.Errorf("the compose file has %d volumes, the running container %d", len(want), len(mounted))
	}
	have := map[string]string{}
	for _, v := range mounted {
		have[v.Destination] = v.Source
	}
	for _, v := range want {
		if have[v.Target] != v.Source {
			return fmt.Errorf("%s is mounted from %q, but the compose file says %q", v.Target, have[v.Target], v.Source)
		}
	}
	return nil
}
