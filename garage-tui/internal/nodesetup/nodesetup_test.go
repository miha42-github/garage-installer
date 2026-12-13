package nodesetup

import (
	"strings"
	"testing"
)

func TestParseOS(t *testing.T) {
	for in, want := range map[string]OS{"ubuntu": Ubuntu, "Linux": Ubuntu, "macOS": MacOS, "darwin": MacOS, " mac ": MacOS} {
		if got, ok := ParseOS(in); !ok || got != want {
			t.Errorf("ParseOS(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if _, ok := ParseOS("windows"); ok {
		t.Error("windows must not parse")
	}
}

// The host, user and key you entered appear in the commands, and the key
// is the workstation's, copied with scp, not the node's own.
func TestStepsFillInParams(t *testing.T) {
	for _, os := range []OS{Ubuntu, MacOS} {
		g := Guide(Params{OS: os, Host: "mac-node-2", User: "svc", KeyPath: "/home/u/.ssh/id_ed25519.pub"})
		for _, want := range []string{"mac-node-2", "svc", "scp /home/u/.ssh/id_ed25519.pub <admin>@mac-node-2:/tmp/garage-tui.pub"} {
			if !strings.Contains(g, want) {
				t.Errorf("%s guide lacks %q", os, want)
			}
		}
		if strings.Contains(g, "<your-key>") || strings.Contains(g, "garage@") {
			t.Errorf("%s guide has an unfilled placeholder or the default user in place of svc", os)
		}
	}
}

func TestNoKeyAndQuoting(t *testing.T) {
	g := Guide(Params{OS: Ubuntu, Host: "h"})
	if !strings.Contains(g, "ssh-keygen -t ed25519") || !strings.Contains(g, "~/.ssh/id_ed25519.pub") {
		t.Error("with no key found the guide should say how to make one")
	}
	g = Guide(Params{OS: Ubuntu, Host: "h", KeyPath: "/Users/A B/.ssh/id_ed25519.pub"})
	if !strings.Contains(g, `scp '/Users/A B/.ssh/id_ed25519.pub'`) {
		t.Error("a key path with a space must be quoted")
	}
}

func TestOSSpecific(t *testing.T) {
	mac := Guide(Params{OS: MacOS, Host: "h"})
	for _, want := range []string{"sysadminctl", "com.apple.access_ssh", "brew install colima", "colima start", "PATH=/opt/homebrew/bin", "/Users/garage"} {
		if !strings.Contains(mac, want) {
			t.Errorf("macOS guide lacks %q", want)
		}
	}
	if strings.Contains(mac, "apt install") || strings.Contains(mac, "usermod") {
		t.Error("macOS guide has Ubuntu commands")
	}
	ub := Guide(Params{OS: Ubuntu, Host: "h"})
	for _, want := range []string{"adduser", "apt install docker.io", "usermod -aG docker", "/home/garage"} {
		if !strings.Contains(ub, want) {
			t.Errorf("Ubuntu guide lacks %q", want)
		}
	}
	if strings.Contains(ub, "brew") || strings.Contains(ub, "colima") {
		t.Error("Ubuntu guide has macOS commands")
	}
}

// Every pre-install check that can fail on a fresh node maps to a step, so
// the TUI can point at the step that fixes it.
func TestChecksMapToSteps(t *testing.T) {
	for _, os := range []OS{Ubuntu, MacOS} {
		steps := Steps(Params{OS: os})
		want := []string{"Service user", "Docker CLI", "Docker daemon", "Docker Compose"}
		if os == Ubuntu { // start at boot isn't set up on macOS; it is left to host tooling
			want = append(want, "Restart after reboot")
		}
		for _, c := range want {
			if StepFor(steps, c) == 0 {
				t.Errorf("%s: no step verifies the %q check", os, c)
			}
		}
		for i, s := range steps {
			if s.N != i+1 || s.Title == "" || s.Why == "" || len(s.Blocks) == 0 {
				t.Errorf("%s step %d is incomplete: %+v", os, i+1, s)
			}
		}
	}
}
