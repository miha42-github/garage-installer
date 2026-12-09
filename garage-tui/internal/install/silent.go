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
func RunSilent(ctx context.Context, s Settings, out io.Writer) error {
	p := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }

	if s.Host == "" {
		return errors.New("--host is required")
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
		if st.Settings.Host != s.Host || st.Settings.SSHUser != s.SSHUser {
			return fmt.Errorf("an unfinished install named %q targets %s@%s; use --cluster to pick another name", s.ClusterName, st.Settings.SSHUser, st.Settings.Host)
		}
		p("resuming the install of %s started %s", s.ClusterName, st.StartedAt.Local().Format("2006-01-02 15:04"))
		s = st.Settings
	}

	p("connecting to %s@%s", s.SSHUser, s.Host)
	client, err := sshexec.NewClient(s.Host, 0, s.SSHUser)
	if err != nil {
		return err
	}
	defer client.Close()

	p("pre-install checks:")
	facts, checks := Preflight(ctx, client, s, Options{Resuming: st != nil})
	for _, c := range checks {
		p("  %-4s  %-20s %s", c.Status, c.Name, c.Detail)
		if c.Fix != "" && (c.Status == Fail || c.Status == Warn) {
			p("        → %s", c.Fix)
		}
	}
	if Blocking(checks) {
		return errors.New("pre-install checks failed; nothing was changed")
	}

	if st == nil {
		if st, err = NewState(s, facts, client.RemoteIP()); err != nil {
			return err
		}
	} else {
		st.Facts = *facts
	}
	if err := st.Save(); err != nil {
		return fmt.Errorf("saving install state: %w", err)
	}

	client.DockerBin, client.DockerHost = st.Facts.DockerBin, st.Facts.DockerHost
	e := &Engine{Conn: client, Garage: garage.New(client), State: st, Log: func(l string) { p("        %s", l) }}
	steps := e.Steps()
	p("installing Garage %s on %s (cluster %s):", s.GarageVersion, s.Host, s.ClusterName)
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
	p("  S3 endpoint   http://%s:%d   (region: %s)", s.Host, Ports.S3, s.S3Region())
	p("  Admin API     http://%s:%d", s.Host, Ports.Admin)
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
