package maintain

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/config"
	"garage-tui/internal/install"
	"garage-tui/internal/tui/nav"
)

func press(m Model, keys ...string) (Model, tea.Cmd) {
	var cmd tea.Cmd
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg.Code = tea.KeyEnter
		case "esc":
			msg.Code = tea.KeyEscape
		case "down":
			msg.Code = tea.KeyDown
		case "space":
			msg.Code, msg.Text = tea.KeySpace, " "
		default:
			msg.Code, msg.Text = []rune(k)[0], k
		}
		m, cmd = m.Update(msg)
	}
	return m, cmd
}

func typing(s string) (out []string) {
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
}

// pump delivers a run's messages until it asks for input or ends.
func pump(t *testing.T, m Model, cmd tea.Cmd) (Model, tea.Msg) {
	t.Helper()
	for cmd != nil {
		msg := cmd()
		var next tea.Cmd
		m, next = m.Update(msg)
		switch msg.(type) {
		case askMsg:
			return m, msg
		case doneMsg:
			return m, next()
		}
		cmd = next
	}
	t.Fatal("the run went quiet")
	return m, nil
}

func nodes(n int) *config.GarageClusterFile {
	c := &config.GarageClusterFile{ClusterName: "lab"}
	for i := range n {
		c.Nodes = append(c.Nodes, config.Node{Host: fmt.Sprintf("mac-node-%d", i+1)})
	}
	return c
}

func labels(m Model) string {
	var l []string
	for _, a := range m.actions() {
		l = append(l, a.label)
	}
	return strings.Join(l, "|")
}

// What is offered follows the cluster and any unfinished run.
func TestActionsOffered(t *testing.T) {
	for name, c := range map[string]struct {
		t    Target
		want string
	}{
		"nothing":    {Target{}, ""},
		"one node":   {Target{Cluster: "lab", Cfg: nodes(1)}, "Upgrade Garage|Add a node (1 → 2)|Enable HTTPS"},
		"two":        {Target{Cluster: "lab", Cfg: nodes(2), Legacy: true}, "Upgrade Garage|Add a node (2 → 3)|Enable HTTPS|Adopt the Deno wizard cluster"},
		"three":      {Target{Cluster: "lab", Cfg: nodes(3)}, "Upgrade Garage|Enable HTTPS"},
		"with https": {Target{Cluster: "lab", Cfg: secured()}, "Upgrade Garage|Renew HTTPS certificates|Turn HTTPS off"},
		"upgrading":  {Target{Cluster: "lab", Cfg: nodes(2), Unfinished: "upgrade"}, "Resume the upgrade|Roll back the upgrade"},
		"adding":     {Target{Cluster: "lab", Cfg: nodes(2), Unfinished: "add-node"}, "Resume adding the node|Roll back adding the node"},
	} {
		if got := labels(New(Ops{}).SetTarget(c.t)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// The screen runs the command line's operation: same options, its plan on
// screen, and nothing confirmed until the name is typed.
func TestAddNodeThroughTheScreen(t *testing.T) {
	var got install.AddNodeOptions
	var answered string
	ops := Ops{AddNode: func(_ context.Context, o install.AddNodeOptions, in io.Reader, out io.Writer) error {
		got = o
		fmt.Fprintln(out, "What will change (cluster lab):")
		fmt.Fprint(out, "Type the cluster name (lab) to proceed: ")
		b := make([]byte, 64)
		n, _ := in.Read(b)
		answered = strings.TrimSpace(string(b[:n]))
		if answered != o.Cluster {
			return errors.New("not confirmed; nothing was changed")
		}
		fmt.Fprintln(out, "\n  [1/1] Done")
		return nil
	}}
	m := New(ops).SetTarget(Target{Cluster: "lab", Cfg: nodes(2)})
	m, _ = press(m, "down", "enter")
	m, cmd := press(m, "enter", "enter", "enter", "enter")
	if m.Running() || cmd != nil || !strings.Contains(m.Body(80), "host is needed") {
		t.Fatal("started without a host")
	}
	m, _ = press(New(ops).SetTarget(Target{Cluster: "lab", Cfg: nodes(2)}), "down", "enter")
	m, _ = press(m, typing("linux-node")...)
	m, cmd = press(m, "enter", "enter", "enter", "enter")
	m, _ = pump(t, m, cmd)
	if got != (install.AddNodeOptions{Cluster: "lab", Host: "linux-node"}) {
		t.Errorf("options = %+v", got)
	}
	if !m.Running() || !strings.Contains(m.Body(80), "What will change") {
		t.Fatalf("no plan on screen:\n%s", m.Body(80))
	}
	m, _ = press(m, typing("lab")...)
	m, _ = press(m, "enter")
	m, last := pump(t, m, m.run.next())
	if answered != "lab" || m.Running() || !strings.Contains(m.Body(80), "finished") {
		t.Errorf("answered %q; screen:\n%s", answered, m.Body(80))
	}
	if last != (nav.ChangedMsg{Cluster: "lab"}) {
		t.Errorf("the shell wasn't told to reload: %#v", last)
	}
}

// Escaping at the confirmation is a refusal, as an empty line is at a prompt.
func TestEscAtConfirmationRefuses(t *testing.T) {
	var answered = "unset"
	ops := Ops{Upgrade: func(_ context.Context, o install.UpgradeOptions, in io.Reader, out io.Writer) error {
		if !o.OneNode || o.Confirm != "" {
			return fmt.Errorf("options %+v", o)
		}
		b := make([]byte, 64)
		n, _ := in.Read(b)
		answered = strings.TrimSpace(string(b[:n]))
		return errors.New("not confirmed; nothing was changed")
	}}
	m := New(ops).SetTarget(Target{Cluster: "lab", Cfg: nodes(2)})
	m, cmd := press(m, "enter", "enter", "space", "enter")
	m, msg := pump(t, m, cmd)
	if _, ok := msg.(askMsg); !ok {
		t.Fatalf("no question:\n%s", m.Body(80))
	}
	m, _ = press(m, "l", "a", "esc")
	t.Setenv("HOME", t.TempDir())
	m, _ = pump(t, m, m.run.next())
	if answered != "" || !strings.Contains(m.Body(80), "not confirmed") {
		t.Errorf("answered %q:\n%s", answered, m.Body(80))
	}
	if strings.Contains(m.Body(80), "part-done") {
		t.Error("offered to resume a run that changed nothing")
	}
}

// Interrupting takes two presses; the menu key leaves it running.
func TestInterruptAndLeave(t *testing.T) {
	ops := Ops{Upgrade: func(ctx context.Context, _ install.UpgradeOptions, _ io.Reader, _ io.Writer) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	// A resume asks nothing before it starts.
	m, cmd := press(New(ops).SetTarget(Target{Cluster: "lab", Cfg: nodes(2), Unfinished: "upgrade"}), "enter", "enter")
	m, back := press(m, "m")
	if back == nil || back() != (nav.BackMsg{}) || !m.Running() {
		t.Fatal("m should go to the menu and leave it running")
	}
	if kept := m.SetTarget(Target{}); !kept.Running() {
		t.Error("reopening the section dropped the run")
	}
	m, _ = press(m, "esc")
	if !strings.Contains(m.Body(80), "esc again") {
		t.Fatal("interrupted on one press")
	}
	m, _ = press(m, "esc")
	m, _ = pump(t, m, cmd)
	if m.Running() || !strings.Contains(m.Body(80), "context canceled") {
		t.Errorf("still running:\n%s", m.Body(80))
	}
}

func secured() *config.GarageClusterFile {
	c := nodes(3)
	c.TLS = &config.TLS{Port: 3443}
	return c
}

// HTTPS chosen at install starts without asking a second time.
func TestEnableHTTPSAfterInstall(t *testing.T) {
	var got install.TLSOptions
	ops := Ops{TLS: func(_ context.Context, o install.TLSOptions, _ io.Reader, _ io.Writer) error {
		got = o
		return nil
	}}
	m, cmd := New(ops).EnableHTTPS(Target{Cluster: "lab", Cfg: nodes(2)})
	m, _ = pump(t, m, cmd)
	if got.Cluster != "lab" || got.Confirm != "lab" || got.Disable || m.Running() {
		t.Errorf("options = %+v", got)
	}
}
