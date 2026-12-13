// Package sshexec runs commands on a Garage node over SSH. It exists to run
// exactly one shape of command reliably: `docker exec garage /garage
// json-api <Verb>`. See docs/plans/PHASE_1_GARAGE_INSTALLER.md §1 for why json-api was
// chosen over parsing CLI text tables or calling the admin HTTP API.
package sshexec

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kevinburke/ssh_config"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// DefaultTimeout bounds a single command's round trip so one wedged node
// can never hang a poll cycle (docs/plans/PHASE_1_GARAGE_INSTALLER.md §5).
const DefaultTimeout = 5 * time.Second

// sshKeyFilenames mirrors src/wizard/services/sshDefaults.ts's
// SSH_KEY_FILENAMES, tried in the same order.
var sshKeyFilenames = []string{"id_ed25519", "id_rsa", "id_ecdsa"}

// Client holds one reused SSH connection to a single host. Callers should
// keep one Client per node alive for the lifetime of the program rather
// than reconnecting per command (docs/plans/PHASE_1_GARAGE_INSTALLER.md §5: "keep it
// warm").
type Client struct {
	Host string // the alias/host as given to NewClient (e.g. config.json's node.host)
	Port int
	User string

	// DockerBin/DockerHost select which docker CLI and daemon remote
	// commands use (docs/plans/PHASE_3_GARAGE_INSTALLER.md §6.2). Empty means
	// `docker` on the remote PATH and its default socket — exactly the
	// Phase 1/2 behavior for the existing legacy-node-1/legacy-node-2 cluster.
	DockerBin  string
	DockerHost string

	client *ssh.Client
}

// DockerCommand returns a remote command line running docker with args
// (already shell-safe), honoring DockerBin/DockerHost.
func (c *Client) DockerCommand(args string) string {
	return DockerEnv(c.DockerBin, c.DockerHost) + quoteBin(c.DockerBin, "docker") + " " + args
}

// DockerEnv is the environment prefix for running bin (docker or a
// standalone docker-compose) against host. An absolute bin's directory
// goes first on PATH: docker finds credential helpers and CLI plugins on
// the PATH, and on macOS they sit beside it (/usr/local/bin) where a
// non-interactive SSH session doesn't look (Colima writes
// "credsStore": "osxkeychain").
func DockerEnv(bin, host string) string {
	var env string
	if host != "" {
		env = "DOCKER_HOST=" + shellQuoteSingle(host) + " "
	}
	if strings.HasPrefix(bin, "/") {
		env += "PATH=" + shellQuoteSingle(path.Dir(bin)) + `:"$PATH" `
	}
	return env
}

func quoteBin(bin, def string) string {
	if bin == "" {
		return def
	}
	return shellQuoteSingle(bin)
}

// NewClient connects to alias (typically a node's config.json `host`
// value, e.g. "legacy-node-1"). Resolution order:
//
//  1. ~/.ssh/config (and /etc/ssh/ssh_config), exactly like the real `ssh`
//     command — HostName/User/Port/IdentityFile overrides for a Host block
//     matching alias. This matters in practice: on a machine with several
//     managed hosts it's common for the real login user and hostname to
//     differ from the alias (e.g. alias "legacy-node-1" resolving to
//     "legacy-node-1.lan" as user "mediumroast"), and the Deno wizard's
//     underlying ssh2 library doesn't read ssh_config at all — so this is
//     Phase 1 deliberately doing better than the tool it runs alongside,
//     not just mirroring it.
//  2. Explicit port/user arguments, if non-zero/non-empty, override
//     whatever ssh_config resolved (an explicit caller wins).
//  3. sshDefaults.ts-style fallback for anything ssh_config didn't specify:
//     port 22, user = $USER or "ubuntu", identity files tried in order
//     id_ed25519, id_rsa, id_ecdsa.
//
// Auth is tried in order: an SSH agent (if SSH_AUTH_SOCK is set), then
// whichever identity files were resolved above. No password auth: the
// on-disk cluster config never stores credentials (paths.ts /
// configLoader.ts), and Phase 1 doesn't introduce any (CLAUDE.md:
// "Passwords never written to disk").
func NewClient(alias string, port int, user string) (*Client, error) {
	resolved := resolveSSHConfig(alias)

	hostname := resolved.hostname
	if hostname == "" {
		hostname = alias
	}
	if port == 0 {
		port = resolved.port
	}
	if user == "" {
		user = resolved.user
	}

	authMethods, err := buildAuthMethods(resolved.identityFiles)
	if err != nil {
		return nil, err
	}
	if len(authMethods) == 0 {
		return nil, fmt.Errorf("no SSH auth method available for %s (no agent, no usable key)", alias)
	}

	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            authMethods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // matches existing wizard behavior (no known_hosts management); status/read-only tool
		Timeout:         DefaultTimeout,
	}

	addr := net.JoinHostPort(hostname, strconv.Itoa(port))
	sshClient, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s@%s (alias %s): %w", user, addr, alias, err)
	}

	return &Client{Host: alias, Port: port, User: user, client: sshClient}, nil
}

type resolvedHost struct {
	hostname      string
	port          int
	user          string
	identityFiles []string
}

// resolveSSHConfig reads ~/.ssh/config (and system ssh_config) for alias,
// filling in sshDefaults.ts-style defaults for anything left unset.
func resolveSSHConfig(alias string) resolvedHost {
	r := resolvedHost{port: 22, user: defaultUsername()}

	if hostname, err := ssh_config.GetStrict(alias, "HostName"); err == nil && hostname != "" {
		r.hostname = hostname
	}
	if userCfg, err := ssh_config.GetStrict(alias, "User"); err == nil && userCfg != "" {
		r.user = userCfg
	}
	if portCfg, err := ssh_config.GetStrict(alias, "Port"); err == nil && portCfg != "" {
		if p, err := strconv.Atoi(portCfg); err == nil {
			r.port = p
		}
	}
	// ssh_config's Get/GetAll fall back to the library's own built-in
	// default (historically "~/.ssh/identity", an SSH-1-era path almost
	// nobody has) when a Host block doesn't set IdentityFile explicitly —
	// there is no way to ask "was this actually configured?" separately
	// from "give me the resolved value." So: collect whatever it returns,
	// then keep only the paths that exist on disk. If that leaves nothing
	// (the common case — no IdentityFile line in ~/.ssh/config at all),
	// fall through to the sshDefaults.ts-style default list below.
	if identities, err := ssh_config.GetAllStrict(alias, "IdentityFile"); err == nil {
		for _, id := range identities {
			path := expandHome(id)
			if _, statErr := os.Stat(path); statErr == nil {
				r.identityFiles = append(r.identityFiles, path)
			}
		}
	}

	if len(r.identityFiles) == 0 {
		home, err := os.UserHomeDir()
		if err == nil {
			for _, name := range sshKeyFilenames {
				r.identityFiles = append(r.identityFiles, filepath.Join(home, ".ssh", name))
			}
		}
	}

	return r
}

func expandHome(path string) string {
	if len(path) >= 2 && path[:2] == "~/" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func defaultUsername() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "ubuntu"
}

// buildAuthMethods collects usable signers and returns them as a *single*
// ssh.PublicKeys AuthMethod, agent identities first, then identityFiles in
// order. This deliberately avoids one AuthMethod per key: some SSH servers
// (confirmed against this project's real nodes) apply a strict
// per-connection auth-attempt limit that counts every offered key,
// including ones from a method that turns out to have nothing to offer —
// so an SSH agent with zero loaded identities occupying the first "slot"
// is enough to exhaust the budget before the real key file ever gets
// tried. Only adding a method when it actually has something to offer,
// and bundling everything into one publickey exchange, sidesteps that.
func buildAuthMethods(identityFiles []string) ([]ssh.AuthMethod, error) {
	var signers []ssh.Signer

	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		if conn, err := net.Dial("unix", sock); err == nil {
			if agentSigners, err := agent.NewClient(conn).Signers(); err == nil {
				signers = append(signers, agentSigners...)
			}
		}
	}

	for _, keyPath := range identityFiles {
		key, err := os.ReadFile(keyPath)
		if err != nil {
			continue // key file doesn't exist, skip — matches findAvailableSSHKeys()
		}
		signer, err := ssh.ParsePrivateKey(key)
		if err != nil {
			continue // unparsable/passphrase-protected key, skip rather than fail the whole client
		}
		signers = append(signers, signer)
	}

	if len(signers) == 0 {
		return nil, nil
	}
	return []ssh.AuthMethod{ssh.PublicKeys(signers...)}, nil
}

// JSONAPI runs `docker exec garage /garage json-api <verb>` with no
// payload and returns its raw stdout. A hard timeout bounds the call so a
// dead node can't hang the caller (docs/plans/PHASE_1_GARAGE_INSTALLER.md §5).
func (c *Client) JSONAPI(ctx context.Context, verb string) ([]byte, error) {
	return c.Run(ctx, c.DockerCommand("exec garage /garage json-api "+verb))
}

// JSONAPIWithPayload runs `docker exec garage /garage json-api <verb>
// <payload>` and returns its raw stdout. payload must already be valid
// JSON (garage.Client is responsible for marshaling it — this layer just
// transports bytes). The payload is shell-quoted before being placed in
// the remote command string: Run sends a full command line to the
// remote shell, and payload values ultimately come from user-typed
// bucket/key names (Phase 2's create flows), so this has to be robust
// against arbitrary characters, not just the trusted fixed strings
// Phase 1 ever sent.
func (c *Client) JSONAPIWithPayload(ctx context.Context, verb string, payload []byte) ([]byte, error) {
	return c.Run(ctx, c.DockerCommand("exec garage /garage json-api "+verb+" "+shellQuoteSingle(string(payload))))
}

// ShellQuote is shellQuoteSingle for callers outside this package that
// build remote command lines (internal/install).
func ShellQuote(s string) string { return shellQuoteSingle(s) }

// shellQuoteSingle wraps s in single quotes for safe inclusion in a POSIX
// shell command line, escaping any literal single quotes it contains
// using the standard '\” technique (close the quote, emit an escaped
// quote, reopen the quote).
func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Run executes command on the remote host and returns combined stdout.
// Stderr is discarded on success (garage's CLI logs connection-handshake
// noise to stderr even on success — see the real captures in
// docs/plans/PHASE_1_GARAGE_INSTALLER.md §1) but included in the error on failure.
func (c *Client) Run(ctx context.Context, command string) ([]byte, error) {
	return c.run(ctx, command, nil)
}

// RunInput is Run with stdin. Installer uses it to write files whose
// contents include secrets (garage.toml): stdin never shows up in the
// remote process list or shell history, unlike a command-line argument.
func (c *Client) RunInput(ctx context.Context, command string, stdin []byte) ([]byte, error) {
	return c.run(ctx, command, stdin)
}

// Dial opens a TCP connection from the remote host to addr, tunnelled
// through this SSH connection (like `ssh -L`). The installer's smoke test
// uses it to reach Garage's S3 port as 127.0.0.1 on the node, so it works
// even when that port isn't reachable from the operator's machine.
func (c *Client) Dial(network, addr string) (net.Conn, error) {
	if c.client == nil {
		return nil, fmt.Errorf("ssh client for %s is not connected", c.Host)
	}
	return c.client.Dial(network, addr)
}

// RemoteIP is the IP address this connection actually reached (after
// ~/.ssh/config and DNS/MagicDNS resolution).
func (c *Client) RemoteIP() string {
	if c.client == nil {
		return ""
	}
	if tcp, ok := c.client.RemoteAddr().(*net.TCPAddr); ok {
		return tcp.IP.String()
	}
	host, _, _ := net.SplitHostPort(c.client.RemoteAddr().String())
	return host
}

func (c *Client) run(ctx context.Context, command string, stdin []byte) ([]byte, error) {
	if c.client == nil {
		return nil, fmt.Errorf("ssh client for %s is not connected", c.Host)
	}

	session, err := c.client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("opening session to %s: %w", c.Host, err)
	}
	defer session.Close()

	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	if stdin != nil {
		session.Stdin = bytes.NewReader(stdin)
	}

	deadline := DefaultTimeout
	if dl, ok := ctx.Deadline(); ok {
		if d := time.Until(dl); d > 0 {
			deadline = d
		}
	}

	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()

	select {
	case err := <-done:
		if err != nil {
			return nil, fmt.Errorf("running %q on %s: %w (stderr: %s)", command, c.Host, err, stderr.String())
		}
		return stdout.Bytes(), nil
	case <-time.After(deadline):
		_ = session.Signal(ssh.SIGKILL)
		return nil, fmt.Errorf("running %q on %s: timed out after %s", command, c.Host, deadline)
	case <-ctx.Done():
		_ = session.Signal(ssh.SIGKILL)
		return nil, fmt.Errorf("running %q on %s: %w", command, c.Host, ctx.Err())
	}
}

// Close closes the underlying SSH connection.
func (c *Client) Close() error {
	if c.client == nil {
		return nil
	}
	return c.client.Close()
}

// Reconnect closes any existing connection and dials fresh, keeping the
// same host/port/user. Used when a poll cycle detects a connection-level
// failure (docs/plans/PHASE_1_GARAGE_INSTALLER.md §5: "attempt one reconnect on the
// next poll tick").
func (c *Client) Reconnect() error {
	if c.client != nil {
		_ = c.client.Close()
	}
	fresh, err := NewClient(c.Host, c.Port, c.User) // DockerBin/DockerHost stay on c
	if err != nil {
		c.client = nil
		return err
	}
	c.client = fresh.client
	return nil
}
