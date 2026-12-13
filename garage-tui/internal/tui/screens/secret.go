package screens

import (
	"fmt"
	"strings"

	"garage-tui/internal/tui/style"
)

// SecretReveal is the one-shot display for a newly-created key's secret.
// docs/plans/PHASE_2_GARAGE_INSTALLER.md §3 point 4: this is the only place a secret
// is ever shown, it's shown exactly once, and nothing about it — not the
// secret, not even a truncated form — goes into the rolling event log or
// anywhere else that might persist or scroll it out of easy view before
// the user has copied it.
type SecretReveal struct {
	KeyName         string
	AccessKeyID     string
	SecretAccessKey string
}

// View renders the reveal screen. Dismissal (any key) is handled by the
// caller, same as ConfirmDialog — this type only renders.
func (s SecretReveal) View(width int) string {
	var b strings.Builder
	b.WriteString(style.Title.Render("KEY CREATED — copy this now, it will not be shown again"))
	b.WriteString("\n\n")
	b.WriteString(style.Dim.Render("name:   "))
	b.WriteString(s.KeyName)
	b.WriteString("\n")
	b.WriteString(style.Dim.Render("key id: "))
	b.WriteString(s.AccessKeyID)
	b.WriteString("\n")
	b.WriteString(style.Dim.Render("secret: "))
	b.WriteString(style.Err.Render(s.SecretAccessKey))
	b.WriteString("\n\n")
	b.WriteString(style.Dim.Render(fmt.Sprintf("[any key] dismiss — %s is not stored anywhere by this tool after you dismiss this screen", s.AccessKeyID)))

	return style.Panel.Width(width - 4).Render(b.String())
}
