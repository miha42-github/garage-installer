package installer

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"garage-tui/internal/config"
	"garage-tui/internal/install"
	"garage-tui/internal/tui/nav"
	"garage-tui/internal/tui/screens"
	"garage-tui/internal/tui/style"
)

type uPhase int

const (
	uConfirmStop uPhase = iota
	uStopping
	uAskData
	uDeleting
	uForgetting
	uDone
	uFailed
)

// UninstallModel walks through §7 "Uninstall": stop (type-to-confirm),
// then optionally delete data (a second type-to-confirm), then move the
// cluster file aside.
type UninstallModel struct {
	phase   uPhase
	width   int
	u       *install.Uninstaller
	dialog  screens.ConfirmDialog
	log     []string
	err     string
	deleted bool
	moved   string
	quit    bool
}

// NewUninstall builds the uninstall flow for a cluster whose nodes have
// been connected to (or found unreachable).
func NewUninstall(cfg *config.GarageClusterFile, nodes []install.UninstallNode) UninstallModel {
	text := fmt.Sprintf("This stops and removes the garage container and image for cluster %q.\nData is kept unless you choose to delete it next.\n", cfg.ClusterName)
	for _, n := range nodes {
		if n.Err != nil {
			text += fmt.Sprintf("%s can't be reached and will be left as it is; run this again once it is back.\n", n.Node.Host)
		}
	}
	return UninstallModel{
		u: &install.Uninstaller{Cluster: cfg, Nodes: nodes},
		dialog: screens.NewDeleteDialog("Stop and remove Garage on "+nodeHosts(cfg),
			text+"Type the cluster name to confirm:", cfg.ClusterName),
	}
}

func nodeHosts(cfg *config.GarageClusterFile) string {
	var h []string
	for _, n := range cfg.Nodes {
		h = append(h, n.Host)
	}
	return strings.Join(h, " and ")
}

func (m UninstallModel) Init() tea.Cmd { return nil }

type uStepMsg struct {
	log  []string
	err  error
	dest string
}

func (m UninstallModel) runCmd(f func(u *install.Uninstaller) (string, error)) tea.Cmd {
	u := m.u
	return func() tea.Msg {
		var lines []string
		u.Log = func(s string) { lines = append(lines, s) }
		dest, err := f(u)
		u.Log = nil
		return uStepMsg{log: lines, err: err, dest: dest}
	}
}

func (m UninstallModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case uStepMsg:
		m.log = append(m.log, msg.log...)
		if msg.err != nil {
			m.err, m.phase = msg.err.Error(), uFailed
			return m, nil
		}
		switch m.phase {
		case uStopping:
			m.phase = uAskData
			var where []string
			for _, n := range m.u.Cluster.Nodes {
				where = append(where, n.Workdir+" on "+n.Host)
			}
			m.dialog = screens.NewDeleteDialog("Delete Garage's data?",
				fmt.Sprintf("Delete %s: all objects, metadata, garage.toml and the compose file.\nThis cannot be undone. Type the cluster name to delete, or press Esc to keep the data:", strings.Join(where, " and ")),
				m.u.Cluster.ClusterName)
		case uDeleting:
			m.deleted = true
			m.phase = uForgetting
			return m, m.forget()
		case uForgetting:
			m.moved = msg.dest
			m.phase = uDone
			name := m.u.Cluster.ClusterName
			return m, func() tea.Msg { return nav.UninstalledMsg{Cluster: name} }
		}
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.quit = true
			return m, tea.Quit
		}
		switch m.phase {
		case uConfirmStop, uAskData:
			r := m.dialog.HandleKey(msg.Text, isEnter(msg), isEsc(msg), msg.Code == tea.KeyBackspace)
			switch {
			case r == screens.KeyResultCancelled && m.phase == uConfirmStop:
				return m, back
			case r == screens.KeyResultCancelled:
				m.phase = uForgetting
				m.log = append(m.log, "data kept")
				return m, m.forget()
			case r == screens.KeyResultSubmitted && m.phase == uConfirmStop:
				m.phase = uStopping
				return m, m.runCmd(func(u *install.Uninstaller) (string, error) { return "", u.Stop(context.Background()) })
			case r == screens.KeyResultSubmitted:
				m.phase = uDeleting
				return m, m.runCmd(func(u *install.Uninstaller) (string, error) { return "", u.DeleteData(context.Background()) })
			}
		case uDone, uFailed:
			if isEnter(msg) || isEsc(msg) || msg.String() == "q" {
				return m, back
			}
		}
	}
	return m, nil
}

func (m UninstallModel) forget() tea.Cmd {
	return m.runCmd(func(u *install.Uninstaller) (string, error) { return u.Forget() })
}

func (m UninstallModel) View() tea.View {
	if m.quit {
		return tea.NewView("")
	}
	width := m.width
	if width <= 0 {
		width = 100
	}
	header := style.Header.Width(width).Render(" GARAGE TUI · uninstall " + m.u.Cluster.ClusterName + " ")
	panel := style.Panel.Width(width - 2).Render(m.Body(width - 4))
	footer := style.Footer.Width(width).Render(m.Hint())
	v := tea.NewView(lipgloss.JoinVertical(lipgloss.Left, header, panel, footer))
	v.AltScreen = true
	return v
}

// Running reports whether an uninstall step is in progress.
func (m UninstallModel) Running() bool {
	return m.phase == uStopping || m.phase == uDeleting || m.phase == uForgetting
}

// Hint is the key help for the footer.
func (m UninstallModel) Hint() string {
	switch m.phase {
	case uConfirmStop:
		return "type the cluster name  [enter] confirm  [esc] cancel"
	case uAskData:
		return "type the cluster name to DELETE data  [esc] keep data"
	case uDone, uFailed:
		return "[enter] back to the menu"
	default:
		return "working …"
	}
}

// Body renders the current screen.
func (m UninstallModel) Body(width int) string {
	var body string
	switch m.phase {
	case uConfirmStop, uAskData:
		body = m.dialog.View(width)
	case uStopping:
		body = style.Active.Render("⋯ Stopping and removing the container …")
	case uDeleting:
		body = style.Active.Render("⋯ Deleting data …")
	case uForgetting:
		body = style.Active.Render("⋯ Moving the cluster file aside …")
	case uDone:
		var b strings.Builder
		b.WriteString(style.OK.Render("✓ Uninstalled "+m.u.Cluster.ClusterName) + "\n\n")
		if m.deleted {
			b.WriteString("  Data deleted.\n")
		} else {
			for _, n := range m.u.Cluster.Nodes {
				b.WriteString(fmt.Sprintf("  Data kept in %s on %s.\n", n.Workdir, n.Host))
			}
		}
		b.WriteString(fmt.Sprintf("  Cluster file moved to %s (not deleted: it holds the cluster's secrets).\n", m.moved))
		b.WriteString("  Docker and the service user were not touched.")
		body = b.String()
	case uFailed:
		body = style.Err.Render("Uninstall stopped: "+m.err) + "\n\n" + style.Dim.Render("Nothing after this step was done. The cluster file is unchanged; uninstall again once the problem is fixed.")
	}
	if len(m.log) > 0 {
		body += "\n\n" + renderLog(m.log, 8)
	}
	return strings.TrimRight(body, "\n")
}
