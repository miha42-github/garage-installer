package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/sshexec"
)

// RunSilent is `garage-tui install --silent`: the same checks and steps as
// the TUI, printed as plain lines, with no prompts. Secrets are never
// printed; they're in the cluster file it reports at the end. A failed
// or interrupted run can be resumed by running the same command again.
func RunSilent(ctx context.Context, s Settings, peers []string, out io.Writer) error {
	p := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }

	if s.Host == "" {
		return errors.New("--host is required")
	}
	hosts := append([]string{s.Host}, peers...)
	if err := CheckHosts(hosts); err != nil {
		return err
	}
	if s.ClusterName == "" {
		s.ClusterName = DefaultClusterName(s.Host)
	}
	if err := config.ValidateClusterName(s.ClusterName); err != nil {
		return err
	}
	if s.CapacityGB <= 0 {
		return errors.New("--capacity must be greater than 0")
	}
	if err := ValidateRegion(s.Region); err != nil {
		return fmt.Errorf("--region: %w", err)
	}
	if path, err := config.ClusterPath(s.ClusterName); err != nil {
		return err
	} else if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("cluster %q already exists (%s); use --cluster to pick another name", s.ClusterName, path)
	}
	if s.GarageVersion == "" || s.GarageVersion == "latest" {
		v, err := LatestGarageVersion(ctx)
		if err != nil {
			v = FallbackGarageVersion
			p("note: couldn't reach Docker Hub (%s); using %s", TruncateOneLine(err.Error(), 80), v)
		}
		s.GarageVersion = v
	}

	st, err := LoadState(s.ClusterName)
	if err != nil {
		return err
	}
	if st != nil {
		if !st.SameNodes(s.SSHUser, hosts) {
			return fmt.Errorf("an unfinished install named %q targets %s on %s; use --cluster to pick another name", s.ClusterName, st.Settings.SSHUser, strings.Join(st.Hosts(), ", "))
		}
		p("resuming the install of %s started %s", s.ClusterName, st.StartedAt.Local().Format("2006-01-02 15:04"))
		s = st.Settings
	}

	// Every node passes its checks before anything is written to any.
	var clients []*sshexec.Client
	var found []*Facts
	defer func() {
		for _, c := range clients {
			_ = c.Close()
		}
	}()
	blocked := false
	for _, host := range hosts {
		p("connecting to %s@%s", s.SSHUser, host)
		client, err := sshexec.NewClient(host, 0, s.SSHUser)
		if err != nil {
			return err
		}
		clients = append(clients, client)

		p("pre-install checks on %s:", host)
		node := s
		node.Host = host
		facts, checks := Preflight(ctx, client, node, Options{Resuming: st != nil})
		for _, c := range checks {
			p("  %-4s  %-20s %s", c.Status, c.Name, c.Detail)
			if c.Fix != "" && (c.Status == Fail || c.Status == Warn) {
				p("        → %s", c.Fix)
			}
		}
		found = append(found, facts)
		blocked = blocked || Blocking(checks)
	}
	if blocked {
		return errors.New("pre-install checks failed; nothing was changed")
	}

	if st == nil {
		if st, err = NewState(s, found[0], clients[0].RemoteIP()); err != nil {
			return err
		}
		for i := 1; i < len(hosts); i++ {
			st.AddPeer(hosts[i], s.SSHUser, found[i], clients[i].RemoteIP())
		}
	} else {
		st.Facts = *found[0]
		for i := range st.Peers {
			st.Peers[i].Facts = *found[i+1]
		}
	}
	if err := st.Save(); err != nil {
		return fmt.Errorf("saving install state: %w", err)
	}

	for i, c := range clients {
		c.DockerBin, c.DockerHost = found[i].DockerBin, found[i].DockerHost
	}
	e := &Engine{Conn: clients[0], Garage: garage.New(clients[0]), State: st, Log: func(l string) { p("        %s", l) }}
	for _, c := range clients[1:] {
		e.Peers = append(e.Peers, Peer{Conn: c, Garage: garage.New(c)})
	}
	steps := e.Steps()
	p("installing Garage %s on %s (cluster %s):", s.GarageVersion, strings.Join(hosts, " and "), s.ClusterName)
	for i, step := range steps {
		p("  [%d/%d] %s", i+1, len(steps), step.Title)
		if err := step.Run(ctx, e); err != nil {
			p("        FAILED: %s", err)
			return fmt.Errorf("step %q failed; progress is saved, run the same command again to resume", step.Title)
		}
	}
	if err := st.Remove(); err != nil {
		p("note: couldn't remove the install state file: %v", err)
	}
	p("")
	p("Garage is installed and healthy.")
	for _, h := range hosts {
		p("  S3 endpoint   http://%s:%d   (region: %s)", h, Ports.S3, s.S3Region())
	}
	p("  Admin API     http://%s:%d", s.Host, Ports.Admin)
	if len(hosts) > 1 {
		p("  Writes need both nodes up; reads continue with one.")
	}
	p("  Config file   %s  (holds the admin token; mode 0600)", st.ClusterFile)
	p("  Dashboard     garage-tui -cluster %s", s.ClusterName)
	return nil
}

// DefaultClusterName derives a cluster name from a host name or alias.
func DefaultClusterName(host string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(host)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}
