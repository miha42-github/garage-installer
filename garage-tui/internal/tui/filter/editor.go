package filter

import (
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

// Editor is a one-line text editor for the filter (htop 3.5 gave its
// search/filter a proper line editor; so do we): cursor movement,
// word delete, kill to start/end.
type Editor struct {
	text []rune
	pos  int
}

// NewEditor starts editing s with the cursor at the end.
func NewEditor(s string) Editor { r := []rune(s); return Editor{text: r, pos: len(r)} }

// Value is the current text.
func (e Editor) Value() string { return string(e.text) }

// Result of a key press.
type Result int

const (
	Editing Result = iota
	Submitted
	Cancelled
)

// HandleKey applies one key press.
func (e *Editor) HandleKey(k tea.KeyPressMsg) Result {
	switch k.String() {
	case "enter":
		return Submitted
	case "esc":
		return Cancelled
	case "left", "ctrl+b":
		e.pos = max(0, e.pos-1)
	case "right", "ctrl+f":
		e.pos = min(len(e.text), e.pos+1)
	case "home", "ctrl+a":
		e.pos = 0
	case "end", "ctrl+e":
		e.pos = len(e.text)
	case "backspace", "ctrl+h":
		if e.pos > 0 {
			e.text = append(e.text[:e.pos-1], e.text[e.pos:]...)
			e.pos--
		}
	case "delete", "ctrl+d":
		if e.pos < len(e.text) {
			e.text = append(e.text[:e.pos], e.text[e.pos+1:]...)
		}
	case "ctrl+u":
		e.text, e.pos = append([]rune{}, e.text[e.pos:]...), 0
	case "ctrl+k":
		e.text = e.text[:e.pos]
	case "ctrl+w", "alt+backspace":
		start := e.pos
		for start > 0 && unicode.IsSpace(e.text[start-1]) {
			start--
		}
		for start > 0 && !unicode.IsSpace(e.text[start-1]) {
			start--
		}
		e.text = append(e.text[:start], e.text[e.pos:]...)
		e.pos = start
	case "alt+left", "alt+b":
		for e.pos > 0 && unicode.IsSpace(e.text[e.pos-1]) {
			e.pos--
		}
		for e.pos > 0 && !unicode.IsSpace(e.text[e.pos-1]) {
			e.pos--
		}
	case "alt+right", "alt+f":
		for e.pos < len(e.text) && unicode.IsSpace(e.text[e.pos]) {
			e.pos++
		}
		for e.pos < len(e.text) && !unicode.IsSpace(e.text[e.pos]) {
			e.pos++
		}
	default:
		if k.Text != "" {
			ins := []rune(k.Text)
			e.text = append(e.text[:e.pos], append(ins, e.text[e.pos:]...)...)
			e.pos += len(ins)
		}
	}
	return Editing
}

// View renders the text with the cursor as a reversed cell.
func (e Editor) View(cursor func(string) string) string {
	var b strings.Builder
	b.WriteString(string(e.text[:e.pos]))
	at := " "
	if e.pos < len(e.text) {
		at = string(e.text[e.pos])
	}
	b.WriteString(cursor(at))
	if e.pos < len(e.text) {
		b.WriteString(string(e.text[e.pos+1:]))
	}
	return b.String()
}
