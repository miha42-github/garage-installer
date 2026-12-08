package meters

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestBar(t *testing.T) {
	for _, c := range []struct {
		frac       float64
		text, want string
	}{
		{0.5, "50%", "CPU[|||||  50%]"},
		{0, "0.0%", "CPU[      0.0%]"},
		{0.01, "1%", "CPU[|       1%]"},  // anything above zero shows
		{1.2, "120%", "CPU[||||||120%]"}, // clamped, text wins
		{-1, "ignored", "CPU[         –]"},
		{0.5, "a much too long reading", "CPU[ng reading]"}, // keeps the end
	} {
		got := ansi.Strip(Bar("CPU", c.frac, c.text, 15))
		if lipgloss.Width(got) != 15 || got != c.want {
			t.Errorf("Bar(%v, %q) = %q (w %d), want %q", c.frac, c.text, got, lipgloss.Width(got), c.want)
		}
	}
	if got := Bar("CPU", 0.5, "x", 3); lipgloss.Width(got) != 3 || strings.TrimSpace(got) != "" {
		t.Errorf("tiny bar = %q", got)
	}
}

func TestFormats(t *testing.T) {
	for in, want := range map[float64]string{0: "0B", 512: "512B", 4813: "4.7K", 1 << 20: "1.0M", 811748e6: "756G", 2.1e12: "1.9T"} {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%v) = %s, want %s", in, got, want)
		}
	}
	if got := UsedOf(5.07e9, 811748e6); got != "4.7/756G" {
		t.Errorf("UsedOf = %s", got)
	}
	for in, want := range map[float64]string{5: "5s", 252: "4m12s", 3*3600 + 300: "3h05m", 86400 + 21*3600: "1d21h", 41 * 86400: "41d"} {
		if got := Duration(in); got != want {
			t.Errorf("Duration(%v) = %s, want %s", in, got, want)
		}
	}
	if Rate(nil) != "–" {
		t.Error("nil rate")
	}
}
