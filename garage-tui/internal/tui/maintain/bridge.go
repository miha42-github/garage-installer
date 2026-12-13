package maintain

import (
	"context"
	"io"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/install"
)

// The screens run the same functions as the command line, so the checks, the
// plan, the typed confirmation and the resume and rollback rules are the same
// by construction. A run happens in its own goroutine; its output, its
// request for input and its result arrive as messages, in order.

// Ops are the operations, replaceable in tests.
type Ops struct {
	Upgrade func(context.Context, install.UpgradeOptions, io.Reader, io.Writer) error
	AddNode func(context.Context, install.AddNodeOptions, io.Reader, io.Writer) error
	Adopt   func(context.Context, install.AdoptOptions, io.Writer) error
	TLS     func(context.Context, install.TLSOptions, io.Reader, io.Writer) error
}

// RealOps are what the command line runs.
func RealOps() Ops {
	return Ops{Upgrade: install.RunUpgrade, AddNode: install.RunAddNode, Adopt: install.RunAdopt, TLS: install.RunTLS}
}

type run struct {
	events chan tea.Msg
	input  chan string
	ctx    context.Context
	cancel context.CancelFunc
}

type outputMsg struct {
	run  *run
	text string
}

type askMsg struct{ run *run }

type doneMsg struct {
	run *run
	err error
}

func (r *run) send(m tea.Msg) { r.events <- m }

// Write and Read make the run the operation's terminal.
func (r *run) Write(p []byte) (int, error) {
	r.send(outputMsg{r, string(p)})
	return len(p), nil
}

func (r *run) Read(p []byte) (int, error) {
	r.send(askMsg{r})
	select {
	case line := <-r.input:
		return copy(p, line+"\n"), nil
	case <-r.ctx.Done():
		return 0, io.EOF
	}
}

// start runs op and returns the command that delivers its first message.
func start(op func(context.Context, io.Reader, io.Writer) error) (*run, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	// Generous, so a run isn't held up while its screen isn't being read.
	r := &run{events: make(chan tea.Msg, 4096), input: make(chan string, 1), ctx: ctx, cancel: cancel}
	go func() {
		defer cancel()
		r.send(doneMsg{r, op(ctx, r, r)})
	}()
	return r, r.next()
}

// next waits for the run's next message.
func (r *run) next() tea.Cmd { return func() tea.Msg { return <-r.events } }
