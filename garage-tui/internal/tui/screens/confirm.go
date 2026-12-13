package screens

import (
	"fmt"
	"strings"

	"garage-tui/internal/tui/style"
)

// ConfirmMode distinguishes the two shapes of confirmation
// docs/plans/PHASE_2_GARAGE_INSTALLER.md §3 requires: free-text entry for creating
// something, and type-the-exact-name for deleting something. They share
// a text-input mechanism but have different submit rules — ModeCreate
// accepts any non-empty input, ModeDelete only accepts input that
// exactly matches Target.
type ConfirmMode int

const (
	ConfirmModeCreate ConfirmMode = iota
	ConfirmModeDelete
)

// ConfirmDialog is a modal confirm/input dialog. It's plain data with a
// key-handling method, not a tea.Model — matches this codebase's existing
// pattern of screens being render functions of state (Phase 1's
// overview/nodes/buckets/keys), and keeps it trivially unit-testable
// without a running tea.Program.
type ConfirmDialog struct {
	Title  string
	Prompt string
	Mode   ConfirmMode
	Target string // ModeDelete only: the exact string that must be typed
	Input  string
	Err    string
}

// NewCreateDialog builds a free-text confirm dialog (Enter submits any
// non-empty input).
func NewCreateDialog(title, prompt string) ConfirmDialog {
	return ConfirmDialog{Title: title, Prompt: prompt, Mode: ConfirmModeCreate}
}

// NewDeleteDialog builds a type-to-confirm dialog: Enter only submits
// when Input exactly equals target. target is typically a bucket alias or
// key name — the thing a human recognizes, not an opaque internal ID.
func NewDeleteDialog(title, prompt, target string) ConfirmDialog {
	return ConfirmDialog{Title: title, Prompt: prompt, Mode: ConfirmModeDelete, Target: target}
}

// KeyResult is what HandleKey reports happened.
type KeyResult int

const (
	KeyResultNone      KeyResult = iota
	KeyResultSubmitted           // Enter pressed with valid input — Value() has what was typed
	KeyResultCancelled           // Esc pressed
)

// HandleKey processes one key. text/code mirror the fields Bubble Tea's
// tea.Key carries — this package deliberately doesn't import
// charm.land/bubbletea/v2 itself (screens has stayed a Bubble-Tea-free,
// plain-string-rendering package since Phase 1; update.go translates
// tea.KeyPressMsg into these primitive calls).
func (d *ConfirmDialog) HandleKey(text string, isEnter, isEscape, isBackspace bool) KeyResult {
	d.Err = ""

	switch {
	case isEscape:
		return KeyResultCancelled
	case isEnter:
		if d.Mode == ConfirmModeDelete {
			if d.Input != d.Target {
				d.Err = "doesn't match — type the exact name to confirm"
				return KeyResultNone
			}
			return KeyResultSubmitted
		}
		if strings.TrimSpace(d.Input) == "" {
			d.Err = "name must not be empty"
			return KeyResultNone
		}
		return KeyResultSubmitted
	case isBackspace:
		if len(d.Input) > 0 {
			d.Input = d.Input[:len(d.Input)-1]
		}
		return KeyResultNone
	case text != "":
		d.Input += text
		return KeyResultNone
	}
	return KeyResultNone
}

// Value is what was typed — the name to create, for ModeCreate.
func (d ConfirmDialog) Value() string {
	return d.Input
}

// View renders the dialog centered in a fixed-width panel.
func (d ConfirmDialog) View(width int) string {
	var b strings.Builder
	b.WriteString(style.Title.Render(d.Title))
	b.WriteString("\n\n")
	b.WriteString(style.Dim.Render(d.Prompt))
	b.WriteString("\n\n")
	b.WriteString(fmt.Sprintf("  %s_", d.Input))
	if d.Err != "" {
		b.WriteString("\n\n")
		b.WriteString(style.Err.Render(d.Err))
	}
	b.WriteString("\n\n")
	if d.Mode == ConfirmModeDelete {
		b.WriteString(style.Dim.Render(fmt.Sprintf("[Enter] confirm (must match %q exactly)  [Esc] cancel", d.Target)))
	} else {
		b.WriteString(style.Dim.Render("[Enter] confirm  [Esc] cancel"))
	}

	return style.Panel.Width(width - 4).Render(b.String())
}
