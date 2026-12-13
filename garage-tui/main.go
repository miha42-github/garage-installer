// Command garage-tui installs, monitors and manages Garage clusters. With
// no arguments it opens the shell (internal/tui/shell): one TUI with
// Clusters, Install, Monitor, Manage, Maintain and Uninstall. `garage-tui install
// --silent ...` installs without any TUI, and `garage-tui monitor --json`
// prints the monitor's data as JSON lines. See docs/plans/PHASE_3_GARAGE_INSTALLER.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/install"
	"garage-tui/internal/nodesetup"
	"garage-tui/internal/tui/shell"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "install":
			os.Exit(runInstall(os.Args[2:]))
		case "add-node":
			os.Exit(runAddNode(os.Args[2:]))
		case "adopt":
			os.Exit(runAdopt(os.Args[2:]))
		case "upgrade":
			os.Exit(runUpgrade(os.Args[2:]))
		case "tls":
			os.Exit(runTLS(os.Args[2:]))
		case "uninstall":
			os.Exit(runUninstall(os.Args[2:]))
		case "node-setup":
			os.Exit(runNodeSetup(os.Args[2:]))
		case "monitor":
			os.Exit(runMonitor(os.Args[2:]))
		}
	}

	configPath := flag.String("config", "", "preselect a cluster config file")
	clusterName := flag.String("cluster", "", "preselect ~/.garage-installer/clusters/<name>.json")
	interval := flag.Duration("interval", 2*time.Second, "polling interval for metrics (1s-10s; +/- in Monitor)")
	flag.Usage = usage
	flag.Parse()
	if *configPath != "" && *clusterName != "" {
		fmt.Fprintln(os.Stderr, "garage-tui: use either -config or -cluster, not both")
		os.Exit(2)
	}
	os.Exit(runShell(shell.Options{Interval: *interval, Cluster: *clusterName, ConfigPath: *configPath}))
}

func usage() {
	fmt.Fprint(os.Stderr, `garage-tui: install, monitor and manage Garage clusters

  garage-tui [-cluster NAME | -config FILE] [-interval 2s]
      Open the shell. Without flags the legacy ~/.garage-installer/config.json
      cluster is selected if it exists.

  garage-tui install
      Open the shell at Install.

  garage-tui install --silent --host HOST [--host HOST2] [--user garage] [--cluster NAME]
                     [--workdir ~/garage] [--capacity 100] [--version latest]
                     [--region us-east-1]
      Install one node, or two with --host twice, without the TUI. Re-run the same
      command to resume.

  garage-tui uninstall --silent --cluster NAME [--delete-data --confirm NAME]
      Stop and remove a cluster installed by garage-tui, without the TUI. The
      data is kept unless you pass both --delete-data and --confirm NAME (the
      cluster name, typed again). The cluster file is archived, not deleted.
      Run it again after a failure to finish. Exit codes: 0 done, 1 failed,
      2 refused (bad flags).

  garage-tui add-node --cluster NAME --host HOST [--user USER] [--workdir DIR]
                      [--zone ZONE] [--confirm NAME] | --rollback
      Grow a cluster from one node to two, or two to three, with a copy of the
      data on every node. The service is down meanwhile.

  garage-tui upgrade --cluster NAME [--version v2.6.0] [--one-node] [--confirm NAME]
                     | --rollback
      Move a cluster to a newer Garage release of the same major version, one
      node at a time. Reads continue on two nodes; writes fail while a node
      restarts. Run it again to resume.

  garage-tui install --silent --host HOST [--host HOST2] ... --tls
                     [--tls-port 3443] [--tls-name EXTRA]...
      Install, then turn on HTTPS (see below).

  garage-tui tls enable|disable --cluster NAME [--port 3443] [--name EXTRA]...
                     [--confirm NAME]
      HTTPS for the S3 API: a proxy on each node, with certificates from an
      authority created on this computer. Garage isn't restarted. Run enable
      again to renew certificates.

  garage-tui adopt --name NAME --user USER [--from FILE]
      Give a cluster installed by the Deno wizard a garage-tui cluster file.
      Reads config.json and every node; changes neither.

  garage-tui node-setup --os ubuntu|macos --host HOST [--user garage] [--key FILE]
      Print the one-time checklist for preparing a node (the service user,
      your workstation's SSH key, Docker or Colima), with the host, user and
      key filled in. Nothing is run. The Install screen shows the same steps.

  garage-tui monitor --json [-cluster NAME | -config FILE] [-i 2s] [-n 0]
      Print one JSON object per poll (metrics, rates, health) without the TUI.
      -n 0 runs until Ctrl+C. The first poll has no rates yet (null). Status
      is fetched every 5s and buckets/keys every 15s; in between those
      fields are null and statusFetched/listsFetched are false.
`)
}

func runShell(opts shell.Options) int {
	final, err := tea.NewProgram(shell.New(opts)).Run()
	if m, ok := final.(shell.Model); ok {
		m.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "garage-tui:", err)
		return 1
	}
	return 0
}

func runNodeSetup(args []string) int {
	fs := flag.NewFlagSet("node-setup", flag.ContinueOnError)
	fs.Usage = usage
	osName := fs.String("os", "", "node OS: ubuntu or macos")
	host := fs.String("host", "", "SSH host or ~/.ssh/config alias of the node")
	user := fs.String("user", "garage", "unprivileged service user to create on the node")
	key := fs.String("key", "", "your workstation's public key file (default: the first of id_ed25519, id_ecdsa, id_rsa)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	nodeOS, ok := nodesetup.ParseOS(*osName)
	if !ok {
		fmt.Fprintln(os.Stderr, "garage-tui node-setup: --os must be ubuntu or macos")
		return 2
	}
	if *key == "" {
		*key = nodesetup.FindPublicKey()
	}
	fmt.Print(nodesetup.Guide(nodesetup.Params{OS: nodeOS, Host: *host, User: *user, KeyPath: *key}))
	return 0
}

func runUninstall(args []string) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.Usage = usage
	silent := fs.Bool("silent", false, "uninstall without the TUI")
	cluster := fs.String("cluster", "", "cluster name (~/.garage-installer/clusters/NAME.json)")
	deleteData := fs.Bool("delete-data", false, "also delete the node's data (needs --confirm)")
	confirm := fs.String("confirm", "", "the cluster name again, to confirm --delete-data")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*silent {
		fmt.Fprintln(os.Stderr, "garage-tui uninstall: add --silent, or use the Uninstall section of the TUI (run garage-tui with no arguments)")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := install.RunSilentUninstall(ctx, install.UninstallOptions{Cluster: *cluster, DeleteData: *deleteData, Confirm: *confirm}, os.Stdout)
	var usageErr install.UsageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &usageErr):
		fmt.Fprintln(os.Stderr, "garage-tui uninstall:", err)
		return 2
	default:
		fmt.Fprintln(os.Stderr, "garage-tui uninstall:", err)
		return 1
	}
}

func runAddNode(args []string) int {
	fs := flag.NewFlagSet("add-node", flag.ContinueOnError)
	fs.Usage = usage
	var o install.AddNodeOptions
	fs.StringVar(&o.Cluster, "cluster", "", "cluster name (~/.garage-installer/clusters/NAME.json)")
	fs.StringVar(&o.Host, "host", "", "SSH host or ~/.ssh/config alias of the joining node")
	fs.StringVar(&o.SSHUser, "user", "", "service user on the joining node (default: the first node's)")
	fs.StringVar(&o.Workdir, "workdir", "", "workdir on the joining node (default ~/garage; for an adopted cluster, the first node's)")
	fs.StringVar(&o.Zone, "zone", "", "zone of the joining node (default: the next after the existing ones)")
	fs.StringVar(&o.Confirm, "confirm", "", "the cluster name, to proceed without being asked")
	fs.BoolVar(&o.Rollback, "rollback", false, "undo an unfinished add-node")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := install.RunAddNode(ctx, o, os.Stdin, os.Stdout)
	var usageErr install.UsageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &usageErr):
		fmt.Fprintln(os.Stderr, "garage-tui add-node:", err)
		return 2
	default:
		fmt.Fprintln(os.Stderr, "garage-tui add-node:", err)
		return 1
	}
}

func runAdopt(args []string) int {
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	fs.Usage = usage
	var o install.AdoptOptions
	fs.StringVar(&o.Name, "name", "", "name of the new cluster file")
	fs.StringVar(&o.User, "user", "", "service user that runs the containers on every node")
	fs.StringVar(&o.From, "from", "", "the wizard's config file (default ~/.garage-installer/config.json)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := install.RunAdopt(ctx, o, os.Stdout)
	var usageErr install.UsageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &usageErr):
		fmt.Fprintln(os.Stderr, "garage-tui adopt:", err)
		return 2
	default:
		fmt.Fprintln(os.Stderr, "garage-tui adopt:", err)
		return 1
	}
}

func runUpgrade(args []string) int {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	fs.Usage = usage
	var o install.UpgradeOptions
	fs.StringVar(&o.Cluster, "cluster", "", "cluster name (~/.garage-installer/clusters/NAME.json)")
	fs.StringVar(&o.Version, "version", "", "Garage release to move to (default latest)")
	fs.StringVar(&o.Confirm, "confirm", "", "the cluster name, to proceed without being asked")
	fs.BoolVar(&o.OneNode, "one-node", false, "stop after upgrading one node")
	fs.BoolVar(&o.Rollback, "rollback", false, "undo an unfinished upgrade")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := install.RunUpgrade(ctx, o, os.Stdin, os.Stdout)
	var usageErr install.UsageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &usageErr):
		fmt.Fprintln(os.Stderr, "garage-tui upgrade:", err)
		return 2
	default:
		fmt.Fprintln(os.Stderr, "garage-tui upgrade:", err)
		return 1
	}
}

func runTLS(args []string) int {
	if len(args) == 0 || (args[0] != "enable" && args[0] != "disable") {
		fmt.Fprintln(os.Stderr, "garage-tui tls: say enable or disable")
		return 2
	}
	fs := flag.NewFlagSet("tls", flag.ContinueOnError)
	fs.Usage = usage
	o := install.TLSOptions{Disable: args[0] == "disable"}
	fs.StringVar(&o.Cluster, "cluster", "", "cluster name (~/.garage-installer/clusters/NAME.json)")
	fs.IntVar(&o.Port, "port", 0, "HTTPS port (default 3443)")
	fs.Func("name", "extra DNS name or address for the certificates; repeatable", func(v string) error {
		o.Names = append(o.Names, v)
		return nil
	})
	fs.StringVar(&o.Confirm, "confirm", "", "the cluster name, to proceed without being asked")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := install.RunTLS(ctx, o, os.Stdin, os.Stdout)
	var usageErr install.UsageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &usageErr):
		fmt.Fprintln(os.Stderr, "garage-tui tls:", err)
		return 2
	default:
		fmt.Fprintln(os.Stderr, "garage-tui tls:", err)
		return 1
	}
}

func runInstall(args []string) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.Usage = usage
	silent := fs.Bool("silent", false, "install without the TUI")
	var hosts []string
	fs.Func("host", "SSH host or ~/.ssh/config alias of a node; give it twice for two nodes", func(v string) error {
		hosts = append(hosts, v)
		return nil
	})
	user := fs.String("user", "garage", "unprivileged service user on every node")
	cluster := fs.String("cluster", "", "cluster name (default: derived from --host)")
	workdir := fs.String("workdir", "~/garage", "workdir on the node, inside the user's home")
	capacity := fs.Int("capacity", 100, "capacity in GiB")
	version := fs.String("version", "latest", "Garage version tag, or latest")
	region := fs.String("region", install.DefaultRegion, "S3 region clients sign with (garage.toml s3_region)")
	withTLS := fs.Bool("tls", false, "turn on HTTPS once installed (with --silent; the TUI asks)")
	var tlsOpts install.TLSOptions
	fs.IntVar(&tlsOpts.Port, "tls-port", install.TLSPort, "HTTPS port")
	fs.Func("tls-name", "extra DNS name or address for the certificates; repeatable", func(v string) error {
		tlsOpts.Names = append(tlsOpts.Names, v)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*silent {
		return runShell(shell.Options{Interval: 2 * time.Second, StartIn: "install"})
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var host string
	var peers []string
	if len(hosts) > 0 {
		host, peers = hosts[0], hosts[1:]
	}
	if *withTLS {
		// Refused now rather than after the install.
		if err := install.CheckTLSSettings(tlsOpts.Port, tlsOpts.Names); err != nil {
			fmt.Fprintln(os.Stderr, "garage-tui install:", err)
			return 2
		}
	}
	if *cluster == "" && host != "" {
		*cluster = install.DefaultClusterName(host)
	}
	err := install.RunSilent(ctx, install.Settings{
		ClusterName: *cluster, Host: host, SSHUser: *user, Workdir: *workdir,
		CapacityGB: *capacity, GarageVersion: *version, Region: *region,
	}, peers, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "garage-tui install:", err)
		return 1
	}
	if *withTLS {
		// Asking for HTTPS with the install is the confirmation.
		tlsOpts.Cluster, tlsOpts.Confirm = *cluster, *cluster
		fmt.Println("\nTurning on HTTPS:")
		if err := install.RunTLS(ctx, tlsOpts, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "garage-tui install: the cluster is installed, but HTTPS failed:", err)
			fmt.Fprintf(os.Stderr, "Try again with: garage-tui tls enable --cluster %s\n", *cluster)
			return 1
		}
	}
	return 0
}
