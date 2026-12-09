// Package nodesetup writes the one-time, admin-run checklist for preparing
// a node (PHASE_3 §4.4/§4.5): the service user, the workstation's key,
// Docker or Colima. garage-tui never runs these commands and never uses
// sudo; it shows them with the host, user and key filled in, and its
// pre-install checks confirm the result. Each step names the checks that
// verify it, so a failed check can point at the step that fixes it.
package nodesetup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OS is the node's operating system.
type OS string

const (
	Ubuntu OS = "ubuntu"
	MacOS  OS = "macos"
)

// ParseOS accepts the spellings people type.
func ParseOS(s string) (OS, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ubuntu", "linux", "debian":
		return Ubuntu, true
	case "macos", "mac", "darwin", "osx":
		return MacOS, true
	}
	return "", false
}

// Label is the OS as shown to people.
func (o OS) Label() string {
	if o == MacOS {
		return "macOS (Colima)"
	}
	return "Ubuntu (Docker)"
}

// Other is the other OS, for toggling.
func (o OS) Other() OS {
	if o == MacOS {
		return Ubuntu
	}
	return MacOS
}

// Params fill the commands in.
type Params struct {
	OS   OS
	Host string // SSH host or alias; "<host>" when empty
	User string // service user; "garage" when empty
	// KeyPath is the workstation's public key file. Empty means none was
	// found, and the guide says how to make one.
	KeyPath string
}

// Where says which machine, and as whom, a block of commands runs.
type Where string

const (
	Workstation Where = "on your workstation"
	NodeAdmin   Where = "on the node, as an admin"
	NodeService Where = "as the service user (over SSH)"
)

// Block is commands for one place.
type Block struct {
	Where Where
	Lines []string
}

// Step is one item of the checklist.
type Step struct {
	N      int
	Title  string
	Why    string
	Blocks []Block
	// Checks names the pre-install checks (internal/install) that verify
	// this step. A failed check from this list points back at the step.
	Checks []string
	// Optional steps don't block the install.
	Optional bool
}

// FindPublicKey returns the workstation's public key to install on the
// node, preferring ed25519, or "".
func FindPublicKey() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, n := range []string{"id_ed25519.pub", "id_ecdsa.pub", "id_rsa.pub"} {
		p := filepath.Join(home, ".ssh", n)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func (p Params) host() string {
	if strings.TrimSpace(p.Host) == "" {
		return "<host>"
	}
	return strings.TrimSpace(p.Host)
}

func (p Params) user() string {
	if strings.TrimSpace(p.User) == "" {
		return "garage"
	}
	return strings.TrimSpace(p.User)
}

func (p Params) key() string {
	if p.KeyPath == "" {
		return "~/.ssh/id_ed25519.pub"
	}
	return p.KeyPath
}

// q quotes a path for the workstation's shell only when it needs it.
func q(s string) string {
	if strings.ContainsAny(s, " \t'\"$`\\") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// Steps returns the checklist for the OS in p.
func Steps(p Params) []Step {
	var steps []Step
	if p.OS == MacOS {
		steps = macSteps(p)
	} else {
		steps = ubuntuSteps(p)
	}
	for i := range steps {
		steps[i].N = i + 1
	}
	return steps
}

func keyBlocks(p Params, home, group string) []Block {
	u, h := p.user(), p.host()
	var pre []string
	if p.KeyPath == "" {
		pre = []string{"# No public key found in ~/.ssh. Make one first (accept the defaults):", "ssh-keygen -t ed25519"}
	}
	b := []Block{}
	if pre != nil {
		b = append(b, Block{Workstation, pre})
	}
	return append(b,
		Block{Workstation, []string{
			"# Copy YOUR WORKSTATION's public key, the machine you run garage-tui from.",
			"# Not the node's own key. <admin> is any account on the node that can sudo.",
			fmt.Sprintf("scp %s <admin>@%s:/tmp/garage-tui.pub", q(p.key()), h),
			fmt.Sprintf(`ssh -t <admin>@%s "sudo install -d -m 700 -o %s -g %s %s/.ssh && sudo install -m 600 -o %s -g %s /tmp/garage-tui.pub %s/.ssh/authorized_keys && rm /tmp/garage-tui.pub"`,
				h, u, group, home, u, group, home),
		}})
}

func ubuntuSteps(p Params) []Step {
	u, h := p.user(), p.host()
	home := "/home/" + u
	return []Step{
		{
			Title:  "Create the service user",
			Why:    "garage-tui installs as an unprivileged user with no sudo rights, and never asks for a password.",
			Blocks: []Block{{NodeAdmin, []string{fmt.Sprintf(`sudo adduser --disabled-password --gecos "Garage service" %s`, u)}}},
			Checks: []string{"Service user"},
		},
		{
			Title:  "Let your workstation log in as that user",
			Why:    "Login is by SSH key only. This installs the key of the machine you run garage-tui from.",
			Blocks: keyBlocks(p, home, u),
			Checks: []string{"Service user", "Platform"},
		},
		{
			Title: "Install Docker and Compose",
			Why:   "garage-tui checks for Docker but never installs it. `docker-compose-v2` gives `docker compose`.",
			Blocks: []Block{{NodeAdmin, []string{
				"sudo apt install docker.io docker-compose-v2",
				"sudo systemctl enable --now docker",
			}}},
			Checks: []string{"Docker CLI", "Docker Compose"},
		},
		{
			Title:  "Give the service user Docker access",
			Why:    "Docker access comes from the docker group, which is why the user needs no sudo. It takes effect at the user's next login.",
			Blocks: []Block{{NodeAdmin, []string{fmt.Sprintf("sudo usermod -aG docker %s", u)}}},
			Checks: []string{"Docker daemon", "Service user"},
		},
		{
			Title: "Open the ports (only if ufw is on, and for clusters of two or more nodes)",
			Why:   "Garage uses 3900–3903. The nodes of a cluster must reach each other's RPC port, 3901.",
			Blocks: []Block{{NodeAdmin, []string{
				"sudo ufw status",
				"sudo ufw allow from <lan-cidr> to any port 3900:3903 proto tcp",
				"# on a Tailscale network use instead: sudo ufw allow in on tailscale0 to any port 3900:3903 proto tcp",
			}}},
			// No check verifies this one: a port in use is a different problem
			// from a firewall, and reachability between nodes is checked in
			// the two-node install.
			Optional: true,
		},
		{
			Title:  "Check it works",
			Why:    "Docker restarts by itself after a reboot, and the container is set to come back. Nothing else to do.",
			Blocks: []Block{{Workstation, []string{fmt.Sprintf("ssh %s@%s docker info", u, h)}}},
			Checks: []string{"Restart after reboot"},
		},
	}
}

func macSteps(p Params) []Step {
	u, h := p.user(), p.host()
	home := "/Users/" + u
	const brewPath = "PATH=/opt/homebrew/bin:/usr/local/bin:$PATH"
	return []Step{
		{
			Title: "Create the service user",
			Why:   "A standard (non-admin) user, hidden from the login window. `-password -` asks you for a password, which garage-tui never sees or uses, because login is by SSH key.",
			Blocks: []Block{{NodeAdmin, []string{
				fmt.Sprintf(`sudo sysadminctl -addUser %s -fullName "Garage Service" -shell /bin/zsh -home %s -password -`, u, home),
				fmt.Sprintf("sudo createhomedir -c -u %s", u),
				fmt.Sprintf("sudo dscl . create /Users/%s IsHidden 1", u),
			}}},
			Checks: []string{"Service user"},
		},
		{
			Title: "Allow SSH login for that user",
			Why:   "Remote Login must be on (System Settings → General → Sharing). If it is limited to certain users, this adds the service user to that group.",
			Blocks: []Block{{NodeAdmin, []string{
				fmt.Sprintf("sudo dseditgroup -o edit -a %s -t user com.apple.access_ssh", u),
			}}},
			Checks: []string{"Platform"},
		},
		{
			Title:  "Let your workstation log in as that user",
			Why:    "Login is by SSH key only. This installs the key of the machine you run garage-tui from, not the Mac's own key.",
			Blocks: keyBlocks(p, home, "staff"),
			Checks: []string{"Platform", "Service user"},
		},
		{
			Title: "Install Colima, the Docker CLI and Compose",
			Why:   "Colima gives the service user its own Docker engine, so it never shares an admin's VM. garage-tui checks for these but never installs them. Docker Desktop's `docker` command in /usr/local/bin works instead of the Homebrew one.",
			Blocks: []Block{{NodeAdmin, []string{
				"# as the user who owns Homebrew, not as " + u,
				"brew install colima docker docker-compose",
			}}},
			Checks: []string{"Docker CLI", "Docker Compose"},
		},
		{
			Title: "Start Colima as the service user",
			Why:   "Colima runs per user. A non-interactive SSH session has no Homebrew on its PATH, which `colima start` needs, so it is set here. Keep it small: the Mac may already run a large VM.",
			Blocks: []Block{{NodeService, []string{
				fmt.Sprintf("ssh %s@%s '%s colima start --cpu 2 --memory 2 --disk 20'", u, h, brewPath),
				fmt.Sprintf("ssh %s@%s '%s colima status'", u, h, brewPath),
			}}},
			Checks: []string{"Docker daemon", "Workdir"},
		},
		{
			Title: "Start Colima at boot",
			Why:   "Recommended, but not yet verified by garage-tui. Colima does not come back after a reboot by itself, so Garage stays down until it is started again. A LaunchDaemon that runs as the service user fixes that. A LaunchAgent isn't enough, because it only runs after a desktop login. garage-tui only warns about this; it can't set it up.",
			Blocks: []Block{{NodeAdmin, []string{
				"# /Library/LaunchDaemons/com.garage-tui.colima.plist (mode 644, owner root:wheel):",
				`<?xml version="1.0" encoding="UTF-8"?>`,
				`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">`,
				`<plist version="1.0"><dict>`,
				`  <key>Label</key><string>com.garage-tui.colima</string>`,
				fmt.Sprintf(`  <key>UserName</key><string>%s</string>`, u),
				`  <key>ProgramArguments</key><array>`,
				`    <string>/opt/homebrew/bin/colima</string><string>start</string><string>--foreground</string>`,
				`    <string>--cpu</string><string>2</string><string>--memory</string><string>2</string><string>--disk</string><string>20</string>`,
				`  </array>`,
				`  <key>EnvironmentVariables</key><dict>`,
				fmt.Sprintf(`    <key>HOME</key><string>%s</string>`, home),
				`    <key>PATH</key><string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>`,
				`  </dict>`,
				`  <key>RunAtLoad</key><true/><key>KeepAlive</key><true/>`,
				`</dict></plist>`,
				"",
				"sudo launchctl bootstrap system /Library/LaunchDaemons/com.garage-tui.colima.plist",
			}}},
			Checks:   []string{"Restart after reboot"},
			Optional: true,
		},
	}
}

// StepFor returns the first step that a failed check belongs to, or 0.
func StepFor(steps []Step, check string) int {
	for _, s := range steps {
		for _, c := range s.Checks {
			if c == check {
				return s.N
			}
		}
	}
	return 0
}

// Guide renders the whole checklist as text to read, copy from or save.
func Guide(p Params) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Prepare %s for garage-tui — %s\n\n", p.host(), p.OS.Label())
	fmt.Fprintf(&b, "One-time setup, done by an admin. garage-tui never runs these commands and never uses sudo.\nService user: %s    SSH host: %s\n", p.user(), p.host())
	fmt.Fprintf(&b, "Each step says where its commands run. When you're done, garage-tui's pre-install checks confirm the result.\n")
	for _, s := range Steps(p) {
		tag := ""
		if s.Optional {
			tag = " (optional)"
		}
		fmt.Fprintf(&b, "\n## %d. %s%s\n\n%s\n", s.N, s.Title, tag, s.Why)
		for _, bl := range s.Blocks {
			fmt.Fprintf(&b, "\nRun %s:\n\n", bl.Where)
			for _, l := range bl.Lines {
				fmt.Fprintf(&b, "    %s\n", l)
			}
		}
	}
	return b.String()
}
