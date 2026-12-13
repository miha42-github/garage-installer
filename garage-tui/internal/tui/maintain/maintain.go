// Package maintain is the shell's section for changing an installed cluster:
// upgrade Garage, add a node, turn HTTPS on, or adopt a Deno wizard cluster.
package maintain

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"garage-tui/internal/config"
	"garage-tui/internal/install"
	"garage-tui/internal/tui/nav"
	"garage-tui/internal/tui/style"
)

// Target is what the section can work on.
type Target struct {
	// Cluster and Cfg are the selected cluster; Cfg is nil when there is
	// none, or it is the wizard's config.json.
	Cluster string
	Cfg     *config.GarageClusterFile
	// Legacy says a config.json exists that could be adopted.
	Legacy bool
	// Unfinished is "upgrade", "add-node" or "".
	Unfinished string
}

type kind int

const (
	upgrade kind = iota
	addNode
	adopt
	tlsOn
	tlsOff
)

type action struct {
	kind     kind
	rollback bool
	label    string
	desc     string
}

type field struct {
	label, hint, value string
	toggle             bool
}

func (f field) on() bool { return f.value == "yes" }

type phase int

const (
	phaseMenu phase = iota
	phaseForm
	phaseRun
)

// Model is the section.
type Model struct {
	ops    Ops
	target Target
	phase  phase
	height int

	idx    int
	act    action
	fields []field
	focus  int
	err    string

	run          *run
	out          string
	asking       bool
	answer       string
	finished     bool
	result       error
	resumable    bool // the run left a checkpoint behind
	interrupting bool
	confirm      string // already confirmed, by the install that asked for this
	scroll       int    // lines up from the end
}

// New builds the section.
func New(ops Ops) Model { return Model{ops: ops} }

// Running reports an operation in progress. The shell must not replace the
// model or quit without asking meanwhile.
func (m Model) Running() bool { return m.phase == phaseRun && !m.finished }

// Stop cancels a running operation.
func (m Model) Stop() {
	if m.Running() {
		m.run.cancel()
	}
}

// SetTarget chooses what the menu offers. A run, or its result, stays.
func (m Model) SetTarget(t Target) Model {
	if m.phase == phaseRun {
		return m
	}
	m.target, m.phase, m.idx, m.err = t, phaseMenu, 0, ""
	return m
}

func (m Model) actions() []action {
	t := m.target
	var out []action
	switch {
	case t.Unfinished == "upgrade":
		out = append(out,
			action{kind: upgrade, label: "Resume the upgrade", desc: "Carry on from the step that didn't finish."},
			action{kind: upgrade, rollback: true, label: "Roll back the upgrade", desc: "Put upgraded nodes back on the old version."})
	case t.Unfinished == "add-node":
		out = append(out,
			action{kind: addNode, label: "Resume adding the node", desc: "Carry on from the step that didn't finish."},
			action{kind: addNode, rollback: true, label: "Roll back adding the node", desc: "Put the existing nodes back as they were."})
	case t.Cfg != nil:
		out = append(out, action{kind: upgrade, label: "Upgrade Garage", desc: "A newer release of the same major version, one node at a time."})
		if n := len(t.Cfg.Nodes); n == 1 || n == 2 {
			out = append(out, action{kind: addNode, label: fmt.Sprintf("Add a node (%d → %d)", n, n+1),
				desc: "A copy of the data on every node. The service is down meanwhile."})
		}
	}
	if t.Cfg != nil && t.Unfinished == "" {
		if t.Cfg.TLS == nil {
			out = append(out, action{kind: tlsOn, label: "Enable HTTPS", desc: "A proxy on each node with its own certificate. Garage isn't restarted."})
		} else {
			out = append(out,
				action{kind: tlsOn, label: "Renew HTTPS certificates", desc: "New certificates from the same authority."},
				action{kind: tlsOff, label: "Turn HTTPS off", desc: "Remove the proxies. The plain S3 port is unaffected."})
		}
	}
	if t.Legacy {
		out = append(out, action{kind: adopt, label: "Adopt the Deno wizard cluster", desc: "Give it a cluster file here. Nothing on the nodes changes."})
	}
	return out
}

func (m Model) form(a action) []field {
	switch {
	case a.rollback:
		return nil
	case a.kind == upgrade && m.target.Unfinished == "":
		return []field{
			{label: "Version", hint: "empty for the newest release"},
			{label: "Stop after one node", hint: "space toggles", value: "no", toggle: true},
		}
	case a.kind == upgrade:
		return []field{{label: "Stop after one node", hint: "space toggles", value: "no", toggle: true}}
	case a.kind == addNode && m.target.Unfinished == "":
		return []field{
			{label: "New node's host", hint: "SSH host or ~/.ssh/config alias; prepare it first"},
			{label: "Service user", hint: "empty for the same as the first node"},
			{label: "Workdir", hint: "empty for the default"},
			{label: "Zone", hint: "empty for the next free one"},
		}
	case a.kind == tlsOn:
		return []field{
			{label: "Port", hint: "empty for 3443"},
			{label: "Extra names", hint: "other DNS names or addresses, comma separated"},
		}
	case a.kind == adopt:
		return []field{
			{label: "Cluster name", hint: "for the new cluster file"},
			{label: "Service user", hint: "the account that runs the containers"},
		}
	}
	return nil
}

func (m Model) value(label string) string {
	for _, f := range m.fields {
		if f.label == label {
			return strings.TrimSpace(f.value)
		}
	}
	return ""
}

// operation turns the form into the call the command line would make. The
// typed confirmation is left to the operation: Confirm stays empty.
func (m Model) operation() func(context.Context, io.Reader, io.Writer) error {
	ops, a, cluster := m.ops, m.act, m.target.Cluster
	switch a.kind {
	case upgrade:
		o := install.UpgradeOptions{Cluster: cluster, Version: m.value("Version"), OneNode: m.value("Stop after one node") == "yes", Rollback: a.rollback}
		return func(ctx context.Context, in io.Reader, out io.Writer) error { return ops.Upgrade(ctx, o, in, out) }
	case addNode:
		o := install.AddNodeOptions{Cluster: cluster, Host: m.value("New node's host"), SSHUser: m.value("Service user"),
			Workdir: m.value("Workdir"), Zone: m.value("Zone"), Rollback: a.rollback}
		return func(ctx context.Context, in io.Reader, out io.Writer) error { return ops.AddNode(ctx, o, in, out) }
	}
	if a.kind == tlsOn || a.kind == tlsOff {
		o := install.TLSOptions{Cluster: cluster, Disable: a.kind == tlsOff, Confirm: m.confirm}
		o.Port, _ = strconv.Atoi(m.value("Port"))
		o.Names = strings.FieldsFunc(m.value("Extra names"), func(r rune) bool { return r == ',' || r == ' ' })
		return func(ctx context.Context, in io.Reader, out io.Writer) error { return ops.TLS(ctx, o, in, out) }
	}
	o := install.AdoptOptions{Name: m.value("Cluster name"), User: m.value("Service user")}
	return func(ctx context.Context, _ io.Reader, out io.Writer) error { return ops.Adopt(ctx, o, out) }
}

func (m Model) begin() (Model, tea.Cmd) {
	if m.act.kind == addNode && !m.act.rollback && m.target.Unfinished == "" && m.value("New node's host") == "" {
		m.err = "the new node's host is needed"
		return m, nil
	}
	if m.act.kind == adopt && (m.value("Cluster name") == "" || m.value("Service user") == "") {
		m.err = "both a name and a user are needed"
		return m, nil
	}
	if v := m.value("Port"); v != "" {
		if _, err := strconv.Atoi(v); err != nil {
			m.err = "the port must be a number"
			return m, nil
		}
	}
	op := m.operation()
	m.phase, m.err, m.asking, m.answer, m.finished, m.result, m.interrupting, m.scroll = phaseRun, "", false, "", false, nil, false, 0
	m.resumable = false
	m.out = ""
	r, cmd := start(op)
	m.run = r
	return m, cmd
}

// EnableHTTPS starts turning HTTPS on for a cluster just installed. The
// install's confirmation covered it, so it isn't asked for again.
func (m Model) EnableHTTPS(t Target) (Model, tea.Cmd) {
	m = m.SetTarget(t)
	m.act, m.fields, m.confirm = action{kind: tlsOn, label: "Enable HTTPS"}, nil, t.Cluster
	return m.begin()
}

// Init does nothing: the section waits for a choice.
func (m Model) Init() tea.Cmd { return nil }

// Update handles keys and the running operation's messages.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.height = msg.Height
	case outputMsg:
		if msg.run == m.run {
			m.out += msg.text
			return m, m.run.next()
		}
	case askMsg:
		if msg.run == m.run {
			m.asking, m.answer, m.scroll = true, "", 0
			return m, m.run.next()
		}
	case doneMsg:
		if msg.run == m.run {
			m.finished, m.asking, m.result = true, false, msg.err
			m.resumable = m.act.kind != adopt && install.Unfinished(m.target.Cluster) != ""
			// The cluster file may have changed, even by a run that failed.
			name := m.target.Cluster
			if m.act.kind == adopt {
				name = m.value("Cluster name")
				if msg.err != nil {
					name = ""
				}
			}
			return m, func() tea.Msg { return nav.ChangedMsg{Cluster: name} }
		}
	case tea.KeyPressMsg:
		return m.key(msg)
	}
	return m, nil
}

func typed(value string, k tea.KeyPressMsg) string {
	switch {
	case k.String() == "backspace":
		if r := []rune(value); len(r) > 0 {
			return string(r[:len(r)-1])
		}
	case k.Text != "":
		return value + k.Text
	}
	return value
}

func back() tea.Msg { return nav.BackMsg{} }

func (m Model) key(k tea.KeyPressMsg) (Model, tea.Cmd) {
	switch m.phase {
	case phaseMenu:
		acts := m.actions()
		switch k.String() {
		case "esc", "left", "q":
			return m, back
		case "up", "k":
			m.idx = max(m.idx-1, 0)
		case "down", "j":
			m.idx = min(m.idx+1, max(len(acts)-1, 0))
		case "enter":
			if m.idx < len(acts) {
				m.act, m.focus, m.err, m.confirm = acts[m.idx], 0, "", ""
				m.fields = m.form(m.act)
				// Nothing to ask: the operation shows its plan and waits.
				if len(m.fields) == 0 {
					return m.begin()
				}
				m.phase = phaseForm
			}
		}
	case phaseForm:
		f := &m.fields[m.focus]
		switch k.String() {
		case "esc":
			m.phase = phaseMenu
		case "up", "shift+tab":
			m.focus = max(m.focus-1, 0)
		case "down", "tab":
			m.focus = min(m.focus+1, len(m.fields)-1)
		case "enter":
			if m.focus < len(m.fields)-1 {
				m.focus++
				return m, nil
			}
			return m.begin()
		default:
			m.fields = append([]field{}, m.fields...)
			f = &m.fields[m.focus]
			switch {
			case f.toggle && k.String() == "space":
				f.value = map[bool]string{true: "no", false: "yes"}[f.on()]
			case !f.toggle:
				f.value = typed(f.value, k)
			}
		}
	case phaseRun:
		return m.runKey(k)
	}
	return m, nil
}

func (m Model) runKey(k tea.KeyPressMsg) (Model, tea.Cmd) {
	switch {
	case k.String() == "up":
		m.scroll++
	case k.String() == "down":
		m.scroll = max(m.scroll-1, 0)
	case m.finished:
		if k.String() == "enter" || k.String() == "esc" {
			m.phase = phaseMenu
			return m, back
		}
	case m.asking:
		switch k.String() {
		case "enter":
			m.asking = false
			m.run.input <- m.answer
		case "esc":
			// An empty answer is "not confirmed".
			m.asking = false
			m.run.input <- ""
		default:
			m.answer = typed(m.answer, k)
		}
	case k.String() == "m":
		return m, back
	case k.String() == "esc":
		if m.interrupting {
			m.run.cancel()
		}
		m.interrupting = true
	default:
		m.interrupting = false
	}
	return m, nil
}

// Hint is the footer's key help.
func (m Model) Hint() string {
	switch {
	case m.phase == phaseMenu:
		return "[↑↓] choose  [enter] select  [esc] menu"
	case m.phase == phaseForm:
		return "[↑↓] field  [enter] next/start  [esc] back"
	case m.finished:
		return "[↑↓] scroll  [enter] done"
	case m.asking:
		return "type the cluster name  [enter] confirm  [esc] cancel"
	}
	return "[↑↓] scroll  [m] menu, keeps running  [esc esc] interrupt"
}

// Body renders the section w wide.
func (m Model) Body(w int) string {
	switch m.phase {
	case phaseForm:
		return m.formView()
	case phaseRun:
		return m.runView(w)
	}
	return m.menuView(w)
}

func (m Model) menuView(w int) string {
	acts := m.actions()
	if len(acts) == 0 {
		return style.Dim.Render("Nothing to change here. Choose a garage-tui cluster under Clusters.")
	}
	var b strings.Builder
	if m.target.Cfg != nil {
		b.WriteString(style.Text.Render(fmt.Sprintf("Cluster %s · %d node(s) · Garage %s", m.target.Cluster, len(m.target.Cfg.Nodes), m.target.Cfg.Cluster.GarageVersion)) + "\n\n")
	}
	for i, a := range acts {
		if i == m.idx {
			b.WriteString(style.SelectRow(a.label, w-2) + "\n")
		} else {
			b.WriteString(style.Text.Render(a.label) + "\n")
		}
		b.WriteString(style.Dim.Render("  "+a.desc) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) formView() string {
	var b strings.Builder
	b.WriteString(style.Title.Render(m.act.label) + "\n\n")
	for i, f := range m.fields {
		label := fmt.Sprintf("%-22s", f.label)
		value := f.value
		if i == m.focus {
			label = style.Active.Render("▸ " + label)
			if !f.toggle {
				value += "█"
			}
		} else {
			label = style.Text.Render("  " + label)
		}
		b.WriteString(label + style.Text.Render(value) + "\n")
		b.WriteString(style.Dim.Render("    "+f.hint) + "\n")
	}
	if m.err != "" {
		b.WriteString("\n" + style.Err.Render(m.err) + "\n")
	}
	b.WriteString("\n" + style.Dim.Render("You'll see the plan before anything changes, and confirm it by typing the name."))
	return b.String()
}

// lineStyle colours the operation's plain output.
func lineStyle(l string) lipgloss.Style {
	t := strings.TrimSpace(l)
	switch {
	case strings.HasPrefix(t, "PASS"):
		return style.OK.Bold(false)
	case strings.HasPrefix(t, "WARN"):
		return style.Warn.Bold(false)
	case strings.HasPrefix(t, "FAIL"):
		return style.Err
	case strings.HasPrefix(t, "["):
		return style.Title
	}
	return style.Text
}

func (m Model) runView(w int) string {
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(m.out, "\n"), "\n") {
		st := lineStyle(l)
		for _, part := range strings.Split(lipgloss.NewStyle().Width(max(w-2, 20)).Render(l), "\n") {
			lines = append(lines, st.Render(strings.TrimRight(part, " ")))
		}
	}

	var foot []string
	switch {
	case m.finished && m.result != nil:
		foot = []string{"", style.Err.Render("✗ " + m.result.Error())}
		if m.resumable {
			foot = append(foot, style.Dim.Render("It is part-done. Open this section again to resume or roll back."))
		}
	case m.finished:
		foot = []string{"", style.OK.Render("✓ finished")}
	case m.asking:
		foot = []string{"", style.Active.Render("> " + m.answer + "█")}
	case m.interrupting:
		foot = []string{"", style.Warn.Render("Press esc again to interrupt. The change is left part-done, to resume or roll back.")}
	default:
		foot = []string{"", style.Active.Render("⋯ working")}
	}

	visible := max(m.height-8-len(foot), 5)
	last := len(lines) - min(m.scroll, max(len(lines)-visible, 0))
	lines = lines[max(last-visible, 0):last]
	return strings.Join(append(lines, foot...), "\n")
}
