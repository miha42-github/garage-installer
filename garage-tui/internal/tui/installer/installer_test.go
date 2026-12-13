package installer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/config"
	"garage-tui/internal/install"
	"garage-tui/internal/nodesetup"
)

func key(code rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: code} }
func typed(s string) []tea.KeyPressMsg {
	var ks []tea.KeyPressMsg
	for _, r := range s {
		ks = append(ks, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return ks
}

func send(t *testing.T, m Model, ks ...tea.KeyPressMsg) Model {
	t.Helper()
	for _, k := range ks {
		next, _ := m.Update(k)
		m = next.(Model)
	}
	return m
}

// nodesScreen is the second screen with n nodes, all set to macOS.
func nodesScreen(t *testing.T, n int) Model {
	t.Helper()
	m := send(t, New(), typed(string(rune('0'+n)))...)
	if m.phase != phaseNodes || len(m.nodes) != n {
		t.Fatalf("after choosing %d nodes: phase=%v rows=%d", n, m.phase, len(m.nodes))
	}
	for i := range m.nodes {
		m.nodes[i].os = nodesetup.MacOS
	}
	return m
}

// The deployment type is the first screen, and it sets how many nodes the
// next screen asks for.
func TestTypeScreenIsFirstAndSetsTheNodeCount(t *testing.T) {
	m := New()
	if m.phase != phaseType {
		t.Fatalf("first screen = %v, want the deployment type", m.phase)
	}
	body := m.Body(100)
	for _, old := range []string{"Development only", "failed disk loses data", "survives one node going down"} {
		if strings.Contains(body, old) {
			t.Errorf("the type screen still says %q", old)
		}
	}
	for _, want := range []string{"1 · Deployment type", "Reads and writes stop while the node is down", "reads continue and writes stop", "reads and writes both continue"} {
		if !strings.Contains(body, want) {
			t.Errorf("the type screen lacks %q:\n%s", want, body)
		}
	}
	for n := 1; n <= 3; n++ {
		if got := len(nodesScreen(t, n).nodes); got != n {
			t.Errorf("choosing %d: %d node rows", n, got)
		}
	}
	// Up/down then enter works too, and Esc goes back to the menu.
	m = send(t, New(), key(tea.KeyDown), key(tea.KeyEnter))
	if m.nodeCount != 2 || m.phase != phaseNodes {
		t.Errorf("down+enter: count=%d phase=%v, want 2 nodes", m.nodeCount, m.phase)
	}
	if _, cmd := New().Update(key(tea.KeyEscape)); cmd == nil {
		t.Error("esc on the first screen should leave the wizard")
	}
}

func TestNodesScreenShowsExactCommands(t *testing.T) {
	m := nodesScreen(t, 1)
	m = send(t, m, typed("mac-node-2")...)
	body := m.Body(100)
	for _, want := range []string{"2 · Node", "host: mac-node-2", "macOS (Colima)", "Create the service user", "Install Colima",
		"sudo sysadminctl -addUser garage", "sudo createhomedir -c -u garage", "Run on the node, as an admin:", "ctrl+s"} {
		if !strings.Contains(body, want) {
			t.Errorf("macOS node screen lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "adduser") || strings.Contains(body, "<your-key>") {
		t.Error("the old Ubuntu text or a key placeholder is on the macOS screen")
	}

	// Tab twice to the OS cell, then the arrow keys flip it.
	m = send(t, m, key(tea.KeyTab), key(tea.KeyTab))
	if m.cell != 2 {
		t.Fatalf("cell = %d, want the OS cell (2)", m.cell)
	}
	m = send(t, m, key(tea.KeyRight))
	if m.nodes[0].os != nodesetup.Ubuntu {
		t.Errorf("right arrow on the OS cell left it at %q", m.nodes[0].os)
	}
	if body := m.Body(100); !strings.Contains(body, "Ubuntu (Docker)") || strings.Contains(body, "Install Colima") || !strings.Contains(body, "sudo adduser") {
		t.Errorf("Ubuntu checklist expected after the toggle:\n%s", body)
	}
	m = send(t, m, typed("zzz")...) // typing on the OS cell must not edit anything
	if h := m.nodes[0].host; h != "mac-node-2" {
		t.Errorf("typing on the OS cell changed the host to %q", h)
	}
}

func TestTwoNodesAreEnteredOnOneScreen(t *testing.T) {
	m := nodesScreen(t, 2)
	m = send(t, m, typed("mac-node-1")...)
	// host, user, OS, node 1's checklist, then node 2's host
	m = send(t, m, key(tea.KeyTab), key(tea.KeyTab), key(tea.KeyTab), key(tea.KeyTab))
	if m.cell != 3 || m.inList {
		t.Fatalf("cell = %d, want node 2's host (3)", m.cell)
	}
	m = send(t, m, typed("mac-node-2")...)
	body := m.Body(120)
	for _, want := range []string{"2 · The 2 nodes", "Node 1", "host: mac-node-1", "Node 2", "host: mac-node-2", "Preparing node 2 (macOS (Colima))"} {
		if !strings.Contains(body, want) {
			t.Errorf("two-node screen lacks %q:\n%s", want, body)
		}
	}
	// Node 2's commands use node 2's host.
	m = send(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown}, tea.KeyPressMsg{Code: tea.KeyPgDown})
	if body := m.Body(120); !strings.Contains(body, "<admin>@mac-node-2:/tmp/garage-tui.pub") {
		t.Errorf("step 3 should use node 2's host:\n%s", body)
	}
	// A new row starts like the first.
	if m.nodes[1].user != "garage" {
		t.Errorf("node 2's user = %q", m.nodes[1].user)
	}
}

func TestStepNavigation(t *testing.T) {
	m := nodesScreen(t, 1)
	m = send(t, m, typed("mac-node-2")...)
	m = send(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown}, tea.KeyPressMsg{Code: tea.KeyPgDown}) // step 3: the key
	body := m.Body(100)
	for _, want := range []string{"Step 3: Let your workstation log in", "scp ", "<admin>@mac-node-2:/tmp/garage-tui.pub", "ssh -t <admin>@mac-node-2"} {
		if !strings.Contains(body, want) {
			t.Errorf("step 3 lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "sudo sysadminctl") {
		t.Error("step 1's commands are still shown on step 3")
	}
	if h := m.nodes[0].host; h != "mac-node-2" {
		t.Errorf("the step keys edited the host: %q", h)
	}
	m = send(t, m, tea.KeyPressMsg{Code: tea.KeyPgUp}, tea.KeyPressMsg{Code: tea.KeyPgUp}, tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.stepSel != 0 {
		t.Errorf("pgup past the first step: stepSel = %d", m.stepSel)
	}
	m.stepSel = 99 // past the end shows the last step
	if body := m.Body(100); !strings.Contains(body, "Step 5: Start Colima") || strings.Contains(body, "LaunchDaemon") {
		t.Errorf("the last macOS step should be starting Colima, with no boot setup:\n%s", body)
	}
	long := nodesetup.StepText(nodesetup.Steps(m.setupParams(0))[2], 90, 4)
	if !strings.Contains(long, "more lines: ctrl+s saves them all") {
		t.Errorf("a long step should be cut short:\n%s", long)
	}
}

// The checklist is reachable with Tab and walked with the arrows, on a
// keyboard with no page keys.
func TestChecklistTakesFocus(t *testing.T) {
	m := nodesScreen(t, 2)
	m = send(t, m, typed("mac-node-1")...)
	tab, down, up := key(tea.KeyTab), key(tea.KeyDown), key(tea.KeyUp)
	back := tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}

	m = send(t, m, tab, tab, tab)
	if !m.inList || m.cell != 2 {
		t.Fatalf("third tab: inList=%v cell=%d, want node 1's checklist", m.inList, m.cell)
	}
	if body, hint := m.Body(120), m.Hint(); !strings.Contains(body, "↑↓ to read each step") || !strings.Contains(hint, "[↑↓] step") || strings.Contains(body, "◂") {
		t.Errorf("the list should look focused and no field should:\n%s\n%s", body, hint)
	}
	m = send(t, m, down, down)
	if m.stepSel != 2 || m.cell != 2 || !strings.Contains(m.Body(120), "Step 3:") {
		t.Errorf("arrows should walk the steps: stepSel=%d cell=%d", m.stepSel, m.cell)
	}
	m = send(t, m, up, up, up)
	if m.stepSel != 0 {
		t.Errorf("up past the first step: %d", m.stepSel)
	}
	m = send(t, m, typed("zzz")...)
	if m.nodes[0].host != "mac-node-1" {
		t.Errorf("typing in the list edited the host: %q", m.nodes[0].host)
	}
	m = send(t, m, key(tea.KeyEscape))
	if m.inList || m.phase != phaseNodes || m.cell != 2 {
		t.Errorf("esc should return to the field: inList=%v phase=%v cell=%d", m.inList, m.phase, m.cell)
	}
	// Back and forward around the lists.
	m = send(t, m, tab, tab)
	if m.inList || m.cell != 3 {
		t.Fatalf("tab out of node 1's list: inList=%v cell=%d", m.inList, m.cell)
	}
	m = send(t, m, back)
	if !m.inList || m.cell != 2 {
		t.Errorf("shift+tab from node 2's host: inList=%v cell=%d", m.inList, m.cell)
	}
	m = send(t, m, back)
	if m.inList || m.cell != 2 {
		t.Errorf("shift+tab out of the list: inList=%v cell=%d", m.inList, m.cell)
	}
	m.cell, m.inList = 5, true
	m = send(t, m, tab)
	if m.inList || m.cell != 0 {
		t.Errorf("tab from the last list should wrap: inList=%v cell=%d", m.inList, m.cell)
	}
}

// With a failed check, the arrows walk the fixing steps.
func TestReadyScreenArrowsWalkSteps(t *testing.T) {
	m := readyScreen(t, 1)
	m.nodes[0].checks = []install.Check{{Name: "Docker daemon", Status: install.Fail}}
	if !strings.Contains(m.Hint(), "[↑↓] step") {
		t.Fatalf("hint = %q", m.Hint())
	}
	before := m.Body(100)
	m = send(t, m, key(tea.KeyUp))
	if m.stepSel < 0 || m.Body(100) == before {
		t.Errorf("up didn't move to another step: %d", m.stepSel)
	}
}

func TestSaveChecklists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := nodesScreen(t, 2)
	m = send(t, m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if m.err == "" || m.note != "" {
		t.Errorf("without a host: err=%q note=%q, want an error and no note", m.err, m.note)
	}
	m.err = ""
	m.nodes[0].host, m.nodes[1].host = "Mac-Node-1", "mac-node-2"
	m = send(t, m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	for _, name := range []string{"node-setup-mac-node-1-macos.md", "node-setup-mac-node-2-macos.md"} {
		b, err := os.ReadFile(filepath.Join(home, ".garage-installer", name))
		if err != nil {
			t.Fatalf("%v (err=%q note=%q)", err, m.err, m.note)
		}
		if !strings.Contains(strings.ToLower(string(b)), strings.TrimSuffix(strings.TrimPrefix(name, "node-setup-"), "-macos.md")) {
			t.Errorf("%s doesn't mention its host", name)
		}
	}
}

func TestConnectValidation(t *testing.T) {
	m := nodesScreen(t, 2)
	m = send(t, m, key(tea.KeyEnter))
	if m.phase != phaseNodes || !strings.Contains(m.err, "node 1") {
		t.Errorf("blank host: phase=%v err=%q", m.phase, m.err)
	}
	m.nodes[0].host, m.nodes[1].host = "mac-node-1", " mac-node-1 "
	m = send(t, m, key(tea.KeyEnter))
	if m.phase != phaseNodes || !strings.Contains(m.err, "same host") {
		t.Errorf("the same host twice: phase=%v err=%q", m.phase, m.err)
	}
	m.nodes[1].host = "mac-node-2"
	next, cmd := m.Update(key(tea.KeyEnter))
	m = next.(Model)
	if m.phase != phaseReady || cmd == nil || m.nodes[0].status != nsConnecting || m.nodes[1].status != nsConnecting {
		t.Errorf("valid rows: phase=%v statuses=%v/%v cmd=%v", m.phase, m.nodes[0].status, m.nodes[1].status, cmd != nil)
	}
	m.closeNodes(0)
}

// Only checks that a setup step verifies are shown early; the rest wait for
// the settings they depend on.
func TestReadinessChecksFilter(t *testing.T) {
	all := []install.Check{
		{Name: "Platform"}, {Name: "Service user"}, {Name: "Docker CLI"}, {Name: "Docker daemon"},
		{Name: "Docker Compose"}, {Name: "Garage image"}, {Name: "Existing container"}, {Name: "Ports"},
		{Name: "Disk space"}, {Name: "Workdir"}, {Name: "Restart after reboot"},
	}
	var got []string
	for _, c := range readinessChecks(all) {
		got = append(got, c.Name)
	}
	const want = "Platform,Service user,Docker CLI,Docker daemon,Docker Compose,Workdir,Restart after reboot"
	if strings.Join(got, ",") != want {
		t.Errorf("readinessChecks = %v, want %s", got, want)
	}
}

func readyScreen(t *testing.T, n int) Model {
	t.Helper()
	m := nodesScreen(t, n)
	m.phase, m.stepSel = phaseReady, -1
	for i := range m.nodes {
		m.nodes[i].host = []string{"mac-node-1", "mac-node-2", "mac-node-3"}[i]
		m.nodes[i].status = nsDone
		m.nodes[i].facts = &install.Facts{Platform: install.Platform{OS: "darwin", Arch: "arm64"}}
		m.nodes[i].checks = []install.Check{{Name: "Service user", Status: install.Pass, Detail: "garage (uid 502)"}}
	}
	return m
}

// A failed check points at the step that fixes it, in the node's real OS,
// and shows that step's exact commands for that node.
func TestReadyScreenShowsTheFixingCommands(t *testing.T) {
	m := readyScreen(t, 2)
	m.nodes[1].checks = append(m.nodes[1].checks, install.Check{Name: "Docker daemon", Status: install.Fail, Detail: "no daemon"})
	body := m.Body(100)
	for _, want := range []string{"Node 1  garage@mac-node-1", "Node 2  garage@mac-node-2", "→ step 5: Start Colima as the service user",
		"Step 5: Start Colima as the service user", "ssh garage@mac-node-2", "export PATH=/opt/homebrew/bin", "colima start --cpu 2 --memory 2 --disk 20", "for node 2"} {
		if !strings.Contains(body, want) {
			t.Errorf("readiness screen lacks %q:\n%s", want, body)
		}
	}
	m = send(t, m, key(tea.KeyEnter))
	if m.phase != phaseReady || m.err == "" {
		t.Errorf("enter with a failed check: phase=%v err=%q", m.phase, m.err)
	}
	// pgup shows the step before the one that fixes it.
	m = send(t, m, tea.KeyPressMsg{Code: tea.KeyPgUp})
	if body := m.Body(100); !strings.Contains(body, "Step 4: Install Colima") {
		t.Errorf("pgup should move to step 4:\n%s", body)
	}
}

func TestReadyScreenWhenLoginFails(t *testing.T) {
	m := readyScreen(t, 1)
	m.nodes[0].status, m.nodes[0].err, m.nodes[0].checks, m.nodes[0].facts = nsFailed, "ssh: handshake failed: unable to authenticate", nil, nil
	body := m.Body(100)
	for _, want := range []string{"can't log in", "unable to authenticate", "steps 1–3", "Step 1: Create the service user", "sudo sysadminctl -addUser garage"} {
		if !strings.Contains(body, want) {
			t.Errorf("login-failure screen lacks %q:\n%s", want, body)
		}
	}
}

// One or two nodes continue to Settings; three stop with a note until the
// installer builds that.
func TestReadyContinuesForOneOrTwoNodes(t *testing.T) {
	for n := 1; n <= 2; n++ {
		m := readyScreen(t, n)
		m = send(t, m, key(tea.KeyEnter))
		if m.phase != phaseSettings {
			t.Errorf("%d node(s): phase=%v err=%q, want settings", n, m.phase, m.err)
		}
	}
	m := readyScreen(t, 3)
	if body := m.Body(100); !strings.Contains(body, "All 3 nodes are ready.") || !strings.Contains(body, "isn't built yet") {
		t.Errorf("three nodes ready:\n%s", body)
	}
	m = send(t, m, key(tea.KeyEnter))
	if m.phase != phaseReady || !strings.Contains(m.err, "isn't built yet") {
		t.Errorf("three nodes: phase=%v err=%q, want to stay", m.phase, m.err)
	}
}

// Pre-install checks wait for every node, show each, and confirm lists both.
func TestTwoNodePreflightAndConfirm(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := readyScreen(t, 2)
	m = send(t, m, key(tea.KeyEnter)) // settings
	next, cmd := m.Update(key(tea.KeyEnter))
	m = next.(Model)
	if m.phase != phasePreflight || cmd == nil || len(m.checks) != 2 {
		t.Fatalf("phase=%v checks=%d err=%q", m.phase, len(m.checks), m.err)
	}
	facts := &install.Facts{Platform: install.Platform{OS: "darwin", Arch: "arm64"}, Workdir: "/Users/garage/garage"}
	feed := func(i int, st install.Status) {
		next, _ := m.Update(preflightMsg{idx: i, facts: facts, checks: []install.Check{{Name: "Docker daemon", Status: st}}})
		m = next.(Model)
	}
	feed(0, install.Pass)
	if m.busy == "" || m.preflightDone() {
		t.Error("one node's checks must not count as both")
	}
	m = send(t, m, key(tea.KeyEnter)) // ignored while busy
	if m.phase != phasePreflight {
		t.Fatalf("continued before node 2 was checked: %v", m.phase)
	}
	feed(1, install.Fail)
	m = send(t, m, key(tea.KeyEnter))
	if m.phase != phasePreflight || m.err == "" {
		t.Errorf("a failed check on node 2 must block: phase=%v err=%q", m.phase, m.err)
	}
	feed(1, install.Pass)
	m.err = ""
	if body := m.Body(120); !strings.Contains(body, "Node 1  mac-node-1") || !strings.Contains(body, "Node 2  mac-node-2") {
		t.Errorf("checks aren't shown per node:\n%s", body)
	}
	m = send(t, m, key(tea.KeyEnter))
	body := m.Body(140)
	for _, want := range []string{"2 nodes, replication factor 2", "garage@mac-node-1", "garage@mac-node-2", "reads work and writes stop", "per node"} {
		if !strings.Contains(body, want) {
			t.Errorf("confirmation lacks %q:\n%s", want, body)
		}
	}
}

func TestBackNavigation(t *testing.T) {
	m := readyScreen(t, 1)
	m = send(t, m, key(tea.KeyEscape))
	if m.phase != phaseNodes {
		t.Errorf("esc from readiness: %v, want the nodes screen", m.phase)
	}
	m = send(t, m, key(tea.KeyEscape))
	if m.phase != phaseType {
		t.Errorf("esc from the nodes screen: %v, want the type screen", m.phase)
	}
}

// The uninstall confirmation names every node, and says which can't be reached.
func TestUninstallConfirmNamesBothNodes(t *testing.T) {
	cfg := &config.GarageClusterFile{ClusterName: "lab", Nodes: []config.Node{{Host: "mac-node-1"}, {Host: "mac-node-2"}}}
	m := NewUninstall(cfg, []install.UninstallNode{{Node: cfg.Nodes[0]}, {Node: cfg.Nodes[1], Err: errors.New("down")}})
	body := m.Body(100)
	for _, want := range []string{"mac-node-1 and mac-node-2", "mac-node-2 can't be reached"} {
		if !strings.Contains(body, want) {
			t.Errorf("confirmation lacks %q:\n%s", want, body)
		}
	}
}

func TestHTTPSSetting(t *testing.T) {
	m := New()
	m.phase = phaseSettings
	m.nodes = []nodeState{{}}
	m.settingsFields = defaultSettings("mac-node-1", "v2.6.0", "")
	m.focus = len(m.settingsFields) - 1
	if m.settings().TLS {
		t.Fatal("HTTPS is on by default")
	}
	nm, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if !nm.(Model).settings().TLS {
		t.Error("space didn't turn HTTPS on")
	}
}
