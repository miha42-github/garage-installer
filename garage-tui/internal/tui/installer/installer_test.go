package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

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

func TestFirstScreenShowsTheChecklistForTheChosenOS(t *testing.T) {
	m := New()
	m = send(t, m, typed("mac-node-2")...)
	m.nodeOS = nodesetup.MacOS
	body := m.Body(100)
	for _, want := range []string{"macOS (Colima)", "Create the service user", "Install Colima", "Start Colima as the service user", "ctrl+s"} {
		if !strings.Contains(body, want) {
			t.Errorf("macOS first screen lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "adduser") || strings.Contains(body, "<your-key>") {
		t.Error("the first screen still has the old Ubuntu text or a key placeholder")
	}

	// Tab twice to the OS row, then the arrow keys flip it.
	m = send(t, m, key(tea.KeyTab), key(tea.KeyTab))
	if m.focus != 2 {
		t.Fatalf("focus = %d, want the OS row (2)", m.focus)
	}
	m = send(t, m, key(tea.KeyRight))
	if m.nodeOS != nodesetup.Ubuntu {
		t.Errorf("right arrow on the OS row left it at %q", m.nodeOS)
	}
	if body := m.Body(100); !strings.Contains(body, "Ubuntu (Docker)") || strings.Contains(body, "Install Colima") {
		t.Errorf("Ubuntu checklist expected after the toggle:\n%s", body)
	}
	// Typing on the OS row must not edit the host.
	m = send(t, m, typed("zzz")...)
	if got := m.userFields[0].value; got != "mac-node-2" {
		t.Errorf("typing on the OS row changed the host to %q", got)
	}
}

func TestSaveChecklist(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := New()

	// No host yet: say why nothing was saved.
	m = send(t, m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if m.err == "" || m.note != "" {
		t.Errorf("without a host: err=%q note=%q, want an error and no note", m.err, m.note)
	}

	m.err = ""
	m = send(t, m, typed("Mac-Node-2")...)
	m.nodeOS = nodesetup.MacOS
	m = send(t, m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	want := filepath.Join(home, ".garage-installer", "node-setup-mac-node-2-macos.md")
	if m.err != "" || !strings.Contains(m.note, want) {
		t.Fatalf("err=%q note=%q, want it saved to %s", m.err, m.note, want)
	}
	b, err := os.ReadFile(want)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "mac-node-2") && !strings.Contains(string(b), "Mac-Node-2") {
		t.Error("the saved checklist doesn't mention the host")
	}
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

// A failed check points at the checklist step that fixes it, for the node's
// real OS (here macOS), not the one guessed on the first screen.
func TestReadyScreenPointsAtTheFixingStep(t *testing.T) {
	m := New()
	m.nodeOS = nodesetup.Ubuntu
	m.phase = phaseReady
	m.facts = &install.Facts{Platform: install.Platform{OS: "darwin", Arch: "arm64"}}
	m.checks = []install.Check{
		{Name: "Service user", Status: install.Pass, Detail: "garage (uid 502)"},
		{Name: "Docker daemon", Status: install.Fail, Detail: "no daemon", Fix: "start Colima"},
	}
	body := m.Body(100)
	if !strings.Contains(body, "step 5: Start Colima as the service user") {
		t.Errorf("expected a pointer to the macOS step that starts Colima:\n%s", body)
	}
	if !strings.Contains(body, "Do the steps above") {
		t.Errorf("expected guidance on what to do next:\n%s", body)
	}

	// Enter is refused while a check fails; it moves on once none does.
	m = send(t, m, key(tea.KeyEnter))
	if m.phase != phaseReady || m.err == "" {
		t.Errorf("enter with a failed check: phase=%v err=%q", m.phase, m.err)
	}
	m.checks[1].Status = install.Pass
	m = send(t, m, key(tea.KeyEnter))
	if m.phase != phaseType {
		t.Errorf("enter with every check passing: phase=%v, want the deployment type screen", m.phase)
	}
}

func TestTypeScreenUsesTheAvailabilityWording(t *testing.T) {
	m := New()
	m.phase = phaseType
	body := m.Body(100)
	for _, old := range []string{"Development only", "failed disk loses data", "survives one node going down"} {
		if strings.Contains(body, old) {
			t.Errorf("the deployment type screen still says %q", old)
		}
	}
	for _, want := range []string{"Reads and writes stop while the node is down", "reads continue and writes stop", "reads and writes both continue"} {
		if !strings.Contains(body, want) {
			t.Errorf("the deployment type screen lacks %q:\n%s", want, body)
		}
	}
}
