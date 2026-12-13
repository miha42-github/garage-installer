// Package shell is garage-tui's single entry point: a menu of sections
// (Clusters, Install, Monitor, Manage, Maintain, Uninstall) beside a content
// pane. Each section is a component (internal/tui's dashboard,
// internal/tui/installer's install and uninstall flows, internal/tui/maintain) rendered inside
// the shell's frame; sections hand focus back with nav.BackMsg instead of
// quitting.
package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"garage-tui/internal/clusterconn"
	"garage-tui/internal/config"
	"garage-tui/internal/install"
	"garage-tui/internal/poller"
	"garage-tui/internal/sshexec"
	"garage-tui/internal/tui"
	"garage-tui/internal/tui/installer"
	"garage-tui/internal/tui/maintain"
	"garage-tui/internal/tui/nav"
	"garage-tui/internal/tui/style"
)

type section int

const (
	secClusters section = iota
	secInstall
	secMonitor
	secManage
	secMaintain
	secUninstall
	secQuit
)

var menu = []struct {
	sec   section
	label string
	desc  string
}{
	{secClusters, "Clusters", "Choose which cluster Monitor, Manage and Uninstall work on."},
	{secInstall, "Install", "Install Garage on one or two nodes. A third is added under Maintain."},
	{secMonitor, "Monitor", "Live health, quorum, partitions and per-node status."},
	{secManage, "Manage", "Buckets and keys: create, delete, grant and revoke access."},
	{secMaintain, "Maintain", "Upgrade Garage, add a node, turn on HTTPS, or adopt a Deno wizard cluster."},
	{secUninstall, "Uninstall", "Stop and remove a cluster installed by garage-tui, optionally deleting its data."},
	{secQuit, "Quit", ""},
}

const menuWidth = 22

// Cluster is one entry in the cluster list.
type Cluster struct {
	Name   string // cluster name, or "legacy" for config.json
	Label  string
	Path   string
	Legacy bool
	Cfg    *config.GarageClusterFile
	Err    string
}

// Options configure the shell at startup.
type Options struct {
	Interval   time.Duration
	Cluster    string // preselect clusters/<name>.json
	ConfigPath string // preselect an explicit config file
	StartIn    string // "install" opens the Install section
}

// Model is the shell.
type Model struct {
	opts          Options
	width, height int

	menuIdx     int
	inContent   bool
	clusters    []Cluster
	clusterIdx  int
	current     *Cluster
	connecting  string
	connErr     string
	dash        *tui.Model
	dashClients []*sshexec.Client
	inst        installer.Model
	uninst      *installer.UninstallModel
	uninstClose func() // releases the uninstall's node connections
	uninstBusy  bool
	uninstErr   string
	notice      string
	maint       maintain.Model
	quitAsked   bool // asked to quit once while a change was running
	quitting    bool
}

// New builds the shell.
func New(opts Options) Model {
	if opts.Interval <= 0 {
		opts.Interval = 5 * time.Second
	}
	m := Model{opts: opts, inst: installer.New(), maint: maintain.New(maintain.RealOps())}
	m.clusters = listClusters()
	if opts.StartIn == "install" {
		m.menuIdx, m.inContent = int(secInstall), true
	}
	if c := m.initialCluster(); c != nil {
		cc := *c
		m.current, m.connecting = &cc, cc.Name
	}
	return m
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.inst.Init()}
	if m.current != nil {
		cmds = append(cmds, connectCmd(*m.current))
	}
	return tea.Batch(cmds...)
}

func (m Model) initialCluster() *Cluster {
	for i := range m.clusters {
		c := &m.clusters[i]
		switch {
		case m.opts.Cluster != "" && c.Name == m.opts.Cluster:
			return c
		case m.opts.ConfigPath != "" && sameFile(c.Path, m.opts.ConfigPath):
			return c
		}
	}
	if m.opts.Cluster != "" || m.opts.ConfigPath != "" {
		return nil
	}
	for i := range m.clusters {
		if m.clusters[i].Legacy && m.clusters[i].Err == "" {
			return &m.clusters[i]
		}
	}
	return nil
}

func sameFile(a, b string) bool {
	aa, _ := filepath.Abs(a)
	bb, _ := filepath.Abs(b)
	return aa == bb
}

// listClusters finds the legacy config.json and every
// clusters/<name>.json (uninstalled ones, renamed aside, are skipped).
func listClusters() []Cluster {
	var out []Cluster
	if p, err := config.DefaultPath(); err == nil {
		if _, err := os.Stat(p); err == nil {
			c := Cluster{Name: "legacy", Path: p, Legacy: true}
			cfg, err := config.Load(p)
			if err != nil {
				c.Err = err.Error()
				c.Label = "config.json (unreadable)"
			} else {
				c.Cfg = cfg
				c.Label = strings.Join(hosts(cfg), " + ")
			}
			out = append(out, c)
		}
	}
	dir, err := config.ClustersDir()
	if err != nil {
		return out
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Strings(matches)
	for _, p := range matches {
		name := strings.TrimSuffix(filepath.Base(p), ".json")
		c := Cluster{Name: name, Path: p, Label: name}
		cfg, err := config.Load(p)
		if err != nil {
			c.Err = err.Error()
		} else {
			c.Cfg = cfg
			c.Label = strings.Join(hosts(cfg), " + ")
		}
		out = append(out, c)
	}
	return out
}

func hosts(cfg *config.GarageClusterFile) []string {
	var hs []string
	for _, n := range cfg.Nodes {
		hs = append(hs, n.Host)
	}
	return hs
}

func (c Cluster) describe() string {
	if c.Cfg == nil {
		return "unreadable: " + c.Err
	}
	kind := c.Cfg.DeploymentType
	if kind == "" {
		kind = map[int]string{1: "single", 2: "dual", 3: "triple"}[len(c.Cfg.Nodes)]
	}
	src := "garage-tui"
	switch {
	case c.Legacy:
		src = "Deno wizard"
	case c.Cfg.AdoptedFrom != "":
		src = "Deno wizard (adopted)"
	}
	return fmt.Sprintf("%s · %d node(s) · Garage %s · installed by %s", kind, len(c.Cfg.Nodes), c.Cfg.Cluster.GarageVersion, src)
}

// --- connecting to a cluster ---

type connectedMsg struct {
	name    string
	nodes   []poller.Node
	clients []*sshexec.Client
	err     error
}

func connectCmd(c Cluster) tea.Cmd {
	return func() tea.Msg {
		if c.Cfg == nil {
			return connectedMsg{name: c.Name, err: fmt.Errorf("%s", c.Err)}
		}
		nodes, clients, err := clusterconn.Connect(c.Cfg)
		if err != nil {
			return connectedMsg{name: c.Name, err: err}
		}
		return connectedMsg{name: c.Name, nodes: nodes, clients: clients}
	}
}

func (m *Model) closeDash() {
	for _, c := range m.dashClients {
		_ = c.Close()
	}
	m.dashClients, m.dash = nil, nil
}

// Close releases every SSH connection the shell holds.
func (m Model) Close() {
	for _, c := range m.dashClients {
		_ = c.Close()
	}
	if m.uninstClose != nil {
		m.uninstClose()
	}
	m.inst.Close()
	m.maint.Stop()
}

func (m *Model) selectCluster(c Cluster) tea.Cmd {
	m.closeDash()
	cc := c
	m.current, m.connecting, m.connErr = &cc, c.Name, ""
	return connectCmd(c)
}

// --- update ---

func (m Model) contentWidth() int {
	w := m.width - menuWidth - 4
	if w < 40 {
		w = 40
	}
	return w
}

func (m Model) childSize() tea.WindowSizeMsg {
	return tea.WindowSizeMsg{Width: m.contentWidth(), Height: m.height - 4}
}

func clearCmd() tea.Msg { return tea.ClearScreen() }

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m.forwardAll(m.childSize())

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m.quit()
		}
		if m.inContent {
			return m.contentKey(msg)
		}
		return m.menuKey(msg)

	case nav.BackMsg:
		m.inContent = false
		if sec := menu[m.menuIdx].sec; sec == secInstall && !m.inst.Running() {
			if m.instFinishedOrIdle() {
				m.inst.Close()
				m.inst = installer.New()
				return m, tea.Batch(m.inst.Init(), m.sizeCmd(), clearCmd)
			}
		}
		if menu[m.menuIdx].sec == secUninstall && m.uninst != nil && !m.uninst.Running() {
			m.dropUninstall()
		}
		return m, clearCmd

	case nav.ChangedMsg:
		m.clusters = listClusters()
		for _, c := range m.clusters {
			if c.Name == msg.Cluster {
				return m, m.selectCluster(c)
			}
		}
		return m, nil

	case nav.InstalledMsg:
		m.clusters = listClusters()
		m.notice = "installed " + msg.Cluster
		for _, c := range m.clusters {
			if c.Name != msg.Cluster {
				continue
			}
			connect := m.selectCluster(c)
			if !msg.TLS {
				return m, connect
			}
			if m.maint.Running() {
				m.notice += "; turn HTTPS on under Maintain once the current change ends"
				return m, connect
			}
			m.menuIdx, m.inContent = int(secMaintain), true
			var enable tea.Cmd
			m.maint, enable = m.maint.EnableHTTPS(m.target())
			m.maint, _ = m.maint.Update(m.childSize())
			return m, tea.Batch(connect, enable, clearCmd)
		}
		return m, nil

	case nav.UninstalledMsg:
		m.clusters = listClusters()
		m.notice = "uninstalled " + msg.Cluster
		if m.current != nil && m.current.Name == msg.Cluster {
			m.closeDash()
			m.current = nil
		}
		m.clusterIdx = 0
		return m.forwardAll(msg)

	case uninstallReadyMsg:
		m.uninstBusy = false
		if msg.err != nil {
			m.uninstErr = msg.err.Error()
			return m, nil
		}
		u := installer.NewUninstall(msg.cfg, msg.nodes)
		nm, _ := u.Update(m.childSize())
		u = nm.(installer.UninstallModel)
		m.uninst, m.uninstClose = &u, msg.close
		return m, nil

	case connectedMsg:
		if m.current == nil || msg.name != m.current.Name {
			for _, c := range msg.clients {
				_ = c.Close()
			}
			return m, nil
		}
		m.connecting = ""
		if msg.err != nil {
			m.connErr = msg.err.Error()
			return m, nil
		}
		d := tui.NewEmbedded(msg.nodes, m.opts.Interval)
		if menu[m.menuIdx].sec == secManage {
			d.SetMode(tui.ModeManage)
		}
		nm, _ := d.Update(m.childSize())
		d = nm.(tui.Model)
		m.dash, m.dashClients = &d, msg.clients
		return m, d.Init()
	}
	return m.forwardAll(msg)
}

// quit leaves the program. A running cluster change is asked about first,
// since it would be left part-done.
func (m Model) quit() (tea.Model, tea.Cmd) {
	if m.maint.Running() && !m.quitAsked {
		m.quitAsked = true
		m.notice = "a cluster change is running: quit again to leave it part-done"
		return m, nil
	}
	m.quitting = true
	m.Close()
	return m, tea.Quit
}

// instFinishedOrIdle: after Back from the installer, start a fresh one if
// the last one finished or never got past its first screen.
func (m Model) instFinishedOrIdle() bool {
	return !m.inst.Started() || m.inst.Finished()
}

func (m *Model) dropUninstall() {
	if m.uninstClose != nil {
		m.uninstClose()
	}
	m.uninst, m.uninstClose = nil, nil
}

func (m Model) sizeCmd() tea.Cmd {
	s := m.childSize()
	return func() tea.Msg { return s }
}

// forwardAll sends a message to every live child. Each child ignores
// message types it doesn't own (the dashboard also drops poll messages
// from a replaced dashboard by generation).
func (m Model) forwardAll(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	if m.dash != nil {
		nm, cmd := m.dash.Update(msg)
		d := nm.(tui.Model)
		m.dash = &d
		cmds = append(cmds, cmd)
	}
	nm, cmd := m.inst.Update(msg)
	m.inst = nm.(installer.Model)
	cmds = append(cmds, cmd)
	m.maint, cmd = m.maint.Update(msg)
	cmds = append(cmds, cmd)
	if m.uninst != nil {
		nm, cmd := m.uninst.Update(msg)
		u := nm.(installer.UninstallModel)
		m.uninst = &u
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

func (m Model) menuKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if k.String() != "q" && k.String() != "enter" {
		m.quitAsked = false
	}
	m.notice = ""
	switch k.String() {
	case "up", "k":
		m.menuIdx = (m.menuIdx + len(menu) - 1) % len(menu)
		return m, m.onHighlight()
	case "down", "j":
		m.menuIdx = (m.menuIdx + 1) % len(menu)
		return m, m.onHighlight()
	case "q":
		return m.quit()
	case "enter", "right", "l":
		return m.open()
	}
	if len(k.String()) == 1 && k.String()[0] >= '1' && int(k.String()[0]-'1') < len(menu) {
		m.menuIdx = int(k.String()[0] - '1')
		return m.open()
	}
	return m, nil
}

func (m *Model) onHighlight() tea.Cmd {
	if m.dash != nil {
		switch menu[m.menuIdx].sec {
		case secMonitor:
			m.dash.SetMode(tui.ModeMonitor)
		case secManage:
			m.dash.SetMode(tui.ModeManage)
		}
	}
	return clearCmd
}

func (m Model) open() (tea.Model, tea.Cmd) {
	switch menu[m.menuIdx].sec {
	case secQuit:
		return m.quit()
	case secMonitor, secManage:
		if m.dash == nil {
			return m, nil // the content pane explains why
		}
		m.inContent = true
		return m, m.onHighlight()
	case secMaintain:
		m.inContent = true
		if !m.maint.Running() {
			m.maint = m.maint.SetTarget(m.target())
		}
		return m, clearCmd
	case secUninstall:
		if !m.canUninstall() {
			return m, nil
		}
		m.inContent = true
		if m.uninst == nil {
			return m, m.startUninstall()
		}
		return m, clearCmd
	default:
		m.inContent = true
		return m, clearCmd
	}
}

// target is what Maintain can work on now.
func (m Model) target() maintain.Target {
	var t maintain.Target
	for _, c := range m.clusters {
		if c.Legacy && c.Err == "" {
			t.Legacy = true
		}
	}
	if m.current != nil && !m.current.Legacy && m.current.Cfg != nil {
		t.Cluster, t.Cfg = m.current.Name, m.current.Cfg
		t.Unfinished = install.Unfinished(t.Cluster)
	}
	return t
}

func (m Model) canUninstall() bool {
	return !m.maint.Running() && m.current != nil && !m.current.Legacy && m.current.Cfg != nil && len(m.current.Cfg.Nodes) > 0 &&
		m.current.Cfg.AdoptedFrom == ""
}

type uninstallReadyMsg struct {
	nodes []install.UninstallNode
	close func()
	cfg   *config.GarageClusterFile
	err   error
}

// startUninstall connects to every node. It goes ahead as long as one
// answers: the screen says which don't, and a later run finishes them.
func (m *Model) startUninstall() tea.Cmd {
	cfg := m.current.Cfg
	m.uninstBusy, m.uninstErr = true, ""
	return func() tea.Msg {
		if op := install.Unfinished(cfg.ClusterName); op != "" {
			return uninstallReadyMsg{err: fmt.Errorf("cluster %s has an unfinished %s: finish it or roll it back first", cfg.ClusterName, op)}
		}
		nodes, closeAll := install.ConnectNodes(cfg)
		var lastErr error
		reachable := 0
		for _, n := range nodes {
			if n.Err == nil {
				reachable++
			} else {
				lastErr = n.Err
			}
		}
		if reachable == 0 {
			closeAll()
			return uninstallReadyMsg{err: lastErr}
		}
		return uninstallReadyMsg{nodes: nodes, close: closeAll, cfg: cfg}
	}
}

func (m Model) contentKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch menu[m.menuIdx].sec {
	case secClusters:
		switch k.String() {
		case "esc", "left", "h", "q":
			m.inContent = false
			return m, clearCmd
		case "up", "k":
			if m.clusterIdx > 0 {
				m.clusterIdx--
			}
		case "down", "j":
			if m.clusterIdx < len(m.clusters)-1 {
				m.clusterIdx++
			}
		case "r":
			m.clusters = listClusters()
			m.clusterIdx = 0
		case "enter":
			if m.clusterIdx < len(m.clusters) {
				c := m.clusters[m.clusterIdx]
				m.notice = "selected " + c.Name
				return m, m.selectCluster(c)
			}
		}
		return m, nil
	case secMaintain:
		var cmd tea.Cmd
		m.maint, cmd = m.maint.Update(k)
		return m, cmd
	case secInstall:
		nm, cmd := m.inst.Update(k)
		m.inst = nm.(installer.Model)
		return m, cmd
	case secMonitor, secManage:
		if m.dash == nil {
			m.inContent = false
			return m, nil
		}
		nm, cmd := m.dash.Update(k)
		d := nm.(tui.Model)
		m.dash = &d
		return m, cmd
	case secUninstall:
		if m.uninst == nil {
			if k.String() == "esc" {
				m.inContent = false
			}
			return m, nil
		}
		nm, cmd := m.uninst.Update(k)
		u := nm.(installer.UninstallModel)
		m.uninst = &u
		return m, cmd
	}
	return m, nil
}

// --- view ---

func (m Model) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}
	if m.width == 0 {
		return tea.NewView("")
	}
	height := m.height - 2 // header + footer
	if height < 10 {
		height = 10
	}
	header := m.header()
	menuPanel := m.menuView(height)
	contentPanel := m.contentView(height)
	body := lipgloss.JoinHorizontal(lipgloss.Top, menuPanel, contentPanel)
	footer := style.Footer.Width(m.width).Render(m.hint())
	v := tea.NewView(lipgloss.JoinVertical(lipgloss.Left, header, body, footer))
	v.AltScreen = true
	return v
}

func (m Model) header() string {
	left := style.Header.Render("◆ GARAGE") + style.Footer.Render("object storage · Mediumroast")
	right := "no cluster selected"
	switch {
	case m.current != nil && m.connecting == m.current.Name:
		right = "connecting to " + m.current.Name + " …"
	case m.current != nil && m.connErr != "":
		right = m.current.Name + " · unreachable"
	case m.current != nil:
		right = m.current.Name
		if h := strings.Join(hosts(m.current.Cfg), " + "); h != m.current.Name {
			right += " · " + h
		}
	}
	rightR := style.Header.Foreground(style.Blue).Bold(false).Render(right + " ")
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(rightR)
	if gap < 1 {
		gap = 1
	}
	return left + lipgloss.NewStyle().Background(style.BgSecondary).Render(strings.Repeat(" ", gap)) + rightR
}

func (m Model) menuView(height int) string {
	var b strings.Builder
	for i, it := range menu {
		num := fmt.Sprintf("%d ", i+1)
		switch {
		case i == m.menuIdx && !m.inContent:
			b.WriteString(style.Active.Render("▸ "+num+it.label) + "\n")
		case i == m.menuIdx:
			b.WriteString(style.Title.Render("▸ "+num+it.label) + "\n")
		default:
			b.WriteString(style.Text.Render("  "+num+it.label) + "\n")
		}
		if it.sec == secClusters || it.sec == secUninstall {
			b.WriteString("\n")
		}
	}
	p := style.Panel
	if !m.inContent {
		p = style.FocusPanel
	}
	return p.Width(menuWidth).Height(height).Render(strings.TrimRight(b.String(), "\n"))
}

func (m Model) contentView(height int) string {
	w := m.contentWidth()
	it := menu[m.menuIdx]
	title := style.Heading.Render(strings.ToUpper(it.label))
	var body string
	switch it.sec {
	case secClusters:
		body = m.clustersView(w)
	case secInstall:
		body = m.inst.Body(w)
	case secMonitor, secManage:
		body = m.dashView(w)
	case secMaintain:
		if m.inContent || m.maint.Running() {
			body = m.maint.Body(w)
		} else {
			body = m.maint.SetTarget(m.target()).Body(w)
		}
	case secUninstall:
		body = m.uninstallView(w)
	case secQuit:
		body = style.Dim.Render("Press Enter to quit. Ctrl+C quits from anywhere.")
	}
	if m.notice != "" {
		body = style.OK.Render("✓ "+m.notice) + "\n\n" + body
	}
	p := style.Panel
	if m.inContent {
		p = style.FocusPanel
	}
	return p.Width(w + 2).Height(height).Render(title + "\n" + style.Dim.Render(it.desc) + "\n\n" + body)
}

func (m Model) clustersView(w int) string {
	if len(m.clusters) == 0 {
		return style.Dim.Render("No clusters yet. Use Install to create one.")
	}
	var b strings.Builder
	for i, c := range m.clusters {
		cur := "  "
		if m.current != nil && m.current.Path == c.Path {
			cur = style.OK.Render("● ")
		}
		name := c.Name
		if c.Legacy {
			name = "legacy (config.json)"
		}
		line := fmt.Sprintf("%-26s %s", name, c.Label)
		if i == m.clusterIdx && m.inContent {
			b.WriteString(cur + style.SelectRow(line, w-4) + "\n")
		} else {
			b.WriteString(cur + style.Text.Render(line) + "\n")
		}
		b.WriteString(style.Dim.Render("      "+c.describe()) + "\n")
	}
	if m.connErr != "" && m.current != nil {
		b.WriteString("\n" + style.Err.Render(m.current.Name+": "+m.connErr))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) dashView(w int) string {
	switch {
	case m.current == nil:
		return style.Dim.Render("No cluster selected. Choose one under Clusters.")
	case m.connecting == m.current.Name:
		return style.Active.Render("⋯ Connecting to " + m.current.Name + " …")
	case m.connErr != "":
		return style.Err.Render(m.current.Name + " is unreachable: " + m.connErr)
	case m.dash == nil:
		return ""
	}
	return m.dash.Content(w + 2)
}

func (m Model) uninstallView(w int) string {
	switch {
	case m.current == nil:
		return style.Dim.Render("No cluster selected. Choose one under Clusters.")
	case m.current.Legacy:
		return style.Dim.Render("The legacy cluster (config.json, installed by the Deno wizard) can't be uninstalled here.\nUse the Deno wizard for it.")
	case !m.canUninstall():
		return style.Dim.Render("Only clusters installed by garage-tui can be uninstalled here.")
	case m.uninst == nil && m.uninstBusy:
		return style.Active.Render("⋯ Connecting …")
	case m.uninst == nil && m.uninstErr != "":
		return style.Err.Render("Couldn't start: " + m.uninstErr)
	case m.uninst == nil:
		return fmt.Sprintf("Cluster %s on %s.\n\n", m.current.Name, strings.Join(hosts(m.current.Cfg), ", ")) +
			style.Dim.Render("Press Enter to begin. You'll type the cluster name to confirm before anything is stopped,\nand again before any data is deleted.")
	}
	return m.uninst.Body(w)
}

func (m Model) hint() string {
	if !m.inContent {
		return "[↑↓] choose  [enter] open  [1-7] jump  [q] quit"
	}
	switch menu[m.menuIdx].sec {
	case secClusters:
		return "[↑↓] choose  [enter] select  [r] reload  [esc] menu"
	case secInstall:
		return m.inst.Hint()
	case secMaintain:
		return m.maint.Hint()
	case secMonitor, secManage:
		if m.dash != nil {
			return m.dash.Hint()
		}
	case secUninstall:
		if m.uninst != nil {
			return m.uninst.Hint()
		}
		return "[enter] begin  [esc] menu"
	}
	return "[esc] menu"
}
