package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	teatest "github.com/charmbracelet/x/exp/teatest/v2"
)

// TestProgram_FullLifecycle runs the real tea.Program (via teatest, not a
// hand-driven Update/View loop like model_test.go) end to end: startup,
// the first real poll tick, cycling every tab, resize, and a clean quit.
// This is the belt-and-suspenders check that main.go's actual wiring
// (tea.NewProgram(model).Run()) behaves, complementing the pure
// Update/View assertions in model_test.go — those catch content/logic
// regressions fast and without any I/O; this one catches "the program
// hangs / panics / never reaches quit" classes of bug that only show up
// when the real Bubble Tea event loop is driving it.
func TestProgram_FullLifecycle(t *testing.T) {
	m := NewModel(healthyNodes(), 50*time.Millisecond) // fast interval — this is a fake in-memory poll, not real SSH
	tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(120, 40))

	teatest.WaitFor(t, tm.Output(), func(out []byte) bool {
		return strings.Contains(string(out), "CLUSTER HEALTH")
	}, teatest.WithDuration(2*time.Second))

	tm.Type("2")
	tm.Type("3")
	tm.Type("4")
	tm.Type("1")
	tm.Send(tea.WindowSizeMsg{Width: 200, Height: 60})

	tm.Type("q")
	tm.WaitFinished(t, teatest.WithFinalTimeout(2*time.Second))
}
