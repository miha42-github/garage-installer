// Package install implements garage-tui's Garage installer
// (docs/plans/PHASE_3_GARAGE_INSTALLER.md). It has no Bubble Tea imports: the TUI
// drives it through tea.Cmds, the same split as internal/garage and
// internal/poller. Everything that touches a node goes through Runner
// (an *sshexec.Client in practice); everything in this file is pure
// parsing of real captured command output (testdata/).
package install

import (
	"bufio"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// NormalizeArch maps uname/Docker architecture names to Docker's image
// platform naming. Found during M0 on linux-node: `uname -m` and
// `docker info` both say "x86_64", but image manifests say "amd64".
func NormalizeArch(a string) string {
	switch strings.TrimSpace(a) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.TrimSpace(a)
	}
}

// Platform is `uname -s; uname -m`, normalized.
type Platform struct {
	OS   string // "linux" | "darwin"
	Arch string // "amd64" | "arm64"
}

func parseUname(out string) (Platform, error) {
	lines := nonEmptyLines(out)
	if len(lines) < 2 {
		return Platform{}, fmt.Errorf("unexpected uname output %q", out)
	}
	return Platform{OS: strings.ToLower(lines[0]), Arch: NormalizeArch(lines[1])}, nil
}

// Identity is `id -u; id -g; id -Gn`.
type Identity struct {
	UID, GID int
	Groups   []string
}

func parseID(out string) (Identity, error) {
	lines := nonEmptyLines(out)
	if len(lines) < 3 {
		return Identity{}, fmt.Errorf("unexpected id output %q", out)
	}
	uid, err := strconv.Atoi(lines[0])
	if err != nil {
		return Identity{}, fmt.Errorf("parsing uid %q: %w", lines[0], err)
	}
	gid, err := strconv.Atoi(lines[1])
	if err != nil {
		return Identity{}, fmt.Errorf("parsing gid %q: %w", lines[1], err)
	}
	return Identity{UID: uid, GID: gid, Groups: strings.Fields(lines[2])}, nil
}

// privilegedGroups are groups that give a user admin/root powers beyond
// Docker access. The service user must be in none of them (§4.3).
var privilegedGroups = map[string]bool{"sudo": true, "adm": true, "wheel": true, "root": true, "admin": true}

func (id Identity) privileged() []string {
	var out []string
	for _, g := range id.Groups {
		if privilegedGroups[g] {
			out = append(out, g)
		}
	}
	return out
}

// DockerInfoFormat is the --format template used for `docker info`. It
// asks only for the fields the checks need, so nothing else about the host
// gets captured.
const DockerInfoFormat = `{"serverVersion":{{json .ServerVersion}},"osType":{{json .OSType}},"architecture":{{json .Architecture}},"securityOptions":{{json .SecurityOptions}},"operatingSystem":{{json .OperatingSystem}}}`

// DockerInfo is the subset of `docker info` the checks use.
type DockerInfo struct {
	ServerVersion   string   `json:"serverVersion"`
	OSType          string   `json:"osType"`
	Architecture    string   `json:"architecture"`
	SecurityOptions []string `json:"securityOptions"`
	OperatingSystem string   `json:"operatingSystem"`
}

func parseDockerInfo(out string) (DockerInfo, error) {
	var info DockerInfo
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &info); err != nil {
		return DockerInfo{}, fmt.Errorf("parsing docker info: %w", err)
	}
	if info.ServerVersion == "" {
		return DockerInfo{}, fmt.Errorf("docker info returned no server version")
	}
	return info, nil
}

// Kind classifies the daemon: rootless Docker reports "name=rootless" in
// its security options; Colima's VM reports an operating system of
// "Ubuntu ..." too, so Colima is recognized from the socket path instead
// (see detectDockerHost) and passed in as colimaSocket.
func (d DockerInfo) Kind(colimaSocket bool) string {
	switch {
	case colimaSocket:
		return "colima"
	case d.rootless():
		return "rootless"
	default:
		return "system"
	}
}

func (d DockerInfo) rootless() bool {
	for _, o := range d.SecurityOptions {
		if strings.Contains(o, "name=rootless") {
			return true
		}
	}
	return false
}

// manifestPlatforms returns the "os/arch" platforms in a `docker manifest
// inspect` manifest list. A single-platform image (no manifest list)
// returns nil, and the check treats that as "can't tell" rather than fail.
func manifestPlatforms(out string) ([]string, error) {
	var m struct {
		Manifests []struct {
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		return nil, fmt.Errorf("parsing image manifest: %w", err)
	}
	var out2 []string
	for _, x := range m.Manifests {
		out2 = append(out2, x.Platform.OS+"/"+NormalizeArch(x.Platform.Architecture))
	}
	return out2, nil
}

// listeningPorts parses `ss -ltnH` output into the set of TCP ports that
// something is listening on, on any address.
func listeningPorts(out string) map[int]bool {
	ports := map[int]bool{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 {
			continue
		}
		local := f[3]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		if p, err := strconv.Atoi(local[i+1:]); err == nil {
			ports[p] = true
		}
	}
	return ports
}

// listeningPortsDarwin parses macOS `netstat -an -p tcp`: the local
// address is "addr.port" ("*.3900", "127.0.0.1.3903", "::1.3901").
func listeningPortsDarwin(out string) map[int]bool {
	ports := map[int]bool{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 6 || f[5] != "LISTEN" || !strings.HasPrefix(f[0], "tcp") {
			continue
		}
		local := f[3]
		i := strings.LastIndex(local, ".")
		if i < 0 {
			continue
		}
		if p, err := strconv.Atoi(local[i+1:]); err == nil {
			ports[p] = true
		}
	}
	return ports
}

// dfAvailableKiB parses `df -Pk <path>` (POSIX format) and returns the
// "Available" column of the data line, in KiB.
func dfAvailableKiB(out string) (int64, error) {
	lines := nonEmptyLines(out)
	if len(lines) < 2 {
		return 0, fmt.Errorf("unexpected df output %q", out)
	}
	f := strings.Fields(lines[len(lines)-1])
	if len(f) < 4 {
		return 0, fmt.Errorf("unexpected df line %q", lines[len(lines)-1])
	}
	return strconv.ParseInt(f[3], 10, 64)
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return out
}
