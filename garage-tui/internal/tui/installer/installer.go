// Package installer is the Bubble Tea front end for `garage-tui install`
// (PHASE_3_GARAGE_INSTALLER.md §4-§7). All the work happens in
// internal/install; this package only collects settings, shows results,
// and runs install steps one tea.Cmd at a time so progress is visible and
// Ctrl+C stops cleanly between steps (state is saved after each).
package installer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/install"
	"garage-tui/internal/nodesetup"
	"garage-tui/internal/sshexec"
	"garage-tui/internal/tui/nav"
	"garage-tui/internal/tui/style"
)

type phase int

const (
	phaseUser  phase = iota
	phaseReady       // early readiness check of the node, right after the SSH login works
	phaseType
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

	// phaseUser
	userFields []field
	focus      int // 0 host, 1 user, 2 node OS
	nodeOS     nodesetup.OS
	note       string // one-line result of the last "save guide"
	client     *sshexec.Client

	// phaseType
	typeChoice int

	// phaseSettings
	settingsFields []field
	latest         string // latest Garage release from Docker Hub ("" until known)
	latestErr      string
	resume         *install.State

	// phasePreflight
	facts  *install.Facts
	checks []install.Check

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
func New() Model {
	// Most people install on the kind of machine they sit at; the node's
	// real OS is detected once the SSH login works.
	nodeOS := nodesetup.Ubuntu
	if runtime.GOOS == "darwin" {
		nodeOS = nodesetup.MacOS
	}
	return Model{
		nodeOS: nodeOS,
		userFields: []field{
			{label: "SSH host", hint: "host name or ~/.ssh/config alias, e.g. linux-node"},
			{label: "Service user", value: "garage", hint: "the unprivileged user from step 1 of the checklist"},
		},
	}
}

// userRows is the number of rows on the first screen: host, user, OS.
const userRows = 3

// Close releases the SSH connection.
func (m Model) Close() {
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
	client *sshexec.Client
	err    error
}

type preflightMsg struct {
	facts  *install.Facts
	checks []install.Check
}

type stepDoneMsg struct {
	log []string
	err error
}

// --- commands ---

func connectCmd(host, user string) tea.Cmd {
	return func() tea.Msg {
		c, err := sshexec.NewClient(host, 0, user)
		return connectedMsg{client: c, err: err}
	}
}

func preflightCmd(ctx context.Context, c *sshexec.Client, s install.Settings, resuming bool) tea.Cmd {
	return func() tea.Msg {
		f, checks := install.Preflight(ctx, c, s, install.Options{Resuming: resuming})
		return preflightMsg{facts: f, checks: checks}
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
		m.busy = ""
		if msg.err != nil {
			m.err = msg.err.Error()
			return m, nil
		}
		m.client = msg.client
		m.err = ""
		return m.startReady()

	case preflightMsg:
		m.busy = ""
		m.facts, m.checks = msg.facts, msg.checks
		if m.phase == phaseReady {
			m.checks = readinessChecks(msg.checks)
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
			name := m.engine.State.Settings.ClusterName
			return m, func() tea.Msg { return nav.InstalledMsg{Cluster: name} }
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
func (m Model) Started() bool { return m.phase != phaseUser || m.client != nil }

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
	case phaseUser:
		if k.String() == "ctrl+s" {
			return m.saveGuide(), nil
		}
		m.note = ""
		if f, ok := moveFocus(m.focus, userRows, k); ok {
			m.focus = f
			return m, nil
		}
		if isEsc(k) {
			return m, back
		}
		if isEnter(k) {
			host := strings.TrimSpace(m.userFields[0].value)
			user := strings.TrimSpace(m.userFields[1].value)
			if host == "" || user == "" {
				m.err = "enter both the SSH host and the service user"
				return m, nil
			}
			m.err, m.busy = "", "Connecting to "+user+"@"+host+" …"
			return m, connectCmd(host, user)
		}
		if m.focus == 2 {
			switch k.String() {
			case "left", "right", "space", " ", "o":
				m.nodeOS = m.nodeOS.Other()
			}
			return m, nil
		}
		editField(&m.userFields[m.focus], k)
		return m, nil

	case phaseReady:
		switch {
		case k.String() == "ctrl+s":
			return m.saveGuide(), nil
		case isEsc(k):
			m.phase, m.err = phaseUser, ""
		case k.String() == "r":
			m.checks, m.err = nil, ""
			m.busy = "Re-running the checks …"
			return m, m.readinessCmd()
		case isEnter(k):
			if len(m.checks) == 0 {
				return m, nil
			}
			if install.Blocking(m.checks) {
				m.err = "finish the failed steps first, then press r to check again"
				return m, nil
			}
			m.err, m.note, m.phase = "", "", phaseType
		}
		return m, nil

	case phaseType:
		switch {
		case isEsc(k):
			m.phase = phaseReady
		case k.String() == "1" || isEnter(k):
			m.typeChoice = 1
			m.phase = phaseSettings
			if m.settingsFields == nil {
				m.settingsFields = defaultSettings(m.userFields[0].value, m.latest, m.latestErr)
			}
			m.focus = 0
		case k.String() == "2" || k.String() == "3":
			m.err = "2- and 3-node installs come in Stages C and D"
		}
		return m, nil

	case phaseSettings:
		if f, ok := moveFocus(m.focus, len(m.settingsFields), k); ok {
			m.focus = f
			return m, nil
		}
		if isEsc(k) {
			m.phase, m.err = phaseType, ""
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
			m.phase, m.checks, m.facts = phasePreflight, nil, nil
			m.busy = "Running pre-install checks on " + s.Host + " …"
			ctx, cancel := context.WithCancel(context.Background())
			m.cancel = cancel
			return m, preflightCmd(ctx, m.client, s, resume != nil)
		}
		editField(&m.settingsFields[m.focus], k)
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
			m.busy = "Re-running pre-install checks …"
			return m, preflightCmd(context.Background(), m.client, s, m.resume != nil)
		case isEnter(k):
			if install.Blocking(m.checks) {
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

func defaultSettings(host, latest, latestErr string) []field {
	name := strings.Trim(nonName.ReplaceAllString(strings.ToLower(strings.TrimSpace(host)), "-"), "-")
	return []field{
		{label: "Cluster name", value: name, hint: "local name; the config is saved as ~/.garage-installer/clusters/<name>.json"},
		{label: "Workdir", value: "~/garage", hint: "on the node, inside the service user's home: compose, garage.toml, data, meta"},
		{label: "Capacity (GiB)", value: "100", hint: "storage capacity assigned to this node in the layout"},
		versionField(latest, latestErr),
		{label: "S3 region", value: install.DefaultRegion, hint: "the region S3 clients sign with (garage.toml s3_region); us-east-1 suits most clients"},
	}
}

func (m Model) settings() install.Settings {
	gb, _ := strconv.Atoi(strings.TrimSpace(m.settingsFields[2].value))
	return install.Settings{
		ClusterName:   strings.TrimSpace(m.settingsFields[0].value),
		Host:          strings.TrimSpace(m.userFields[0].value),
		SSHUser:       strings.TrimSpace(m.userFields[1].value),
		Workdir:       strings.TrimSpace(m.settingsFields[1].value),
		CapacityGB:    gb,
		GarageVersion: strings.TrimSpace(m.settingsFields[3].value),
		Region:        strings.TrimSpace(m.settingsFields[4].value),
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
	if st != nil && (st.Settings.Host != s.Host || st.Settings.SSHUser != s.SSHUser) {
		return s, nil, fmt.Errorf("an unfinished install named %q targets %s@%s; choose another name", s.ClusterName, st.Settings.SSHUser, st.Settings.Host)
	}
	return s, st, nil
}

func (m Model) beginInstall() (tea.Model, tea.Cmd) {
	st := m.resume
	if st == nil {
		var err error
		st, err = install.NewState(m.settings(), m.facts, m.client.RemoteIP())
		if err != nil {
			m.err = err.Error()
			return m, nil
		}
		if err := st.Save(); err != nil {
			m.err = "saving install state: " + err.Error()
			return m, nil
		}
	} else {
		// Keep the original secrets; refresh what was detected.
		st.Facts = *m.facts
	}
	m.client.DockerBin, m.client.DockerHost = st.Facts.DockerBin, st.Facts.DockerHost
	m.engine = &install.Engine{Conn: m.client, Garage: garage.New(m.client), State: st}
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
	case phaseUser:
		body = m.viewUser()
	case phaseReady:
		body = m.viewReady()
	case phaseType:
		body = m.viewType()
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
	case phaseUser:
		return "[tab/↑↓] field  [←→] node OS  [ctrl+s] save the checklist  [enter] connect  [esc] back"
	case phaseReady:
		return "[enter] continue  [r] check again  [ctrl+s] save the checklist  [esc] back"
	case phaseSettings:
		return "[tab/↑↓] field  [enter] next  [esc] back"
	case phaseType:
		return "[1] single node  [enter] next  [esc] back"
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

// setupParams are the values the checklist is filled in with.
func (m Model) setupParams() nodesetup.Params {
	return nodesetup.Params{
		OS:      m.nodeOS,
		Host:    strings.TrimSpace(m.userFields[0].value),
		User:    strings.TrimSpace(m.userFields[1].value),
		KeyPath: nodesetup.FindPublicKey(),
	}
}

func (m Model) viewUser() string {
	var b strings.Builder
	b.WriteString(style.Title.Render("1 · Node and service user") + "\n\n")
	b.WriteString(renderUserFields(m))
	steps := nodesetup.Steps(m.setupParams())
	b.WriteString("\n" + style.Title.Render("Preparing a "+m.nodeOS.Label()+" node, one time, by an admin:") + "\n")
	for _, s := range steps {
		opt := ""
		if s.Optional {
			opt = style.Dim.Render("  (optional)")
		}
		b.WriteString(fmt.Sprintf("  %d. %s%s\n", s.N, s.Title, opt))
	}
	b.WriteString("\n" + style.Dim.Render("[ctrl+s] saves the full commands, with this host, user and your workstation's key filled in,\nto ~/.garage-installer/. garage-tui never runs them and never uses sudo.\nAlready done? Press enter: the next screen checks the node."))
	return b.String()
}

func renderUserFields(m Model) string {
	var b strings.Builder
	for i, f := range m.userFields {
		cursor, val := "  ", f.value
		if i == m.focus {
			cursor, val = "▸ ", val+"_"
		}
		label := fmt.Sprintf("%-16s", f.label)
		if i == m.focus {
			b.WriteString(style.Title.Render(cursor+label) + " " + val + "\n")
		} else {
			b.WriteString(cursor + label + " " + val + "\n")
		}
		b.WriteString(style.Dim.Render("                   "+f.hint) + "\n")
	}
	cursor, label := "  ", fmt.Sprintf("%-16s", "Node OS")
	val := m.nodeOS.Label()
	if m.focus == 2 {
		cursor, val = "▸ ", "◂ "+val+" ▸"
		b.WriteString(style.Title.Render(cursor+label) + " " + val + "\n")
	} else {
		b.WriteString(cursor + label + " " + val + "\n")
	}
	b.WriteString(style.Dim.Render("                   which checklist to show; the node's real OS is detected after login") + "\n")
	return b.String()
}

// saveGuide writes the filled-in checklist under ~/.garage-installer/ (no
// secrets in it: the public key is named, not included).
func (m Model) saveGuide() Model {
	p := m.setupParams()
	if p.Host == "" {
		m.err = "enter the SSH host first, so the commands can use it"
		return m
	}
	base, err := config.BaseDir()
	if err != nil {
		m.err = err.Error()
		return m
	}
	name := nonName.ReplaceAllString(strings.ToLower(p.Host), "-")
	path := filepath.Join(base, "node-setup-"+name+"-"+string(p.OS)+".md")
	if err := os.MkdirAll(base, 0o700); err == nil {
		err = os.WriteFile(path, []byte(nodesetup.Guide(p)), 0o644)
	}
	if err != nil {
		m.err = "couldn't save the checklist: " + err.Error()
		return m
	}
	m.err, m.note = "", "Saved "+path
	return m
}

// readinessChecks keeps the pre-install checks that a setup step verifies.
// The rest (ports, disk, image, an existing container) depend on settings
// that aren't chosen yet and run later.
func readinessChecks(all []install.Check) []install.Check {
	ubuntu := nodesetup.Steps(nodesetup.Params{OS: nodesetup.Ubuntu})
	mac := nodesetup.Steps(nodesetup.Params{OS: nodesetup.MacOS})
	var out []install.Check
	for _, c := range all {
		if nodesetup.StepFor(ubuntu, c.Name) != 0 || nodesetup.StepFor(mac, c.Name) != 0 {
			out = append(out, c)
		}
	}
	return out
}

// startReady runs the readiness checks as soon as the SSH login works.
func (m Model) startReady() (tea.Model, tea.Cmd) {
	m.phase, m.checks, m.facts, m.note = phaseReady, nil, nil, ""
	m.busy = "Checking the node …"
	return m, m.readinessCmd()
}

func (m Model) readinessCmd() tea.Cmd {
	version := m.latest
	if version == "" {
		version = install.FallbackGarageVersion
	}
	s := install.Settings{
		Host: strings.TrimSpace(m.userFields[0].value), SSHUser: strings.TrimSpace(m.userFields[1].value),
		Workdir: "~/garage", CapacityGB: 1, GarageVersion: version, Region: install.DefaultRegion,
	}
	return preflightCmd(context.Background(), m.client, s, false)
}

// viewReady shows each check and, for a failed one, the step of the
// checklist that fixes it, in the node's real OS (not the one picked on the
// first screen, which was only a guess).
func (m Model) viewReady() string {
	var b strings.Builder
	b.WriteString(style.Title.Render("2 · Is the node ready?") + "\n\n")
	nodeOS := m.nodeOS
	if m.facts != nil && m.facts.Platform.OS == "darwin" {
		nodeOS = nodesetup.MacOS
	} else if m.facts != nil && m.facts.Platform.OS == "linux" {
		nodeOS = nodesetup.Ubuntu
	}
	steps := nodesetup.Steps(nodesetup.Params{OS: nodeOS})
	for _, c := range m.checks {
		b.WriteString(fmt.Sprintf("%s  %-20s %s\n", statusStyle(c.Status).Render(fmt.Sprintf("%-4s", c.Status)), c.Name, c.Detail))
		if c.Status == install.Fail || c.Status == install.Warn {
			if n := nodesetup.StepFor(steps, c.Name); n > 0 {
				b.WriteString(style.Dim.Render(fmt.Sprintf("      → step %d: %s", n, steps[n-1].Title)) + "\n")
			}
			if c.Fix != "" {
				b.WriteString(style.Dim.Render("      → "+c.Fix) + "\n")
			}
		}
	}
	switch {
	case len(m.checks) == 0:
	case install.Blocking(m.checks):
		b.WriteString("\n" + style.Dim.Render("Do the steps above (ctrl+s saves the checklist for "+nodeOS.Label()+" with your host and user filled in), then press r."))
	default:
		b.WriteString("\n" + style.OK.Render("The node is ready."))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) viewType() string {
	var b strings.Builder
	b.WriteString(style.Title.Render("3 · Deployment type") + "\n\n")
	b.WriteString(style.OK.Render("▸ [1] Single node") + "   one copy of the data. Reads and writes stop while the node is down;\n")
	b.WriteString(style.Dim.Render("                       the data stays on its disk and is there when the node returns.") + "\n")
	b.WriteString(style.Dim.Render("  [2] Two nodes     (Stage C) every object on both disks. With one node down, reads continue and writes stop.") + "\n")
	b.WriteString(style.Dim.Render("  [3] Three nodes   (Stage D) with one node down, reads and writes both continue."))
	return b.String()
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
	for _, c := range m.checks {
		b.WriteString(fmt.Sprintf("%s  %-20s %s\n", statusStyle(c.Status).Render(fmt.Sprintf("%-4s", c.Status)), c.Name, c.Detail))
		if c.Fix != "" && (c.Status == install.Fail || c.Status == install.Warn) {
			b.WriteString(style.Dim.Render("      → "+c.Fix) + "\n")
		}
	}
	if len(m.checks) > 0 && !install.Blocking(m.checks) {
		b.WriteString("\n" + style.OK.Render("All required checks passed."))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) viewConfirm() string {
	s := m.settings()
	if m.resume != nil {
		s = m.resume.Settings
	}
	f := m.facts
	return style.Title.Render("6 · Ready to install") + "\n\n" +
		fmt.Sprintf("  Cluster        %s (single node, replication factor 1)\n", s.ClusterName) +
		fmt.Sprintf("  Node           %s@%s  (%s/%s, Docker %s, %s)\n", s.SSHUser, s.Host, f.Platform.OS, f.Platform.Arch, f.Docker.ServerVersion, f.DockerKind) +
		fmt.Sprintf("  Workdir        %s\n", f.Workdir) +
		fmt.Sprintf("  Image          %s:%s, running as uid %d (not root)\n", install.Image, s.GarageVersion, f.Identity.UID) +
		fmt.Sprintf("  Ports          3900 S3 · 3901 RPC · 3902 web · 3903 admin/metrics\n") +
		fmt.Sprintf("  Capacity       %d GiB\n", s.CapacityGB) +
		fmt.Sprintf("  Config file    ~/.garage-installer/clusters/%s.json (0600)\n\n", s.ClusterName) +
		style.Dim.Render("New secrets are generated locally and sent to the node over SSH stdin only.\n~/.garage-installer/config.json (legacy-node-1/legacy-node-2) is never written.")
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
		fmt.Sprintf("  S3 endpoint    %s   (region: %s)\n", style.Link.Render(fmt.Sprintf("http://%s:%d", s.Host, install.Ports.S3)), s.S3Region()) +
		fmt.Sprintf("  Admin API      %s\n", style.Link.Render(fmt.Sprintf("http://%s:%d", s.Host, install.Ports.Admin))) +
		fmt.Sprintf("  Config file    %s\n", st.ClusterFile) +
		fmt.Sprintf("  Admin token    %s\n", st.Secrets.AdminToken) +
		style.Dim.Render("                 shown once here; it's also stored in the config file above") + "\n\n" +
		style.Dim.Render(fmt.Sprintf("  %s is now selected: Monitor and Manage in the menu work on it.", s.ClusterName))
}
