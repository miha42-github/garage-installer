// Package installer is the Bubble Tea front end for `garage-tui install`
// (docs/plans/PHASE_3_GARAGE_INSTALLER.md §4-§7). All the work happens in
// internal/install; this package only collects settings, shows results,
// and runs install steps one tea.Cmd at a time so progress is visible and
// Ctrl+C stops cleanly between steps (state is saved after each).
package installer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/install"
	"garage-tui/internal/sshexec"
	"garage-tui/internal/tui/nav"
	"garage-tui/internal/tui/style"
)

type phase int

const (
	phaseType  phase = iota // how many nodes
	phaseNodes              // host, user and OS of each; the setup checklist
	phaseReady              // SSH login and readiness check of each node
	phaseSettings
	phasePreflight
	phaseConfirm
	phaseInstall
	phaseDone
)

type field struct {
	label, value, hint string
}

// Model is the install wizard.
type Model struct {
	phase  phase
	width  int
	err    string
	busy   string // non-empty while a background command runs
	cancel context.CancelFunc

	// phaseType, phaseNodes, phaseReady (nodes.go)
	nodeCount int
	nodes     []nodeState
	cell      int             // focused cell of the node grid: row*3 + column
	inList    bool            // the node screen's checklist has the focus, not a field
	stepSel   int             // checklist step shown in full (0-based; -1 = the one that fixes a failed check)
	note      string          // one-line result of the last "save checklist"
	focus     int             // focused settings field
	client    *sshexec.Client // the first node's connection, used from Settings on

	// phaseSettings
	settingsFields []field
	latest         string // latest Garage release from Docker Hub ("" until known)
	latestErr      string
	resume         *install.State

	// phasePreflight: one entry per node, nil until that node's checks are in
	facts  []*install.Facts
	checks [][]install.Check

	// phaseInstall
	engine   *install.Engine
	steps    []install.Step
	stepIdx  int
	stepErr  string
	stepLog  map[int][]string // progress lines per step, shown beside it
	log      []string         // messages not tied to a step (resume notes)
	finished bool

	quitting bool
}

// New returns the wizard at its first screen.
func New() Model { return Model{nodeCount: 1} }

// Close releases the SSH connections.
func (m Model) Close() {
	m.closeNodes(0)
	if m.client != nil {
		_ = m.client.Close()
	}
}

func (m Model) Init() tea.Cmd { return latestVersionCmd() }

type latestVersionMsg struct {
	version string
	err     error
}

func latestVersionCmd() tea.Cmd {
	return func() tea.Msg {
		v, err := install.LatestGarageVersion(context.Background())
		return latestVersionMsg{version: v, err: err}
	}
}

// --- messages ---

type connectedMsg struct {
	idx    int
	client *sshexec.Client
	err    error
}

type preflightMsg struct {
	idx    int
	facts  *install.Facts
	checks []install.Check
}

type stepDoneMsg struct {
	log []string
	err error
}

// --- commands ---

func connectCmd(idx int, host, user string) tea.Cmd {
	return func() tea.Msg {
		c, err := sshexec.NewClient(host, 0, user)
		return connectedMsg{idx: idx, client: c, err: err}
	}
}

// preflightCmd runs the pre-install checks on node idx.
func preflightCmd(ctx context.Context, idx int, c *sshexec.Client, s install.Settings, resuming bool) tea.Cmd {
	return func() tea.Msg {
		f, checks := install.Preflight(ctx, c, s, install.Options{Resuming: resuming})
		return preflightMsg{idx: idx, facts: f, checks: checks}
	}
}

func runStepCmd(ctx context.Context, e *install.Engine, st install.Step) tea.Cmd {
	return func() tea.Msg {
		var lines []string
		e.Log = func(s string) { lines = append(lines, s) }
		err := st.Run(ctx, e)
		e.Log = nil
		return stepDoneMsg{log: lines, err: err}
	}
}

// --- update ---

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		return m, nil

	case latestVersionMsg:
		if msg.err != nil {
			m.latestErr = msg.err.Error()
		} else {
			m.latest = msg.version
		}
		// If the settings screen is already built and the version wasn't
		// edited, swap in what Docker Hub says.
		if m.settingsFields != nil && m.settingsFields[3].value == install.FallbackGarageVersion {
			m.settingsFields[3] = versionField(m.latest, m.latestErr)
		}
		return m, nil

	case connectedMsg:
		if msg.idx >= len(m.nodes) || m.phase != phaseReady {
			if msg.client != nil {
				_ = msg.client.Close()
			}
			return m, nil
		}
		n := &m.nodes[msg.idx]
		if msg.err != nil {
			n.status, n.err = nsFailed, msg.err.Error()
			return m, nil
		}
		n.client, n.status = msg.client, nsChecking
		return m, m.readinessCmd(msg.idx)

	case preflightMsg:
		if m.phase == phaseReady {
			if msg.idx < len(m.nodes) {
				n := &m.nodes[msg.idx]
				n.facts, n.checks, n.status = msg.facts, readinessChecks(msg.checks), nsDone
			}
			return m, nil
		}
		if msg.idx < len(m.checks) {
			m.facts[msg.idx], m.checks[msg.idx] = msg.facts, msg.checks
		}
		if m.preflightDone() {
			m.busy = ""
		}
		return m, nil

	case stepDoneMsg:
		m.busy = ""
		if m.stepLog == nil {
			m.stepLog = map[int][]string{}
		}
		m.stepLog[m.stepIdx] = append(m.stepLog[m.stepIdx], msg.log...)
		if msg.err != nil {
			m.stepErr = msg.err.Error()
			return m, nil
		}
		m.stepIdx++
		if m.stepIdx >= len(m.steps) {
			m.finished = true
			if err := m.engine.State.Remove(); err != nil {
				m.log = append(m.log, "note: couldn't remove the install state file: "+err.Error())
			}
			m.phase = phaseDone
			done := nav.InstalledMsg{Cluster: m.engine.State.Settings.ClusterName, TLS: m.engine.State.Settings.TLS}
			return m, func() tea.Msg { return done }
		}
		return m, m.startStep()

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			if m.cancel != nil {
				m.cancel()
			}
			m.quitting = true
			return m, tea.Quit
		}
		if m.busy != "" {
			return m, nil
		}
		return m.handleKey(msg)
	}
	return m, nil
}

func back() tea.Msg { return nav.BackMsg{} }

// Running reports whether an install step is in progress (the shell
// warns before leaving).
func (m Model) Running() bool { return m.phase == phaseInstall && m.busy != "" }

// Finished reports whether the install completed.
func (m Model) Finished() bool { return m.finished }

// Started reports whether this wizard has moved past its first screen,
// so the shell knows to keep it rather than start a fresh one.
func (m Model) Started() bool { return m.phase != phaseType || m.client != nil }

func isEnter(k tea.KeyPressMsg) bool { return k.Code == tea.KeyEnter || k.Code == tea.KeyReturn }
func isEsc(k tea.KeyPressMsg) bool   { return k.Code == tea.KeyEscape || k.Code == tea.KeyEsc }

// editField applies a key to a text field; returns true if it consumed it.
func editField(f *field, k tea.KeyPressMsg) bool {
	switch {
	case k.Code == tea.KeyBackspace:
		if r := []rune(f.value); len(r) > 0 {
			f.value = string(r[:len(r)-1])
		}
		return true
	case k.Text != "" && !isEnter(k):
		f.value += k.Text
		return true
	}
	return false
}

func moveFocus(focus, n int, k tea.KeyPressMsg) (int, bool) {
	switch k.String() {
	case "tab", "down":
		return (focus + 1) % n, true
	case "shift+tab", "up":
		return (focus + n - 1) % n, true
	}
	return focus, false
}

func (m Model) handleKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch m.phase {
	case phaseType:
		return m.handleTypeKey(k)

	case phaseNodes:
		return m.handleNodesKey(k)

	case phaseReady:
		return m.handleReadyKey(k)

	case phaseSettings:
		if f, ok := moveFocus(m.focus, len(m.settingsFields), k); ok {
			m.focus = f
			return m, nil
		}
		if isEsc(k) {
			m.phase, m.err = phaseReady, ""
			return m, nil
		}
		if isEnter(k) {
			s, resume, err := m.validateSettings()
			if err != nil {
				m.err = err.Error()
				return m, nil
			}
			m.err, m.resume = "", resume
			if resume != nil {
				s = resume.Settings
			}
			m.phase = phasePreflight
			return m.startPreflight(s, "Running")
		}
		if f := &m.settingsFields[m.focus]; f.label == httpsLabel {
			if k.String() == "space" {
				f.value = map[string]string{"no": "yes", "yes": "no"}[f.value]
			}
		} else {
			editField(f, k)
		}
		return m, nil

	case phasePreflight:
		switch {
		case isEsc(k):
			m.phase = phaseSettings
		case k.String() == "r":
			s := m.settings()
			if m.resume != nil {
				s = m.resume.Settings
			}
			return m.startPreflight(s, "Re-running")
		case isEnter(k):
			if !m.preflightDone() || m.preflightBlocked() {
				m.err = "fix the failed checks first (r to re-run)"
				return m, nil
			}
			m.err = ""
			m.phase = phaseConfirm
		}
		return m, nil

	case phaseConfirm:
		switch {
		case isEsc(k):
			m.phase = phasePreflight
		case isEnter(k):
			return m.beginInstall()
		}
		return m, nil

	case phaseInstall:
		if m.stepErr != "" {
			switch {
			case k.String() == "r":
				m.stepErr = ""
				return m, m.startStep()
			case k.String() == "q" || isEsc(k):
				return m, back
			}
		}
		return m, nil

	case phaseDone:
		if isEnter(k) || k.String() == "q" || isEsc(k) {
			return m, back
		}
	}
	return m, nil
}

var nonName = regexp.MustCompile(`[^a-z0-9-]+`)

func versionField(latest, latestErr string) field {
	switch {
	case latest != "":
		return field{label: "Garage version", value: latest, hint: "latest release on Docker Hub (dxflrs/garage)"}
	case latestErr != "":
		return field{label: "Garage version", value: install.FallbackGarageVersion, hint: "couldn't reach Docker Hub (" + install.TruncateOneLine(latestErr, 60) + "); newest version known to this build"}
	default:
		return field{label: "Garage version", value: install.FallbackGarageVersion, hint: "checking Docker Hub for the latest release …"}
	}
}

const httpsLabel = "HTTPS"

func defaultSettings(host, latest, latestErr string) []field {
	name := strings.Trim(nonName.ReplaceAllString(strings.ToLower(strings.TrimSpace(host)), "-"), "-")
	return []field{
		{label: "Cluster name", value: name, hint: "local name; the config is saved as ~/.garage-installer/clusters/<name>.json"},
		{label: "Workdir", value: "~/garage", hint: "on the node, inside the service user's home: compose, garage.toml, data, meta"},
		{label: "Capacity (GiB)", value: "100", hint: "storage capacity assigned to each node in the layout"},
		versionField(latest, latestErr),
		{label: "S3 region", value: install.DefaultRegion, hint: "the region S3 clients sign with (garage.toml s3_region); us-east-1 suits most clients"},
		{label: httpsLabel, value: "no", hint: "space toggles · a proxy on each node, port 3443, certificates from an authority created here"},
	}
}

func (m Model) settings() install.Settings {
	gb, _ := strconv.Atoi(strings.TrimSpace(m.settingsFields[2].value))
	return install.Settings{
		ClusterName:   strings.TrimSpace(m.settingsFields[0].value),
		Host:          m.host0(),
		SSHUser:       m.user0(),
		Workdir:       strings.TrimSpace(m.settingsFields[1].value),
		CapacityGB:    gb,
		GarageVersion: strings.TrimSpace(m.settingsFields[3].value),
		Region:        strings.TrimSpace(m.settingsFields[4].value),
		TLS:           m.settingsFields[5].value == "yes",
	}
}

// validateSettings checks the form and looks for an unfinished install of
// the same cluster to resume.
func (m Model) validateSettings() (install.Settings, *install.State, error) {
	s := m.settings()
	if err := config.ValidateClusterName(s.ClusterName); err != nil {
		return s, nil, err
	}
	if s.CapacityGB <= 0 {
		return s, nil, errors.New("capacity must be a whole number of GiB, greater than 0")
	}
	if s.GarageVersion == "" || strings.ContainsAny(s.GarageVersion, " '\"/") {
		return s, nil, errors.New("enter a Garage version tag such as v2.1.0")
	}
	if s.Workdir == "" {
		return s, nil, errors.New("enter a workdir")
	}
	if err := install.ValidateRegion(s.Region); err != nil {
		return s, nil, err
	}
	p, err := config.ClusterPath(s.ClusterName)
	if err != nil {
		return s, nil, err
	}
	if _, err := os.Stat(p); err == nil {
		return s, nil, fmt.Errorf("a cluster named %q already exists (%s); choose another name", s.ClusterName, p)
	}
	st, err := install.LoadState(s.ClusterName)
	if err != nil {
		return s, nil, err
	}
	if st != nil && !st.SameNodes(s.SSHUser, m.hosts()) {
		return s, nil, fmt.Errorf("an unfinished install named %q targets %s on %s; choose another name", s.ClusterName, st.Settings.SSHUser, strings.Join(st.Hosts(), ", "))
	}
	return s, st, nil
}

// hosts lists the SSH hosts of the nodes being installed.
func (m Model) hosts() []string {
	var h []string
	for _, n := range m.nodes {
		host, _ := n.trimmed()
		h = append(h, host)
	}
	return h
}

// startPreflight runs the pre-install checks on every node at once.
func (m Model) startPreflight(s install.Settings, verb string) (tea.Model, tea.Cmd) {
	m.facts, m.checks = make([]*install.Facts, len(m.nodes)), make([][]install.Check, len(m.nodes))
	m.busy = verb + " pre-install checks on " + strings.Join(m.hosts(), " and ") + " …"
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	var cmds []tea.Cmd
	for i, host := range m.hosts() {
		node := s
		node.Host = host
		cmds = append(cmds, preflightCmd(ctx, i, m.nodes[i].client, node, m.resume != nil))
	}
	return m, tea.Batch(cmds...)
}

func (m Model) preflightDone() bool {
	for _, f := range m.facts {
		if f == nil {
			return false
		}
	}
	return len(m.facts) > 0
}

func (m Model) preflightBlocked() bool {
	for _, c := range m.checks {
		if install.Blocking(c) {
			return true
		}
	}
	return false
}

func (m Model) beginInstall() (tea.Model, tea.Cmd) {
	st := m.resume
	if st == nil {
		var err error
		st, err = install.NewState(m.settings(), m.facts[0], m.nodes[0].client.RemoteIP())
		if err != nil {
			m.err = err.Error()
			return m, nil
		}
		for i := 1; i < len(m.nodes); i++ {
			st.AddPeer(m.hosts()[i], st.Settings.SSHUser, m.facts[i], m.nodes[i].client.RemoteIP())
		}
		if err := st.Save(); err != nil {
			m.err = "saving install state: " + err.Error()
			return m, nil
		}
	} else {
		// Keep the original secrets; refresh what was detected.
		st.Facts = *m.facts[0]
		for i := range st.Peers {
			st.Peers[i].Facts = *m.facts[i+1]
		}
	}
	for i, n := range m.nodes {
		n.client.DockerBin, n.client.DockerHost = m.facts[i].DockerBin, m.facts[i].DockerHost
	}
	m.client = m.nodes[0].client
	m.engine = &install.Engine{Conn: m.client, Garage: garage.New(m.client), State: st}
	for _, n := range m.nodes[1:] {
		m.engine.Peers = append(m.engine.Peers, install.Peer{Conn: n.client, Garage: garage.New(n.client)})
	}
	m.steps = m.engine.Steps()
	m.stepIdx = 0
	m.phase = phaseInstall
	if m.resume != nil {
		m.log = append(m.log, fmt.Sprintf("resuming the install started %s", st.StartedAt.Local().Format("2006-01-02 15:04")))
	}
	return m, m.startStep()
}

func (m *Model) startStep() tea.Cmd {
	st := m.steps[m.stepIdx]
	m.busy = st.Title + " …"
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	return runStepCmd(ctx, m.engine, st)
}

// --- view ---

// View renders the wizard standalone (used by tests); the shell uses Body
// and Hint.
func (m Model) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}
	width := m.width
	if width <= 0 {
		width = 100
	}
	header := style.Header.Width(width).Render(" GARAGE TUI · install ")
	panel := style.Panel.Width(width - 2).Render(m.Body(width - 4))
	footer := style.Footer.Width(width).Render(m.Hint())
	v := tea.NewView(lipgloss.JoinVertical(lipgloss.Left, header, panel, footer))
	v.AltScreen = true
	return v
}

// Body renders the current screen for a content area width columns wide.
func (m Model) Body(width int) string {
	var body string
	switch m.phase {
	case phaseType:
		body = m.viewType()
	case phaseNodes:
		body = m.viewNodes(width)
	case phaseReady:
		body = m.viewReady(width)
	case phaseSettings:
		body = renderFields("Settings", m.settingsFields, m.focus)
	case phasePreflight:
		body = m.viewPreflight()
	case phaseConfirm:
		body = m.viewConfirm()
	case phaseInstall:
		body = m.viewInstall(width)
	case phaseDone:
		body = m.viewDone(width)
	}
	if m.busy != "" && m.phase != phaseInstall {
		body += "\n\n" + style.Active.Render("⋯ "+m.busy)
	}
	if m.note != "" {
		body += "\n\n" + style.OK.Render(m.note)
	}
	if m.err != "" {
		body += "\n\n" + style.Err.Render(m.err)
	}
	return body
}

// Hint is the key help for the footer.
func (m Model) Hint() string { return m.footerHint() }

func (m Model) footerHint() string {
	switch m.phase {
	case phaseType:
		return "[1] [2] [3] nodes  [↑↓] choose  [enter] next  [esc] menu"
	case phaseNodes:
		if m.inList {
			return "[↑↓] step  [tab] next  [shift+tab/esc] back to the fields  [ctrl+s] save all steps  [enter] connect"
		}
		return "[tab] next field, then the checklist  [↑↓] field  [←→] OS  [enter] connect  [esc] back"
	case phaseReady:
		if !m.working() && m.problem() {
			return "[↑↓] step  [r] check again  [ctrl+s] save all steps  [esc] back"
		}
		return "[enter] continue  [r] check again  [ctrl+s] save steps  [esc] back"
	case phaseSettings:
		return "[tab/↑↓] field  [enter] next  [esc] back"
	case phasePreflight:
		return "[enter] continue  [r] re-run checks  [esc] back"
	case phaseConfirm:
		return "[enter] install  [esc] back"
	case phaseInstall:
		if m.stepErr != "" {
			return "[r] retry this step  [esc] menu (progress is saved; install again with the same name to resume)"
		}
		return "installing … [ctrl+c] quits; finished steps are saved"
	default:
		return "[enter] back to the menu"
	}
}

func renderFields(title string, fields []field, focus int) string {
	var b strings.Builder
	if title != "" {
		b.WriteString(style.Title.Render("4 · "+title) + "\n\n")
	}
	for i, f := range fields {
		cursor := "  "
		val := f.value
		if i == focus {
			cursor = "▸ "
			val += "_"
		}
		label := fmt.Sprintf("%-16s", f.label)
		if i == focus {
			b.WriteString(style.Title.Render(cursor+label) + " " + val + "\n")
		} else {
			b.WriteString(cursor + label + " " + val + "\n")
		}
		b.WriteString(style.Dim.Render("                   "+f.hint) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func statusStyle(s install.Status) lipgloss.Style {
	switch s {
	case install.Pass:
		return style.OK
	case install.Fail:
		return style.Err
	default:
		return style.Title
	}
}

func (m Model) viewPreflight() string {
	var b strings.Builder
	title := "5 · Pre-install checks"
	if m.resume != nil {
		title += " (resuming an unfinished install)"
	}
	b.WriteString(style.Title.Render(title) + "\n\n")
	for i, checks := range m.checks {
		if len(m.checks) > 1 {
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(style.Title.Render(fmt.Sprintf("Node %d  %s", i+1, m.hosts()[i])) + "\n")
			if checks == nil {
				b.WriteString(style.Dim.Render("  checking …") + "\n")
			}
		}
		for _, c := range checks {
			b.WriteString(fmt.Sprintf("%s  %-20s %s\n", statusStyle(c.Status).Render(fmt.Sprintf("%-4s", c.Status)), c.Name, c.Detail))
			if c.Fix != "" && (c.Status == install.Fail || c.Status == install.Warn) {
				b.WriteString(style.Dim.Render("      → "+c.Fix) + "\n")
			}
		}
	}
	if m.preflightDone() && !m.preflightBlocked() {
		b.WriteString("\n" + style.OK.Render("All required checks passed."))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) viewConfirm() string {
	s := m.settings()
	if m.resume != nil {
		s = m.resume.Settings
	}
	var b strings.Builder
	b.WriteString(style.Title.Render("6 · Ready to install") + "\n\n")
	kind, copies := "single node, replication factor 1", ""
	if len(m.nodes) > 1 {
		kind = fmt.Sprintf("%d nodes, replication factor %d", len(m.nodes), len(m.nodes))
		copies = "  Availability   a copy of every object on each node; with one down, reads work and writes stop\n"
	}
	b.WriteString(fmt.Sprintf("  Cluster        %s (%s)\n", s.ClusterName, kind))
	b.WriteString(copies)
	for i, host := range m.hosts() {
		f := m.facts[i]
		b.WriteString(fmt.Sprintf("  Node           %s@%s  (%s/%s, Docker %s, %s), %s, uid %d\n", s.SSHUser, host, f.Platform.OS, f.Platform.Arch, f.Docker.ServerVersion, f.DockerKind, f.Workdir, f.Identity.UID))
	}
	b.WriteString(fmt.Sprintf("  Image          %s:%s, not run as root\n", install.Image, s.GarageVersion))
	b.WriteString("  Ports          3900 S3 · 3901 RPC · 3902 web · 3903 admin/metrics\n")
	if s.TLS {
		b.WriteString(fmt.Sprintf("  HTTPS          port %d, turned on once installed; port %d stays open\n", install.TLSPort, install.Ports.S3))
	}
	b.WriteString(fmt.Sprintf("  Capacity       %d GiB per node\n", s.CapacityGB))
	b.WriteString(fmt.Sprintf("  Config file    ~/.garage-installer/clusters/%s.json (0600)\n\n", s.ClusterName))
	b.WriteString(style.Dim.Render("New secrets are generated locally and sent over SSH stdin only.\n~/.garage-installer/config.json (legacy-node-1/legacy-node-2) is never written."))
	return b.String()
}

// viewInstall lists the steps with each one's status to its right: the
// latest progress line for finished steps, "running" for the current one,
// and the error for a failed one (in full underneath, since errors are
// what people need to read).
func (m Model) viewInstall(width int) string {
	var b strings.Builder
	b.WriteString(style.Title.Render("7 · Installing") + "\n\n")
	for _, l := range m.log {
		b.WriteString(style.Dim.Render("  "+l) + "\n")
	}
	const titleW = 46
	statusW := width - titleW - 6
	if statusW < 20 {
		statusW = 20
	}
	for i, st := range m.steps {
		mark, status := style.Dim.Render("·"), style.Dim.Render("")
		lines := m.stepLog[i]
		last := ""
		if len(lines) > 0 {
			last = lines[len(lines)-1]
		}
		switch {
		case i == m.stepIdx && m.stepErr != "":
			mark = style.Err.Render("✗")
			status = style.Err.Render(install.TruncateOneLine("failed: "+m.stepErr, statusW))
		case i < m.stepIdx || m.finished:
			mark = style.OK.Render("✓")
			if last == "" {
				last = "done"
			}
			status = style.Text.Render(install.TruncateOneLine(last, statusW))
		case i == m.stepIdx:
			mark = style.Active.Render("▸")
			status = style.Active.Render("running …")
		}
		title := fmt.Sprintf("%-*s", titleW, st.Title)
		if i == m.stepIdx && !m.finished {
			title = style.Title.Render(title)
		}
		b.WriteString(fmt.Sprintf("  %s %s %s\n", mark, title, status))
	}
	if m.stepErr != "" {
		b.WriteString("\n" + lipgloss.NewStyle().Width(width-2).Foreground(style.Red).Render(m.stepErr))
	}
	return strings.TrimRight(b.String(), "\n")
}

// viewEndpoints lists each node's S3 address.
func (m Model) viewEndpoints() string {
	var b strings.Builder
	region := m.engine.State.Settings.S3Region()
	for _, host := range m.engine.State.Hosts() {
		b.WriteString(fmt.Sprintf("  S3 endpoint    %s   (region: %s)\n", style.Link.Render(fmt.Sprintf("http://%s:%d", host, install.Ports.S3)), region))
	}
	return b.String()
}

func renderLog(lines []string, n int) string {
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(style.Dim.Render("  "+install.TruncateOneLine(l, 140)) + "\n")
	}
	return b.String()
}

func (m Model) viewDone(width int) string {
	st := m.engine.State
	s := st.Settings
	return style.OK.Render("✓ Garage is installed and healthy") + "\n\n" +
		m.viewInstall(width) + "\n\n" +
		m.viewEndpoints() +
		fmt.Sprintf("  Admin API      %s\n", style.Link.Render(fmt.Sprintf("http://%s:%d", s.Host, install.Ports.Admin))) +
		fmt.Sprintf("  Config file    %s\n", st.ClusterFile) +
		fmt.Sprintf("  Admin token    %s\n", st.Secrets.AdminToken) +
		style.Dim.Render("                 shown once here; it's also stored in the config file above") + "\n\n" +
		style.Dim.Render(fmt.Sprintf("  %s is now selected: Monitor and Manage in the menu work on it.", s.ClusterName))
}
