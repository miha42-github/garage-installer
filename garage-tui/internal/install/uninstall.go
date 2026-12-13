package install

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"garage-tui/internal/config"
	"garage-tui/internal/sshexec"
)

// Uninstaller removes a cluster installed by this package (§7, "Uninstall"):
// one node or several. Docker, Colima and the service user are never
// touched.
type Uninstaller struct {
	Cluster *config.GarageClusterFile
	// Nodes is one entry per node of the cluster, in the file's order.
	Nodes []UninstallNode
	Log   func(string)
}

// UninstallNode is one node and the connection to it. Err says why there is
// none: the node is reported and left alone, and a later run finishes it.
type UninstallNode struct {
	Node config.Node
	Conn Runner
	Err  error
}

func (u *Uninstaller) logf(format string, args ...any) {
	if u.Log != nil {
		u.Log(fmt.Sprintf(format, args...))
	}
}

// ConnectNodes opens an SSH connection to every node of the cluster. close
// releases them.
func ConnectNodes(cfg *config.GarageClusterFile) (nodes []UninstallNode, closeAll func()) {
	var clients []*sshexec.Client
	for _, n := range cfg.Nodes {
		un := UninstallNode{Node: n}
		c, err := sshexec.NewClient(n.Host, 0, n.SSHUser)
		if err != nil {
			un.Err = err
		} else {
			c.DockerBin, c.DockerHost = n.DockerBin, n.DockerHost
			un.Conn = c
			clients = append(clients, c)
		}
		nodes = append(nodes, un)
	}
	return nodes, func() {
		for _, c := range clients {
			_ = c.Close()
		}
	}
}

// each runs f on every node, finishing the reachable ones even when another
// fails, and reports all that didn't work.
func (u *Uninstaller) each(f func(n config.Node, conn Runner, logf func(string, ...any)) error) error {
	if u.Cluster == nil || len(u.Nodes) == 0 || len(u.Nodes) != len(u.Cluster.Nodes) {
		return errors.New("uninstall needs every node of the cluster")
	}
	var failed []string
	for _, un := range u.Nodes {
		n := un.Node
		logf := u.logf
		if len(u.Nodes) > 1 {
			logf = func(format string, args ...any) { u.logf(n.Host+": "+format, args...) }
		}
		var err error
		switch {
		case un.Err != nil:
			err = fmt.Errorf("can't connect: %v", un.Err)
		case n.Workdir == "":
			err = errors.New("cluster file has no workdir: not a garage-tui install")
		default:
			err = f(n, un.Conn, logf)
		}
		if err != nil {
			logf("NOT done: %s", TruncateOneLine(err.Error(), 200))
			failed = append(failed, n.Host+": "+TruncateOneLine(err.Error(), 200))
		}
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

// Unfinished names the change to a cluster that was interrupted, "add-node" or
// "upgrade", or "" if there is none. Another change, or an uninstall, has to
// wait until it is finished or rolled back.
func Unfinished(cluster string) string {
	if s, err := LoadAddNodeState(cluster); err == nil && s != nil {
		return "add-node"
	}
	if s, err := LoadUpgradeState(cluster); err == nil && s != nil {
		return "upgrade"
	}
	return ""
}

func facts(n config.Node, conn Runner) *Facts {
	f := &Facts{DockerBin: n.DockerBin, DockerHost: n.DockerHost, Workdir: n.Workdir}
	// Same plugin-or-standalone detection as Preflight.
	if _, ok := f.detectCompose(context.Background(), conn); !ok {
		f.Compose = "compose" // let `compose down` report the real error
	}
	return f
}

// verifyWorkdir confirms the workdir is ours before anything in it is
// removed: an absolute path strictly inside the service user's home that
// contains the garage.toml and docker-compose.yml this installer writes.
func verifyWorkdir(ctx context.Context, conn Runner, w string) error {
	home, err := run(ctx, conn, checkTimeout, `printf '%s' "$HOME"`)
	if err != nil {
		return fmt.Errorf("reading $HOME: %s", remoteErr(err))
	}
	home = strings.TrimSpace(home)
	w = path.Clean(w)
	if home == "" || !path.IsAbs(w) || w == home || !strings.HasPrefix(w, home+"/") {
		return fmt.Errorf("refusing: workdir %q is not inside the service user's home %q", w, home)
	}
	q := sshexec.ShellQuote
	out, err := run(ctx, conn, checkTimeout, "head -1 "+q(path.Join(w, "garage.toml"))+" && head -1 "+q(path.Join(w, "docker-compose.yml")))
	if err != nil || strings.Count(out, generatedMarker) != 2 {
		return fmt.Errorf("refusing: %s doesn't contain this installer's garage.toml and docker-compose.yml", w)
	}
	return nil
}

// workdirExists reports whether the node's workdir is there. An SSH
// failure is an error, not "gone".
func workdirExists(ctx context.Context, conn Runner, w string) (bool, error) {
	out, err := run(ctx, conn, checkTimeout, "if [ -d "+sshexec.ShellQuote(w)+" ]; then echo yes; else echo no; fi")
	if err != nil {
		return false, fmt.Errorf("checking %s: %s", w, remoteErr(err))
	}
	return strings.TrimSpace(out) == "yes", nil
}

// Stop stops and removes the container (compose down) and the image on
// every node. Data stays. A node whose workdir is already gone is done.
func (u *Uninstaller) Stop(ctx context.Context) error {
	return u.each(func(n config.Node, conn Runner, logf func(string, ...any)) error {
		exists, err := workdirExists(ctx, conn, n.Workdir)
		if err != nil {
			return err
		}
		if !exists {
			logf("%s is already gone: nothing to stop", n.Workdir)
			return nil
		}
		if err := verifyWorkdir(ctx, conn, n.Workdir); err != nil {
			return err
		}
		f := facts(n, conn)
		if c, ok := conn.(Conn); ok {
			removed, err := removeProxy(ctx, &Member{Node: n, Conn: c, Facts: f})
			if err != nil {
				return fmt.Errorf("removing the HTTPS proxy: %w", err)
			}
			if removed {
				logf("HTTPS proxy removed")
			}
		}
		if _, err := run(ctx, conn, 2*time.Minute, f.composeCmd("down")); err != nil {
			return fmt.Errorf("compose down: %s", TruncateOneLine(remoteErr(err), 200))
		}
		logf("container stopped and removed")
		ref := Image + ":" + u.Cluster.Cluster.GarageVersion
		if _, err := run(ctx, conn, time.Minute, f.dockerCmd("image rm "+sshexec.ShellQuote(ref))); err != nil {
			logf("image %s kept: %s", ref, TruncateOneLine(remoteErr(err), 120))
		} else {
			logf("image %s removed", ref)
		}
		return nil
	})
}

// DeleteData removes the whole workdir on every node: data, metadata,
// garage.toml and docker-compose.yml. Call only after the type-to-confirm.
func (u *Uninstaller) DeleteData(ctx context.Context) error {
	return u.each(func(n config.Node, conn Runner, logf func(string, ...any)) error {
		exists, err := workdirExists(ctx, conn, n.Workdir)
		if err != nil {
			return err
		}
		if !exists {
			logf("already deleted")
			return nil
		}
		if err := verifyWorkdir(ctx, conn, n.Workdir); err != nil {
			return err
		}
		f := facts(n, conn)
		if out, _ := run(ctx, conn, checkTimeout, f.dockerCmd(`ps -a --filter 'name=^garage$' --format '{{.Names}}'`)); strings.TrimSpace(out) != "" {
			return errors.New("refusing: the garage container still exists; stop it first")
		}
		if _, err := run(ctx, conn, 5*time.Minute, "rm -rf "+sshexec.ShellQuote(path.Clean(n.Workdir))); err != nil {
			return fmt.Errorf("removing %s: %s", n.Workdir, remoteErr(err))
		}
		logf("deleted %s", n.Workdir)
		return nil
	})
}

// Forget renames the local cluster file aside. Never deletes it.
func (u *Uninstaller) Forget() (string, error) {
	dest, err := config.RenameUninstalled(u.Cluster.ClusterName, time.Now().Format("2006-01-02T150405"))
	if err != nil {
		return "", err
	}
	u.logf("cluster file moved to %s", dest)
	return dest, nil
}
