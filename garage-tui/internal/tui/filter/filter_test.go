package filter

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func f(v float64) *float64 { return &v }

var rows = map[string]Row{
	"put": {"endpoint": T("PutObject"), "req": N(Number, f(3)), "p95": N(Duration, f(0.012)), "size": N(Bytes, f(600<<20))},
	"get": {"endpoint": T("GetObject"), "req": N(Number, f(12)), "p95": N(Duration, f(0.004)), "size": N(Bytes, f(1<<20))},
	"del": {"endpoint": T("DeleteObject"), "req": N(Number, f(0)), "p95": N(Duration, nil), "size": N(Bytes, f(0))},
}

var kinds = map[string]Kind{"endpoint": Text, "req": Number, "p95": Duration, "size": Bytes}

func matching(t *testing.T, q string) string {
	t.Helper()
	fl, err := Parse(q)
	if err != nil {
		t.Fatalf("Parse(%q): %v", q, err)
	}
	if err := fl.Validate(kinds); err != nil {
		t.Fatalf("Validate(%q): %v", q, err)
	}
	var got []string
	for _, name := range []string{"del", "get", "put"} {
		if fl.Match(rows[name]) {
			got = append(got, name)
		}
	}
	return strings.Join(got, ",")
}

func TestFilterGrammar(t *testing.T) {
	for q, want := range map[string]string{
		"":                        "del,get,put",
		"object":                  "del,get,put",
		"put":                     "put",
		"endpoint:Put p95:>10ms":  "put", // the M5 acceptance query
		"endpoint:=getobject":     "get",
		"endpoint:=Get":           "",
		"p95:<5ms":                "get", // unknown p95 never matches a comparison
		"!p95:<5ms":               "del,put",
		"req:>=3":                 "get,put",
		"req:3":                   "get,put", // bare number means >=
		"req:=0":                  "del",
		"req:>1k":                 "",
		"size:>500m":              "put",
		"size:1mib":               "get,put",
		"put, get":                "get,put", // comma = OR
		"object !put":             "del,get", // space = AND
		"!endpoint:delete req:<5": "put",
	} {
		if got := matching(t, q); got != want {
			t.Errorf("%q matched %q, want %q", q, got, want)
		}
	}
}

func TestFilterErrors(t *testing.T) {
	for _, q := range []string{"endpoint:", ":x", "req:>"} {
		if _, err := Parse(q); err == nil {
			t.Errorf("Parse(%q) accepted", q)
		}
	}
	for q, want := range map[string]string{
		"nope:1":        `no column "nope"`,
		"p95:>fast":     "can't read",
		"endpoint:>Get": "is text",
	} {
		fl, err := Parse(q)
		if err != nil {
			t.Fatalf("Parse(%q): %v", q, err)
		}
		if err := fl.Validate(kinds); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Validate(%q) = %v, want %q", q, err, want)
		}
	}
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "ctrl+w":
		return tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl}
	case "ctrl+a":
		return tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
}

func TestEditor(t *testing.T) {
	e := NewEditor("")
	for _, k := range []string{"p", "u", "t", " ", "g", "e", "t"} {
		e.HandleKey(key(k))
	}
	if e.Value() != "put get" {
		t.Fatalf("typed %q", e.Value())
	}
	e.HandleKey(key("ctrl+w"))
	if e.Value() != "put " {
		t.Errorf("ctrl+w → %q", e.Value())
	}
	e.HandleKey(key("ctrl+a"))
	e.HandleKey(key("!"))
	e.HandleKey(key("left"))
	e.HandleKey(key("backspace")) // at start: no-op
	if e.Value() != "!put " {
		t.Errorf("edit at start → %q", e.Value())
	}
	if e.HandleKey(key("enter")) != Submitted {
		t.Error("enter didn't submit")
	}
	if got := e.View(func(s string) string { return "[" + s + "]" }); got != "[!]put " {
		t.Errorf("view = %q", got)
	}
}
