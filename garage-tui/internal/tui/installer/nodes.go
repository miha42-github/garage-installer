package installer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/config"
	"garage-tui/internal/install"
	"garage-tui/internal/nodesetup"
	"garage-tui/internal/sshexec"
	"garage-tui/internal/tui/style"
)

// The deployment type comes first and decides how many nodes the next
// screen asks for. Each node has a host, a service user and an OS; the
// node-setup checklist and the readiness check run per node.

type nodeStatus int

const (
	nsIdle nodeStatus = iota
	nsConnecting
	nsChecking
	nsDone
	nsFailed
)

type nodeState struct {
	host, user string
	os         nodesetup.OS
	client     *sshexec.Client
	facts      *install.Facts
	checks     []install.Check // readiness checks, only those a setup step verifies
	status     nodeStatus
	err        string // why the SSH login failed
}

func (n nodeState) trimmed() (host, user string) {
	return strings.TrimSpace(n.host), strings.TrimSpace(n.user)
}

// maxNodes is the most the type screen offers; install.MaxNodes is what can
// be installed.
const maxNodes = 3

// nodeCols: host, user, OS.
const nodeCols = 3

func defaultOS() nodesetup.OS {
	// Most people install on the kind of machine they sit at. The node's real
	// OS is detected once the SSH login works.
	if runtime.GOOS == "darwin" {
		return nodesetup.MacOS
	}
	return nodesetup.Ubuntu
}

// ensureNodes sizes the node list to the chosen type, keeping what was typed.
func (m *Model) ensureNodes() {
	for len(m.nodes) < m.nodeCount {
		n := nodeState{user: "garage", os: defaultOS()}
		if len(m.nodes) > 0 { // later nodes start like the first
			n.user, n.os = m.nodes[0].user, m.nodes[0].os
		}
		m.nodes = append(m.nodes, n)
	}
	if len(m.nodes) > m.nodeCount {
		m.closeNodes(m.nodeCount)
		m.nodes = m.nodes[:m.nodeCount]
	}
	m.resume, m.inList = nil, false
	if m.cell >= len(m.nodes)*nodeCols {
		m.cell = 0
	}
}

// closeNodes drops the SSH connections of nodes[from:].
func (m *Model) closeNodes(from int) {
	for i := from; i < len(m.nodes); i++ {
		if c := m.nodes[i].client; c != nil {
			_ = c.Close()
			m.nodes[i].client = nil
		}
	}
}

func (m Model) setupParams(i int) nodesetup.Params {
	n := m.nodes[i]
	host, user := n.trimmed()
	return nodesetup.Params{OS: n.os, Host: host, User: user, KeyPath: nodesetup.FindPublicKey()}
}

// host0 and user0 are the first node's, which the single-node install uses.
func (m Model) host0() string { h, _ := m.nodes[0].trimmed(); return h }
func (m Model) user0() string { _, u := m.nodes[0].trimmed(); return u }

// stepKey maps pgup/pgdn (and ctrl+p/ctrl+n) to a step move; they can't be
// typed into the host or user fields.
func stepKey(k tea.KeyPressMsg) int {
	switch k.String() {
	case "pgdown", "ctrl+n":
		return 1
	case "pgup", "ctrl+p":
		return -1
	}
	return 0
}

// arrowStep is stepKey for the arrows, on screens where nothing else uses them.
func arrowStep(k tea.KeyPressMsg) int {
	switch k.String() {
	case "down", "j":
		return 1
	case "up", "k":
		return -1
	}
	return 0
}

func clampStep(i, n int) int {
	if i < 0 {
		return 0
	}
	if i >= n {
		return n - 1
	}
	return i
}

// stepDetailLines caps the commands shown under the step list so the screen
// fits a normal terminal; the saved guide has everything.
const stepDetailLines = 15

// --- screen 1: deployment type ---

type typeOption struct {
	title, text string
}

var typeOptions = [maxNodes]typeOption{
	{"Single node", "one copy of the data. Reads and writes stop while the node is down; the data stays\n                   on its disk and is there when the node returns."},
	{"Two nodes", "every object on both disks. With one node down, reads continue and writes stop."},
	{"Three nodes", "with one node down, reads and writes both continue."},
}

func (m Model) viewType() string {
	var b strings.Builder
	b.WriteString(style.Title.Render("1 · Deployment type") + "\n\n")
	for i, o := range typeOptions {
		line := fmt.Sprintf("[%d] %-12s %s", i+1, o.title, o.text)
		if i+1 == m.nodeCount {
			b.WriteString(style.OK.Render("▸ "+line) + "\n")
		} else {
			b.WriteString(style.Dim.Render("  "+line) + "\n")
		}
	}
	b.WriteString("\n" + style.Dim.Render("The next screens ask for each node, show its setup checklist and check it.\nThree nodes can be prepared and checked, but not installed yet."))
	return b.String()
}

func (m Model) handleTypeKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	pick := func(n int) (tea.Model, tea.Cmd) {
		m.nodeCount, m.err = n, ""
		m.ensureNodes()
		m.phase = phaseNodes
		return m, nil
	}
	switch s := k.String(); {
	case isEsc(k):
		return m, back
	case s == "1" || s == "2" || s == "3":
		return pick(int(s[0] - '0'))
	case s == "up" || s == "k":
		m.nodeCount = clampStep(m.nodeCount-2, maxNodes) + 1
	case s == "down" || s == "j":
		m.nodeCount = clampStep(m.nodeCount, maxNodes) + 1
	case isEnter(k):
		return pick(m.nodeCount)
	}
	return m, nil
}

// --- screen 2: the nodes ---

func (m Model) viewNodes(width int) string {
	var b strings.Builder
	title := "2 · Node"
	if m.nodeCount > 1 {
		title = fmt.Sprintf("2 · The %d nodes", m.nodeCount)
	}
	b.WriteString(style.Title.Render(title) + "\n\n")
	row := m.cell / nodeCols
	for i, n := range m.nodes {
		b.WriteString(fmt.Sprintf("  Node %d  ", i+1))
		cells := []struct {
			label, val string
			w          int
		}{{"host", n.host, 22}, {"user", n.user, 12}, {"OS", n.os.Label(), 16}}
		for c, cell := range cells {
			val := cell.val
			focused := !m.inList && m.cell == i*nodeCols+c
			if focused && c < 2 {
				val += "_"
			}
			if c == 2 && focused {
				val = "◂ " + val + " ▸"
			}
			text := fmt.Sprintf("%s: %-*s", cell.label, cell.w, val)
			if focused {
				b.WriteString(style.Title.Render(text))
			} else {
				b.WriteString(text)
			}
			b.WriteString("  ")
		}
		b.WriteString("\n")
	}
	hints := []string{"SSH host name or ~/.ssh/config alias, e.g. linux-node", "the unprivileged service user from step 1 of the checklist", "which checklist to show; the node's real OS is detected after login"}
	hint := hints[m.cell%nodeCols]
	if m.inList {
		hint = ""
	}
	b.WriteString(style.Dim.Render("          "+hint) + "\n")

	steps := nodesetup.Steps(m.setupParams(row))
	sel := clampStep(m.stepSel, len(steps))
	who := "node"
	if m.nodeCount > 1 {
		who = fmt.Sprintf("node %d", row+1)
	}
	heading := style.Title.Render("Preparing " + who + " (" + m.nodes[row].os.Label() + "), one time, by an admin:")
	if m.inList {
		heading += "  " + style.Active.Render("↑↓ to read each step")
	} else {
		heading += "  " + style.Dim.Render("tab to reach this list")
	}
	b.WriteString("\n" + heading + "\n")
	for i, s := range steps {
		opt := ""
		if s.Optional {
			opt = style.Dim.Render("  (optional)")
		}
		switch {
		case i == sel && m.inList:
			b.WriteString(style.Active.Render(fmt.Sprintf("▸ %d. %s", s.N, s.Title)) + opt + "\n")
		case i == sel:
			// Marks the step shown below without looking focused.
			b.WriteString(style.Title.Render(fmt.Sprintf("  %d. %s", s.N, s.Title)) + opt + "\n")
		default:
			b.WriteString(fmt.Sprintf("  %d. %s%s\n", s.N, s.Title, opt))
		}
	}
	b.WriteString("\n" + style.Text.Render(nodesetup.StepText(steps[sel], width-2, stepDetailLines)) + "\n")
	b.WriteString("\n" + style.Dim.Render("[ctrl+s] saves every step for every node, with its host, user and your\nworkstation's key filled in, to ~/.garage-installer/ · garage-tui never runs these or uses sudo.\nAlready done? Press enter: the next screen connects to each node and checks it."))
	return b.String()
}

func (m Model) handleNodesKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if k.String() == "ctrl+s" {
		return m.saveGuides(), nil
	}
	m.note = ""
	row, total := m.cell/nodeCols, len(m.nodes)*nodeCols
	steps := len(nodesetup.Steps(m.setupParams(row)))
	if d := stepKey(k); d != 0 {
		m.stepSel = clampStep(m.stepSel+d, steps)
		return m, nil
	}
	if isEnter(k) {
		return m.connectAll()
	}
	// Tab order is each node's fields, then its checklist.
	if m.inList {
		switch k.String() {
		case "up", "k":
			m.stepSel = clampStep(m.stepSel-1, steps)
		case "down", "j":
			m.stepSel = clampStep(m.stepSel+1, steps)
		case "tab":
			m.inList, m.cell, m.stepSel = false, (row+1)*nodeCols%total, 0
		case "shift+tab", "esc":
			m.inList = false
		}
		return m, nil
	}
	switch k.String() {
	case "tab":
		if m.cell%nodeCols == nodeCols-1 {
			m.inList = true
		} else {
			m.cell, m.stepSel = m.cell+1, 0
		}
		return m, nil
	case "shift+tab":
		if m.cell%nodeCols == 0 {
			// Back into the previous node's checklist.
			m.cell, m.inList, m.stepSel = (m.cell+total-1)%total, true, 0
		} else {
			m.cell, m.stepSel = m.cell-1, 0
		}
		return m, nil
	case "down":
		m.cell, m.stepSel = (m.cell+1)%total, 0
		return m, nil
	case "up":
		m.cell, m.stepSel = (m.cell+total-1)%total, 0
		return m, nil
	}
	if isEsc(k) {
		m.phase = phaseType
		return m, nil
	}
	n := &m.nodes[m.cell/nodeCols]
	switch m.cell % nodeCols {
	case 0:
		editText(&n.host, k)
	case 1:
		editText(&n.user, k)
	case 2:
		switch k.String() {
		case "left", "right", "space", " ", "o":
			n.os = n.os.Other()
			m.stepSel = 0
		}
	}
	return m, nil
}

func editText(s *string, k tea.KeyPressMsg) {
	f := field{value: *s}
	editField(&f, k)
	*s = f.value
}

// saveGuides writes the filled-in checklist for each node under
// ~/.garage-installer/. There are no secrets in it: the public key is named,
// not included.
func (m Model) saveGuides() Model {
	base, err := config.BaseDir()
	if err != nil {
		m.err = err.Error()
		return m
	}
	var saved []string
	for i := range m.nodes {
		p := m.setupParams(i)
		if p.Host == "" {
			continue
		}
		name := nonName.ReplaceAllString(strings.ToLower(p.Host), "-")
		path := filepath.Join(base, "node-setup-"+name+"-"+string(p.OS)+".md")
		if err := os.MkdirAll(base, 0o700); err != nil {
			m.err = "couldn't save the checklist: " + err.Error()
			return m
		}
		if err := os.WriteFile(path, []byte(nodesetup.Guide(p)), 0o644); err != nil {
			m.err = "couldn't save the checklist: " + err.Error()
			return m
		}
		saved = append(saved, path)
	}
	if len(saved) == 0 {
		m.err = "enter an SSH host first, so the commands can use it"
		return m
	}
	m.err, m.note = "", "Saved "+strings.Join(saved, "\n       ")
	return m
}

// connectAll validates the rows and opens an SSH connection to each node.
func (m Model) connectAll() (tea.Model, tea.Cmd) {
	seen := map[string]int{}
	for i, n := range m.nodes {
		host, user := n.trimmed()
		if host == "" || user == "" {
			m.err = fmt.Sprintf("node %d: enter both the SSH host and the service user", i+1)
			return m, nil
		}
		if j, dup := seen[host]; dup {
			m.err = fmt.Sprintf("nodes %d and %d are the same host; a cluster needs separate machines", j+1, i+1)
			return m, nil
		}
		seen[host] = i
	}
	m.err, m.note = "", ""
	m.closeNodes(0)
	var cmds []tea.Cmd
	for i := range m.nodes {
		n := &m.nodes[i]
		n.client, n.facts, n.checks, n.err, n.status = nil, nil, nil, "", nsConnecting
		host, user := n.trimmed()
		cmds = append(cmds, connectCmd(i, host, user))
	}
	m.phase, m.stepSel, m.inList = phaseReady, -1, false
	return m, tea.Batch(cmds...)
}

// --- screen 3: is each node ready? ---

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

func (m Model) readinessCmd(i int) tea.Cmd {
	version := m.latest
	if version == "" {
		version = install.FallbackGarageVersion
	}
	host, user := m.nodes[i].trimmed()
	s := install.Settings{Host: host, SSHUser: user, Workdir: "~/garage", CapacityGB: 1, GarageVersion: version, Region: install.DefaultRegion}
	return preflightCmd(context.Background(), i, m.nodes[i].client, s, false)
}

// realOS is the node's detected OS once known, else the one picked.
func (n nodeState) realOS() nodesetup.OS {
	if n.facts != nil {
		switch n.facts.Platform.OS {
		case "darwin":
			return nodesetup.MacOS
		case "linux":
			return nodesetup.Ubuntu
		}
	}
	return n.os
}

func (m Model) working() bool {
	for _, n := range m.nodes {
		if n.status == nsConnecting || n.status == nsChecking {
			return true
		}
	}
	return false
}

// problem reports whether any node can't be installed on yet.
func (m Model) problem() bool {
	for _, n := range m.nodes {
		if n.status == nsFailed || install.Blocking(n.checks) {
			return true
		}
	}
	return false
}

// fixStep finds the first node with a problem and the checklist step that
// fixes it: the step of its first failed check, or the user/SSH steps when
// the login itself failed.
func (m Model) fixStep() (node int, steps []nodesetup.Step, step int) {
	for i, n := range m.nodes {
		p := m.setupParams(i)
		p.OS = n.realOS()
		st := nodesetup.Steps(p)
		if n.status == nsFailed {
			return i, st, 1
		}
		for _, c := range n.checks {
			if c.Status == install.Fail {
				if s := nodesetup.StepFor(st, c.Name); s > 0 {
					return i, st, s
				}
			}
		}
	}
	return -1, nil, 0
}

func (m Model) viewReady(width int) string {
	var b strings.Builder
	b.WriteString(style.Title.Render("3 · Is each node ready?") + "\n\n")
	for i, n := range m.nodes {
		host, user := n.trimmed()
		head := fmt.Sprintf("Node %d  %s@%s", i+1, user, host)
		p := m.setupParams(i)
		p.OS = n.realOS()
		steps := nodesetup.Steps(p)
		switch n.status {
		case nsConnecting:
			b.WriteString(style.Title.Render(head) + "  " + style.Active.Render("connecting …") + "\n")
		case nsChecking:
			b.WriteString(style.Title.Render(head) + "  " + style.Active.Render("checking …") + "\n")
		case nsFailed:
			b.WriteString(style.Title.Render(head) + "  " + style.Err.Render("can't log in") + "\n")
			b.WriteString(style.Dim.Render("      "+install.TruncateOneLine(n.err, 110)) + "\n")
			b.WriteString(style.Dim.Render("      → steps 1–3: create the user, allow SSH, install your workstation's key") + "\n")
		default:
			b.WriteString(style.Title.Render(head) + "  " + style.Dim.Render(n.realOS().Label()) + "\n")
			for _, c := range n.checks {
				b.WriteString(fmt.Sprintf("  %s  %-20s %s\n", statusStyle(c.Status).Render(fmt.Sprintf("%-4s", c.Status)), c.Name, install.TruncateOneLine(c.Detail, 90)))
				if c.Status == install.Fail || c.Status == install.Warn {
					if s := nodesetup.StepFor(steps, c.Name); s > 0 {
						b.WriteString(style.Dim.Render(fmt.Sprintf("        → step %d: %s", s, steps[s-1].Title)) + "\n")
					}
				}
			}
		}
	}
	switch {
	case m.working():
	case m.problem():
		if i, steps, s := m.fixStep(); i >= 0 {
			sel := s - 1
			if m.stepSel >= 0 {
				sel = clampStep(m.stepSel, len(steps))
			}
			who := ""
			if m.nodeCount > 1 {
				who = fmt.Sprintf(" for node %d", i+1)
			}
			b.WriteString("\n" + style.Dim.Render(fmt.Sprintf("Step %d of %d%s", sel+1, len(steps), who)) + "\n")
			b.WriteString(style.Text.Render(nodesetup.StepText(steps[sel], width-2, stepDetailLines)) + "\n")
			b.WriteString("\n" + style.Dim.Render("Do the step"+who+", then press r. [↑↓] other steps · [ctrl+s] saves every step, filled in."))
		}
	case m.nodeCount > install.MaxNodes:
		b.WriteString("\n" + style.OK.Render(fmt.Sprintf("All %d nodes are ready.", m.nodeCount)) + "\n" +
			style.Dim.Render("Installing three nodes isn't built yet. Nothing more to do here."))
	case m.nodeCount > 1:
		b.WriteString("\n" + style.OK.Render(fmt.Sprintf("All %d nodes are ready.", m.nodeCount)))
	default:
		b.WriteString("\n" + style.OK.Render("The node is ready."))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) handleReadyKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case k.String() == "ctrl+s":
		return m.saveGuides(), nil
	case stepKey(k) != 0 || arrowStep(k) != 0:
		if m.problem() {
			_, steps, s := m.fixStep()
			cur := s - 1
			if m.stepSel >= 0 {
				cur = m.stepSel
			}
			m.stepSel = clampStep(cur+stepKey(k)+arrowStep(k), len(steps))
		}
	case isEsc(k):
		m.phase, m.err, m.note, m.stepSel = phaseNodes, "", "", 0
	case k.String() == "r":
		m.err, m.stepSel = "", -1
		var cmds []tea.Cmd
		for i := range m.nodes {
			n := &m.nodes[i]
			if n.client != nil {
				n.checks, n.status = nil, nsChecking
				cmds = append(cmds, m.readinessCmd(i))
			} else {
				host, user := n.trimmed()
				n.err, n.status = "", nsConnecting
				cmds = append(cmds, connectCmd(i, host, user))
			}
		}
		return m, tea.Batch(cmds...)
	case isEnter(k):
		switch {
		case m.working():
		case m.problem():
			m.err = "finish the failed steps first, then press r to check again"
		case m.nodeCount > install.MaxNodes:
			m.err = "installing three nodes isn't built yet; the nodes are ready for it"
		default:
			m.err, m.note = "", ""
			m.client = m.nodes[0].client
			m.phase = phaseSettings
			if m.settingsFields == nil {
				m.settingsFields = defaultSettings(m.host0(), m.latest, m.latestErr)
			}
			m.focus = 0
		}
	}
	return m, nil
}
