// Command garage-tui is a standalone status/monitoring dashboard for a
// 2-node Garage cluster. It runs alongside (not instead of) the Deno
// wizard in the parent repo — see NEW_TUI_PLAN.md and
// PHASE_1_GARAGE_INSTALLER.md for the design.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/poller"
	"garage-tui/internal/sshexec"
	"garage-tui/internal/tui"
)

func main() {
	configPath := flag.String("config", "", "path to garage-cluster config.json (default: ~/.garage-installer/config.json)")
	interval := flag.Duration("interval", 5*time.Second, "polling interval")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "garage-tui: loading config:", err)
		os.Exit(1)
	}

	var nodes []poller.Node
	var clients []*sshexec.Client
	for _, n := range cfg.Nodes {
		client, err := sshexec.NewClient(n.Host, 0, "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "garage-tui: connecting to %s (%s): %v\n", n.Name, n.Host, err)
			continue
		}
		clients = append(clients, client)
		nodes = append(nodes, poller.Node{Alias: n.Host, Source: garage.New(client)})
	}
	defer func() {
		for _, c := range clients {
			_ = c.Close()
		}
	}()

	if len(nodes) == 0 {
		fmt.Fprintln(os.Stderr, "garage-tui: could not connect to any configured node")
		os.Exit(1)
	}

	model := tui.NewModel(nodes, *interval)
	program := tea.NewProgram(model)
	if _, err := program.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "garage-tui:", err)
		os.Exit(1)
	}
}
