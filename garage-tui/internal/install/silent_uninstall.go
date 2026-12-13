package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"garage-tui/internal/config"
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

	if cfg.AdoptedFrom != "" {
		return UsageError{"cluster " + o.Cluster + " was adopted, not installed by garage-tui, and can't be uninstalled here"}
	}
	if op := Unfinished(o.Cluster); op != "" {
		return fmt.Errorf("cluster %s has an unfinished %s: finish it, or run `garage-tui %s --cluster %s --rollback`, then uninstall", o.Cluster, op, op, o.Cluster)
	}
	for _, n := range cfg.Nodes {
		p("connecting to %s@%s", n.SSHUser, n.Host)
	}
	nodes, closeAll := ConnectNodes(cfg)
	defer closeAll()
	u := &Uninstaller{Cluster: cfg, Nodes: nodes, Log: func(s string) { p("        %s", s) }}

	step := func(i int, title string) { p("  [%d/3] %s", i, title) }
	// A node that fails doesn't stop the others; the cluster file stays until
	// every node is done, so a rerun can finish.
	var problems []error
	step(1, "stop and remove the container and image")
	if err := u.Stop(ctx); err != nil {
		problems = append(problems, err)
	}
	step(2, "data")
	if !o.DeleteData {
		for _, n := range cfg.Nodes {
			p("        data kept in %s on %s", n.Workdir, n.Host)
		}
	} else if err := u.DeleteData(ctx); err != nil {
		problems = append(problems, err)
	}
	step(3, "archive the cluster file")
	if len(problems) > 0 {
		p("        not archived: not every node is done")
		return errors.New("uninstall isn't finished. Run the same command again once the problem above is fixed")
	}
	if _, err := u.Forget(); err != nil {
		p("        FAILED: %s", err)
		return errors.New("the nodes are done but the cluster file wasn't archived; run the same command again")
	}
	p("")
	p("Uninstalled cluster %s. Docker, Colima and the service user were left alone.", o.Cluster)
	return nil
}
