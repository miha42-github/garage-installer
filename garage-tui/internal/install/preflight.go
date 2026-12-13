package install

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"garage-tui/internal/config"
	"garage-tui/internal/sshexec"
)

// Runner is what the installer needs from a node connection.
// *sshexec.Client implements it.
type Runner interface {
	Run(ctx context.Context, command string) ([]byte, error)
	RunInput(ctx context.Context, command string, stdin []byte) ([]byte, error)
}

// Ports are fixed at Garage's defaults for Stage A. They're recorded in
// the cluster file so later stages can make them configurable without a
// format change.
var Ports = struct{ S3, RPC, Web, Admin int }{3900, 3901, 3902, 3903}

// Image is the Garage container image repository.
const Image = "dxflrs/garage"

// Settings are what the operator chooses (§7 step 4).
type Settings struct {
	ClusterName   string
	Host          string // SSH host or ~/.ssh/config alias
	SSHUser       string
	Workdir       string // absolute, or relative to the service user's $HOME
	CapacityGB    int
	GarageVersion string
	// Region is garage.toml's s3_region, which S3 clients sign with.
	// Empty only in install state saved before it existed; see S3Region.
	Region string
	// TLS asks for HTTPS once the cluster is installed. The install itself
	// doesn't act on it: its caller runs RunTLS afterwards.
	TLS bool `json:",omitempty"`
}

// DefaultRegion is the S3 region new installs use: the AWS default, which
// many S3 clients assume and some can't change.
const DefaultRegion = "us-east-1"

// S3Region is the region to write and sign with. An unfinished install
// saved before Region existed resumes with the region it started with.
func (s Settings) S3Region() string {
	if s.Region == "" {
		return config.LegacyRegion
	}
	return s.Region
}

var regionRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidateRegion accepts AWS-style region names (lowercase letters,
// digits and hyphens). It also keeps the value safe to put in garage.toml.
func ValidateRegion(r string) error {
	if !regionRE.MatchString(r) {
		return fmt.Errorf("region %q: use lowercase letters, digits and hyphens, such as us-east-1", r)
	}
	return nil
}

// Facts are what the checks found on the node. The install uses them
// rather than re-detecting anything.
type Facts struct {
	Platform   Platform
	Identity   Identity
	Home       string
	Workdir    string // Settings.Workdir resolved to an absolute path
	DockerBin  string
	DockerHost string
	DockerKind string
	Compose    string // "compose" (plugin) or "" when only a standalone docker-compose exists
	ComposeBin string // absolute path of the standalone docker-compose, when Compose == ""
	Docker     DockerInfo
}

// Status of one check.
type Status int

const (
	Pass Status = iota
	Warn
	Fail
	Skip
)

func (s Status) String() string {
	return [...]string{"PASS", "WARN", "FAIL", "SKIP"}[s]
}

// Check is one row of the pre-install results (§6.1).
type Check struct {
	Name   string
	Status Status
	Detail string
	Fix    string // shown for Fail/Warn: what to do about it
}

// Options change how strict the checks are.
type Options struct {
	// Resuming: an earlier run of this same install already created the
	// workdir and possibly started the container, so finding them is
	// expected rather than a conflict.
	Resuming bool
}

const checkTimeout = 20 * time.Second

func run(ctx context.Context, r Runner, timeout time.Duration, cmd string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := r.Run(cctx, cmd)
	return string(out), err
}

// dockerCmd builds a docker command line for the detected CLI/socket.
func (f *Facts) dockerCmd(args string) string {
	c := &sshexec.Client{DockerBin: f.DockerBin, DockerHost: f.DockerHost}
	return c.DockerCommand(args)
}

// composeCmd builds a compose command run inside the workdir.
func (f *Facts) composeCmd(args string) string {
	if f.Compose == "compose" {
		return "cd " + sshexec.ShellQuote(f.Workdir) + " && " + f.dockerCmd("compose "+args)
	}
	bin := "docker-compose"
	if f.ComposeBin != "" {
		bin = sshexec.ShellQuote(f.ComposeBin)
	}
	return "cd " + sshexec.ShellQuote(f.Workdir) + " && " + sshexec.DockerEnv(f.ComposeBin, f.DockerHost) + bin + " " + args
}

// findBin locates a CLI in a non-interactive SSH session, whose PATH on
// macOS lacks Homebrew's and Docker Desktop's directories.
func findBin(ctx context.Context, r Runner, name string) string {
	out, _ := run(ctx, r, checkTimeout, fmt.Sprintf(`command -v %[1]s || for p in /usr/bin/%[1]s /usr/local/bin/%[1]s /opt/homebrew/bin/%[1]s; do [ -x "$p" ] && echo "$p" && break; done`, name))
	if l := nonEmptyLines(out); len(l) > 0 && strings.HasPrefix(l[0], "/") {
		return l[0]
	}
	return ""
}

// detectCompose prefers the `docker compose` plugin and falls back to a
// standalone docker-compose found by absolute path (on a Colima Mac the
// plugin may be linked only for another user).
func (f *Facts) detectCompose(ctx context.Context, r Runner) (string, bool) {
	if out, err := run(ctx, r, checkTimeout, f.dockerCmd("compose version --short")); err == nil {
		f.Compose, f.ComposeBin = "compose", ""
		return "docker compose " + strings.TrimSpace(out), true
	}
	f.Compose = ""
	bin := findBin(ctx, r, "docker-compose")
	if bin == "" {
		return "", false
	}
	out, err := run(ctx, r, checkTimeout, sshexec.ShellQuote(bin)+" version --short")
	if err != nil {
		return "", false
	}
	f.ComposeBin = bin
	return bin + " " + strings.TrimSpace(out), true
}

// Preflight runs the §4.3 user checks and §6.1 pre-install checks, in
// order, read-only. It never writes anything on the node.
func Preflight(ctx context.Context, r Runner, s Settings, opts Options) (*Facts, []Check) {
	f := &Facts{}
	var checks []Check
	add := func(c Check) Check { checks = append(checks, c); return c }
	skipRest := func(names ...string) {
		for _, n := range names {
			add(Check{Name: n, Status: Skip, Detail: "skipped: an earlier check failed"})
		}
	}

	// 1. Platform
	out, err := run(ctx, r, checkTimeout, "uname -s; uname -m")
	if err != nil {
		add(Check{Name: "Platform", Status: Fail, Detail: err.Error(), Fix: "Check you can SSH to the node as the service user."})
		return f, checks
	}
	p, err := parseUname(out)
	switch {
	case err != nil:
		add(Check{Name: "Platform", Status: Fail, Detail: err.Error()})
		return f, checks
	case (p.OS != "linux" && p.OS != "darwin") || (p.Arch != "amd64" && p.Arch != "arm64"):
		add(Check{Name: "Platform", Status: Fail, Detail: p.OS + "/" + p.Arch, Fix: "Supported: Linux or macOS on x86_64/arm64."})
		return f, checks
	}
	f.Platform = p
	detail := p.OS + "/" + p.Arch
	if p.OS == "darwin" {
		if v, err := run(ctx, r, checkTimeout, "sw_vers -productVersion"); err == nil && strings.TrimSpace(v) != "" {
			detail += ", macOS " + strings.TrimSpace(v)
		}
	} else if osr, err := run(ctx, r, checkTimeout, `. /etc/os-release 2>/dev/null && printf '%s' "$PRETTY_NAME"`); err == nil && strings.TrimSpace(osr) != "" {
		detail += ", " + strings.TrimSpace(osr)
	}
	add(Check{Name: "Platform", Status: Pass, Detail: detail})

	// User: not privileged (§4.3)
	out, err = run(ctx, r, checkTimeout, `id -u; id -g; id -Gn; printf '%s\n' "$HOME"`)
	if err != nil {
		add(Check{Name: "Service user", Status: Fail, Detail: err.Error()})
		return f, checks
	}
	id, err := parseID(out)
	lines := nonEmptyLines(out)
	if err != nil || len(lines) < 4 {
		add(Check{Name: "Service user", Status: Fail, Detail: fmt.Sprintf("unexpected output %q", out)})
		return f, checks
	}
	f.Identity, f.Home = id, lines[3]
	if bad := id.privileged(); id.UID == 0 || len(bad) > 0 {
		add(Check{Name: "Service user", Status: Fail,
			Detail: fmt.Sprintf("uid %d, admin groups: %s", id.UID, strings.Join(bad, ", ")),
			Fix:    fmt.Sprintf("Use a dedicated unprivileged user (see §4.1), or remove it from those groups: sudo deluser %s <group>", s.SSHUser)})
		return f, checks
	}
	add(Check{Name: "Service user", Status: Pass, Detail: fmt.Sprintf("%s (uid %d), groups: %s", s.SSHUser, id.UID, strings.Join(id.Groups, " "))})

	// Workdir resolution (needed by later checks)
	f.Workdir = s.Workdir
	if f.Workdir == "" {
		f.Workdir = "garage"
	}
	f.Workdir = strings.TrimPrefix(strings.TrimPrefix(f.Workdir, "~/"), "$HOME/")
	if !path.IsAbs(f.Workdir) {
		f.Workdir = path.Join(f.Home, f.Workdir)
	}
	f.Workdir = path.Clean(f.Workdir)

	// 2. docker CLI
	darwin := p.OS == "darwin"
	f.DockerBin = findBin(ctx, r, "docker")
	if f.DockerBin == "" {
		fix := "Install Docker, or make sure the docker CLI is on the PATH for SSH sessions."
		if darwin {
			fix = "Colima needs a docker CLI: Docker Desktop's (/usr/local/bin/docker) or `brew install docker`."
		}
		add(Check{Name: "Docker CLI", Status: Fail, Detail: "docker not found in a non-interactive SSH session", Fix: fix})
		skipRest("Docker daemon", "Docker Compose", "Garage image", "Existing container", "Ports", "Disk space", "Workdir", "Restart after reboot")
		return f, checks
	}
	add(Check{Name: "Docker CLI", Status: Pass, Detail: f.DockerBin})

	// 3 + 4. daemon reachable, and which kind. On macOS only this user's
	// Colima counts: the default socket may be Docker Desktop's (another
	// user's VM), so it's never tried.
	colimaSock := "unix://" + path.Join(f.Home, ".colima", "default", "docker.sock")
	if darwin {
		f.DockerHost = colimaSock
	}
	info, infoErr := f.dockerInfo(ctx, r)
	if darwin && infoErr != nil {
		add(Check{Name: "Docker daemon", Status: Fail, Detail: "no Colima for this user: " + TruncateOneLine(remoteErr(infoErr), 140),
			Fix: fmt.Sprintf("Start Colima as %s: ssh %s@<node> 'PATH=/opt/homebrew/bin:/usr/local/bin:$PATH colima start --cpu 2 --memory 2 --disk 20'", s.SSHUser, s.SSHUser)})
		skipRest("Docker Compose", "Garage image", "Existing container", "Ports", "Disk space", "Workdir", "Restart after reboot")
		return f, checks
	}
	if infoErr != nil {
		// Colima's per-user socket, in case DOCKER_HOST/context isn't set for SSH sessions.
		f.DockerHost = colimaSock
		if i2, err2 := f.dockerInfo(ctx, r); err2 == nil {
			info, infoErr = i2, nil
		} else {
			f.DockerHost = ""
		}
	}
	if infoErr != nil {
		add(Check{Name: "Docker daemon", Status: Fail, Detail: TruncateOneLine(remoteErr(infoErr), 160),
			Fix: fmt.Sprintf("The service user can't reach a Docker daemon. Add it to the docker group (sudo usermod -aG docker %s) and log in again, or start Docker/Colima for this user.", s.SSHUser)})
		skipRest("Docker Compose", "Garage image", "Existing container", "Ports", "Disk space", "Workdir", "Restart after reboot")
		return f, checks
	}
	f.Docker = info
	f.DockerKind = info.Kind(f.DockerHost != "" && strings.Contains(f.DockerHost, ".colima"))
	add(Check{Name: "Docker daemon", Status: Pass, Detail: fmt.Sprintf("Docker %s (%s), %s/%s", info.ServerVersion, f.DockerKind, info.OSType, NormalizeArch(info.Architecture))})

	// 5. compose
	if detail, ok := f.detectCompose(ctx, r); ok {
		add(Check{Name: "Docker Compose", Status: Pass, Detail: detail})
	} else {
		add(Check{Name: "Docker Compose", Status: Fail, Detail: "neither `docker compose` nor `docker-compose` works",
			Fix: "Install the Docker Compose plugin (docker-compose-plugin)."})
	}

	// 6. image for this platform
	want := info.OSType + "/" + NormalizeArch(info.Architecture)
	ref := Image + ":" + s.GarageVersion
	if out, err := run(ctx, r, 45*time.Second, f.dockerCmd("manifest inspect "+sshexec.ShellQuote(ref))); err != nil {
		add(Check{Name: "Garage image", Status: Fail, Detail: ref + ": " + TruncateOneLine(remoteErr(err), 120),
			Fix: "Check the Garage version exists and the node can reach Docker Hub."})
	} else if ps, err := manifestPlatforms(out); err != nil {
		add(Check{Name: "Garage image", Status: Warn, Detail: ref + ": couldn't read the platform list; the pull will tell"})
	} else if len(ps) > 0 && !contains(ps, want) {
		add(Check{Name: "Garage image", Status: Fail, Detail: fmt.Sprintf("%s has no %s build (has %s)", ref, want, strings.Join(ps, ", "))})
	} else {
		add(Check{Name: "Garage image", Status: Pass, Detail: ref + " has a " + want + " build"})
	}

	// 7. existing container
	out, err = run(ctx, r, checkTimeout, f.dockerCmd(`ps -a --filter 'name=^garage$' --format '{{.Names}} {{.Status}}'`))
	existing := strings.TrimSpace(out)
	switch {
	case err != nil:
		add(Check{Name: "Existing container", Status: Fail, Detail: TruncateOneLine(remoteErr(err), 120)})
	case existing == "":
		add(Check{Name: "Existing container", Status: Pass, Detail: "no container named garage"})
	case opts.Resuming:
		add(Check{Name: "Existing container", Status: Pass, Detail: "found " + existing + " (from the install being resumed)"})
	default:
		add(Check{Name: "Existing container", Status: Fail, Detail: "a container named garage already exists: " + existing,
			Fix: "This node already runs Garage, or something else uses that name. The installer won't touch it."})
	}

	// 8. ports (on the host)
	// macOS: netstat shows every user's listeners; lsof without root
	// would show only our own.
	portsCmd, parsePorts := "ss -ltnH", listeningPorts
	if darwin {
		portsCmd, parsePorts = "netstat -an -p tcp", listeningPortsDarwin
	}
	if out, err := run(ctx, r, checkTimeout, portsCmd); err != nil {
		add(Check{Name: "Ports", Status: Warn, Detail: "couldn't list listening ports: " + TruncateOneLine(err.Error(), 100)})
	} else {
		ports := parsePorts(out)
		var busy []string
		for _, p := range []int{Ports.S3, Ports.RPC, Ports.Web, Ports.Admin} {
			if ports[p] {
				busy = append(busy, fmt.Sprint(p))
			}
		}
		switch {
		case len(busy) == 0:
			add(Check{Name: "Ports", Status: Pass, Detail: "3900-3903 free"})
		case opts.Resuming && existing != "":
			add(Check{Name: "Ports", Status: Pass, Detail: "in use by the garage container being resumed: " + strings.Join(busy, ", ")})
		default:
			add(Check{Name: "Ports", Status: Fail, Detail: "in use: " + strings.Join(busy, ", "), Fix: "Free these ports; Garage needs 3900-3903."})
		}
	}

	// 9. disk space, measured where the workdir is (or would be)
	dfPath := f.Workdir
	if _, err := run(ctx, r, checkTimeout, "test -d "+sshexec.ShellQuote(dfPath)); err != nil {
		dfPath = path.Dir(f.Workdir)
	}
	if out, err := run(ctx, r, checkTimeout, "df -Pk "+sshexec.ShellQuote(dfPath)); err != nil {
		add(Check{Name: "Disk space", Status: Warn, Detail: "couldn't check: " + TruncateOneLine(err.Error(), 100)})
	} else if kib, err := dfAvailableKiB(out); err != nil {
		add(Check{Name: "Disk space", Status: Warn, Detail: err.Error()})
	} else {
		availGB := kib / (1024 * 1024)
		need := int64(s.CapacityGB) + 1
		if availGB < need {
			add(Check{Name: "Disk space", Status: Fail, Detail: fmt.Sprintf("%d GiB free at %s, need %d GiB (capacity + 1 GiB headroom)", availGB, dfPath, need),
				Fix: "Lower the capacity or free up space."})
		} else {
			add(Check{Name: "Disk space", Status: Pass, Detail: fmt.Sprintf("%d GiB free at %s", availGB, dfPath)})
		}
	}

	// 10. workdir
	add(f.checkWorkdir(ctx, r, opts))

	// 11. restart after reboot (warn only)
	add(f.checkBoot(ctx, r, s))

	return f, checks
}

func (f *Facts) dockerInfo(ctx context.Context, r Runner) (DockerInfo, error) {
	out, err := run(ctx, r, checkTimeout, f.dockerCmd("info --format "+sshexec.ShellQuote(DockerInfoFormat)))
	if err != nil {
		return DockerInfo{}, err
	}
	return parseDockerInfo(out)
}

func (f *Facts) checkWorkdir(ctx context.Context, r Runner, opts Options) Check {
	w := f.Workdir
	if w == f.Home || w == "/" || !strings.HasPrefix(w, f.Home+"/") {
		return Check{Name: "Workdir", Status: Fail, Detail: w, Fix: "The workdir must be a subdirectory of the service user's home, e.g. ~/garage."}
	}
	q := sshexec.ShellQuote(w)
	out, _ := run(ctx, r, checkTimeout, "if [ -e "+q+" ]; then ls -A "+q+" | head -5; echo EXISTS; fi; [ -w "+sshexec.ShellQuote(path.Dir(w))+" ] && echo PARENT_WRITABLE")
	exists := strings.Contains(out, "EXISTS")
	writable := strings.Contains(out, "PARENT_WRITABLE")
	contents := strings.TrimSpace(strings.Replace(strings.Replace(out, "EXISTS", "", 1), "PARENT_WRITABLE", "", 1))
	if writable && f.DockerKind == "colima" {
		if c, ok := f.checkColimaMount(ctx, r, path.Dir(w)); !ok {
			return c
		}
	}
	switch {
	case !writable:
		return Check{Name: "Workdir", Status: Fail, Detail: path.Dir(w) + " is not writable by the service user"}
	case !exists:
		return Check{Name: "Workdir", Status: Pass, Detail: w + " (will be created)"}
	case opts.Resuming:
		return Check{Name: "Workdir", Status: Pass, Detail: w + " (from the install being resumed)"}
	case contents == "":
		return Check{Name: "Workdir", Status: Pass, Detail: w + " (exists, empty)"}
	default:
		return Check{Name: "Workdir", Status: Fail, Detail: w + " already exists and isn't empty",
			Fix: "Choose another workdir, or remove the old one if it's a leftover."}
	}
}

// colimaPath runs colima over SSH: it needs limactl (and checks for
// docker) on a PATH that non-interactive sessions don't have.
const colimaPath = "PATH=/opt/homebrew/bin:/usr/local/bin:$PATH "

// checkColimaMount confirms dir is mounted writable inside the Colima VM
// at the same path, so the compose bind mounts work. Colima mounts $HOME
// writable by default; a custom `mounts:` list may not.
func (f *Facts) checkColimaMount(ctx context.Context, r Runner, dir string) (Check, bool) {
	inner := sshexec.ShellQuote("test -w " + sshexec.ShellQuote(dir) + " && echo VM_WRITABLE")
	if out, _ := run(ctx, r, checkTimeout, colimaPath+"colima ssh -- sh -c "+inner); strings.Contains(out, "VM_WRITABLE") {
		return Check{}, true
	}
	if _, err := run(ctx, r, checkTimeout, colimaPath+"colima ssh -- test -d "+sshexec.ShellQuote(dir)); err == nil {
		return Check{Name: "Workdir", Status: Fail, Detail: dir + " is read-only inside the Colima VM",
			Fix: "Mount your home directory writable in Colima (the default `mounts: []` does), then restart Colima."}, false
	}
	return Check{Name: "Workdir", Status: Fail, Detail: dir + " isn't visible inside the Colima VM (or `colima ssh` failed)",
		Fix: "Colima must mount the home directory (the default). Check `mounts:` in ~/.colima/default/colima.yaml."}, false
}

func (f *Facts) checkBoot(ctx context.Context, r Runner, s Settings) Check {
	const name = "Restart after reboot"
	switch f.DockerKind {
	case "system":
		out, err := run(ctx, r, checkTimeout, "systemctl is-enabled docker")
		if err == nil && strings.TrimSpace(out) == "enabled" {
			return Check{Name: name, Status: Pass, Detail: "docker.service is enabled; the container uses restart: unless-stopped"}
		}
		return Check{Name: name, Status: Warn, Detail: "docker.service is not enabled at boot", Fix: "sudo systemctl enable docker"}
	case "rootless":
		out, _ := run(ctx, r, checkTimeout, "loginctl show-user \"$(id -un)\" -p Linger")
		if strings.Contains(out, "Linger=yes") {
			return Check{Name: name, Status: Pass, Detail: "lingering enabled for the rootless daemon"}
		}
		return Check{Name: name, Status: Warn, Detail: "rootless Docker won't start at boot without lingering", Fix: "sudo loginctl enable-linger " + s.SSHUser}
	default:
		// A LaunchDaemon starts at boot; a LaunchAgent only when this user
		// logs in to the desktop, which a service user never does.
		out, _ := run(ctx, r, checkTimeout, `grep -rlis colima /Library/LaunchDaemons "$HOME/Library/LaunchAgents" 2>/dev/null`)
		for _, l := range nonEmptyLines(out) {
			if strings.HasPrefix(l, "/Library/LaunchDaemons/") {
				return Check{Name: name, Status: Pass, Detail: "Colima starts at boot (" + path.Base(l) + ")"}
			}
		}
		detail := "nothing starts Colima at boot, so Garage stays down after a reboot until `colima start` runs as " + s.SSHUser
		if len(nonEmptyLines(out)) > 0 {
			detail = "Colima has a LaunchAgent, which only runs when " + s.SSHUser + " logs in to the desktop"
		}
		return Check{Name: name, Status: Warn, Detail: detail,
			Fix: "garage-tui doesn't set up start at boot; that is host tooling, such as headless-macs."}
	}
}

// Blocking reports whether any check failed.
func Blocking(checks []Check) bool {
	for _, c := range checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// remoteErr extracts the remote command's stderr from an sshexec error
// ("running %q on %s: %w (stderr: ...)"), which is what a person needs to
// see, falling back to the whole error.
func remoteErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, "(stderr: "); i >= 0 {
		if msg := strings.TrimSpace(strings.TrimSuffix(s[i+len("(stderr: "):], ")")); msg != "" {
			return msg
		}
	}
	return s
}

// TruncateOneLine collapses s to a single line of at most max runes.
func TruncateOneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
