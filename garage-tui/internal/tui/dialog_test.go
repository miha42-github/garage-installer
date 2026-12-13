package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"garage-tui/internal/poller"
	"garage-tui/internal/tui/screens"
)

// keyPress builds a tea.KeyPressMsg for a single printable character.
func keyPress(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Text: string(r), Code: r}
}

func enterKey() tea.KeyPressMsg     { return tea.KeyPressMsg{Code: tea.KeyEnter} }
func escapeKey() tea.KeyPressMsg    { return tea.KeyPressMsg{Code: tea.KeyEscape} }
func backspaceKey() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeyBackspace} }

func typeString(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m = drive(t, m, keyPress(r))
	}
	return m
}

func TestDialog_CreateMode_TypingAndSubmit(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120

	var confirmedWith string
	m.openConfirm(screens.NewCreateDialog("Create bucket", "Enter a name:"), func(value string) tea.Cmd {
		confirmedWith = value
		return nil
	})

	if m.dialog != dialogConfirm {
		t.Fatal("dialog did not open")
	}

	m = typeString(t, m, "my-new-bucket")
	if m.confirm.Input != "my-new-bucket" {
		t.Fatalf("confirm.Input = %q, want my-new-bucket", m.confirm.Input)
	}

	m = drive(t, m, enterKey())

	if m.dialog != dialogNone {
		t.Error("dialog still open after a valid submit")
	}
	if confirmedWith != "my-new-bucket" {
		t.Errorf("onConfirmed called with %q, want my-new-bucket", confirmedWith)
	}
}

func TestDialog_CreateMode_EmptyInputRejected(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120

	called := false
	m.openConfirm(screens.NewCreateDialog("Create bucket", "Enter a name:"), func(value string) tea.Cmd {
		called = true
		return nil
	})

	m = drive(t, m, enterKey())

	if m.dialog != dialogConfirm {
		t.Error("dialog closed after empty submit, want it to stay open with a validation error")
	}
	if called {
		t.Error("onConfirmed was called with empty input — must never fire on invalid input")
	}
	if !strings.Contains(m.confirm.Err, "empty") {
		t.Errorf("confirm.Err = %q, want a message about the empty name", m.confirm.Err)
	}
}

func TestDialog_DeleteMode_RequiresExactMatch(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120

	called := false
	m.openConfirm(screens.NewDeleteDialog("Delete bucket", "Type the alias to confirm:", "vault-data"), func(value string) tea.Cmd {
		called = true
		return nil
	})

	// Wrong text — must not submit, exactly the "single stray keypress
	// must not delete a bucket" property docs/plans/PHASE_2_GARAGE_INSTALLER.md §3
	// point 2 requires.
	m = typeString(t, m, "vault-dat")
	m = drive(t, m, enterKey())
	if called {
		t.Fatal("onConfirmed fired with non-matching input")
	}
	if m.dialog != dialogConfirm {
		t.Fatal("dialog closed after a non-matching submit attempt, want it to stay open")
	}
	if !strings.Contains(m.confirm.Err, "match") {
		t.Errorf("confirm.Err = %q, want a message about not matching", m.confirm.Err)
	}

	// Finish typing the correct value.
	m = typeString(t, m, "a")
	if m.confirm.Input != "vault-data" {
		t.Fatalf("confirm.Input = %q, want vault-data", m.confirm.Input)
	}
	m = drive(t, m, enterKey())

	if !called {
		t.Error("onConfirmed did not fire with exactly-matching input")
	}
	if m.dialog != dialogNone {
		t.Error("dialog still open after a valid delete confirmation")
	}
}

func TestDialog_Backspace(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120
	m.openConfirm(screens.NewCreateDialog("Create", "name:"), func(string) tea.Cmd { return nil })

	m = typeString(t, m, "abc")
	m = drive(t, m, backspaceKey())
	if m.confirm.Input != "ab" {
		t.Errorf("confirm.Input = %q, want ab", m.confirm.Input)
	}
}

func TestDialog_EscapeCancelsWithoutCallingOnConfirmed(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120

	called := false
	m.openConfirm(screens.NewCreateDialog("Create", "name:"), func(string) tea.Cmd {
		called = true
		return nil
	})

	m = typeString(t, m, "partial-input")
	m = drive(t, m, escapeKey())

	if m.dialog != dialogNone {
		t.Error("dialog still open after Esc")
	}
	if called {
		t.Error("onConfirmed fired on cancel — must never fire on Esc")
	}
}

func TestDialog_CapturesKeysNormalTabSwitchingCannotLeakThrough(t *testing.T) {
	// The exact scenario the capture-first design in update.go exists
	// for: typing a bucket name that happens to contain digits/letters
	// that are also tab-switch keybindings must type them, not switch
	// tabs or quit.
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120
	m.activeTab = tabOverview
	m.openConfirm(screens.NewCreateDialog("Create bucket", "name:"), func(string) tea.Cmd { return nil })

	m = typeString(t, m, "q2bucket4test")

	if m.activeTab != tabOverview {
		t.Errorf("activeTab changed to %v while a dialog was open, want it to stay tabOverview", m.activeTab)
	}
	if m.quitting {
		t.Error("typing 'q' while a dialog was open triggered quit")
	}
	if m.confirm.Input != "q2bucket4test" {
		t.Errorf("confirm.Input = %q, want the full typed string including digits", m.confirm.Input)
	}
}

func TestDialog_SecretReveal_AnyKeyDismisses(t *testing.T) {
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120
	m.openSecret(screens.SecretReveal{KeyName: "test-key", AccessKeyID: "GKabc", SecretAccessKey: "topsecret123"})

	if m.dialog != dialogSecret {
		t.Fatal("secret dialog did not open")
	}

	content := m.View().Content
	if !strings.Contains(content, "topsecret123") {
		t.Errorf("secret not shown while dialog open:\n%s", content)
	}

	m = drive(t, m, keyPress('x'))

	if m.dialog != dialogNone {
		t.Error("secret dialog still open after a keypress")
	}
}

func TestDialog_SecretNeverAppearsInEventLog(t *testing.T) {
	// docs/plans/PHASE_2_GARAGE_INSTALLER.md §3 point 4: the secret must never end
	// up in the rolling event log, which — unlike the dialog — persists
	// on screen and could scroll past faster than someone reads it.
	m := NewModel(healthyNodes(), 5*time.Second)
	m.width = 120
	m = drive(t, m, snapshotMsg(poller.Fetch(context.Background(), m.nodes)))

	m.openSecret(screens.SecretReveal{KeyName: "test-key", AccessKeyID: "GKabc", SecretAccessKey: "topsecret123"})
	m = drive(t, m, keyPress('x')) // dismiss

	for _, e := range m.events {
		if strings.Contains(e, "topsecret123") {
			t.Fatalf("event log contains the secret: %q", e)
		}
	}
}
