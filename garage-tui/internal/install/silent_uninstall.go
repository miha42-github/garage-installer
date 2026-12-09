package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"garage-tui/internal/config"
	"garage-tui/internal/sshexec"
)

// UsageError is a refused command line (exit code 2): nothing was touched.
type UsageError struct{ Msg string }

func (e UsageError) Error() string { return e.Msg }

// UninstallOptions are the flags of `garage-tui uninstall --silent`.
type UninstallOptions struct {
	Cluster    string
	DeleteData bool
	// Confirm must equal Cluster for DeleteData: the headless form of the
	// TUI's type-the-cluster-name prompt.
	Confirm string
}

// RunSilentUninstall is `garage-tui uninstall --silent` (PHASE_3 §7.1): the
// TUI's Uninstall steps, printed as plain lines. Data is kept unless
// DeleteData and a matching Confirm are both given. Running it again after
// a failure finishes the job; after success it reports the cluster as
// already uninstalled.
func RunSilentUninstall(ctx context.Context, o UninstallOptions, out io.Writer) error {
	p := func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }

	switch {
	case o.Cluster == "":
		return UsageError{"--cluster is required"}
	case o.Cluster == "legacy":
		return UsageError{"the legacy cluster (config.json, installed by the Deno wizard) can't be uninstalled here"}
	case o.Confirm != "" && !o.DeleteData:
		return UsageError{"--confirm only goes with --delete-data"}
	case o.DeleteData && o.Confirm != o.Cluster:
		return UsageError{fmt.Sprintf("--delete-data removes all objects and can't be undone: add --confirm %s to proceed", o.Cluster)}
	}
	if err := config.ValidateClusterName(o.Cluster); err != nil {
		return UsageError{err.Error()}
	}

	path, err := config.ClusterPath(o.Cluster)
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		if done, _ := filepath.Glob(path + ".uninstalled-*"); len(done) > 0 {
			p("cluster %s is already uninstalled (%s)", o.Cluster, filepath.Base(done[len(done)-1]))
			return nil
		}
		return fmt.Errorf("no cluster named %q (looked for %s)", o.Cluster, path)
	}
	if err != nil {
		return err
	}

	u := &Uninstaller{Cluster: cfg, Log: func(s string) { p("        %s", s) }}
	n, err := u.node()
	if err != nil {
		return err
	}

	p("connecting to %s@%s", n.SSHUser, n.Host)
	client, err := sshexec.NewClient(n.Host, 0, n.SSHUser)
	if err != nil {
		return err
	}
	defer client.Close()
	client.DockerBin, client.DockerHost = n.DockerBin, n.DockerHost
	u.Conn = client

	exists, err := u.workdirExists(ctx, n.Workdir)
	if err != nil {
		return err
	}

	step := func(i int, title string) { p("  [%d/3] %s", i, title) }
	fail := func(err error) error {
		p("        FAILED: %s", err)
		return errors.New("uninstall stopped; nothing further was changed. Run the same command again to finish")
	}

	step(1, "stop and remove the container and image")
	if exists {
		if err := u.Stop(ctx); err != nil {
			return fail(err)
		}
	} else {
		p("        %s is already gone: nothing to stop", n.Workdir)
	}

	step(2, "data")
	switch {
	case !o.DeleteData:
		p("        data kept in %s", n.Workdir)
	case !exists:
		p("        already deleted")
	default:
		if err := u.DeleteData(ctx); err != nil {
			return fail(err)
		}
	}

	step(3, "archive the cluster file")
	if _, err := u.Forget(); err != nil {
		return fail(err)
	}
	p("")
	p("Uninstalled cluster %s. Docker, Colima and the %s user were left alone.", o.Cluster, n.SSHUser)
	return nil
}

// workdirExists reports whether the node's workdir is there. An SSH
// failure is an error, not "gone".
func (u *Uninstaller) workdirExists(ctx context.Context, w string) (bool, error) {
	out, err := run(ctx, u.Conn, checkTimeout, "if [ -d "+sshexec.ShellQuote(w)+" ]; then echo yes; else echo no; fi")
	if err != nil {
		return false, fmt.Errorf("checking %s: %s", w, remoteErr(err))
	}
	return strings.TrimSpace(out) == "yes", nil
}
