# Phase 3 Implementation Plan — Platform-Independent Install (Ubuntu + macOS, 1/2/3 nodes)

**Scope of this document:** Phase 3 moves **installation** into `garage-tui`. It installs Garage in **Docker** (Ubuntu) or **Docker via Colima** (macOS), under a **dedicated unprivileged user**, as a **1-, 2- or 3-node** deployment. Work starts with a **single node**. Two and three nodes come later in this same phase, built on the single-node work.

**Assumption (decided):** Docker or Colima is **already installed**, and the service user can already run `docker` commands. The installer does not install, configure or start Docker. It **checks** that Docker is usable before installing anything (§6) and stops with a clear message if it isn't.

This replaces what [`PHASE_1_GARAGE_INSTALLER.md`](PHASE_1_GARAGE_INSTALLER.md) §8 planned for Phase 3 (config view/edit plus the validation runner) and Phase 4 (install/uninstall, possibly wizard-only forever). Both are folded in here:
- Config viewing becomes part of the install flow and its summary screen.
- The S3 validation runner becomes the post-install smoke test (§7, step 8).
- Install moves into Go rather than staying wizard-only.

**Status:** plan only. Decisions D2–D4 are made (§3). Nothing is implemented yet. M0 checks have been run on linux-node only (§12). Every claim marked **[verify in M0]** is something I believe but have not yet confirmed for this setup. M0 exists to confirm them before any product code depends on them.

**Delivery order (decided).** The work is done in stages. Each stage is finished and reviewed before the next one starts (§10).

| Stage | Target | Priority |
|---|---|---|
| **A** | **Single node on Ubuntu: `linux-node`** (system Docker, over Tailscale) | **Urgent, first** |
| **B** | **Single node on macOS: `mac-node-1`** (Colima). Changes Stage A only where macOS forces it | **Urgent, second** |
| **C** | **Two nodes: `mac-node-1` + `mac-node-2`** (macOS/Colima) | After B |
| D | Three nodes | Not scheduled |

Anything marked *(Stage B)* or *(Stage C)* below is deliberately **not** built or tested during Stage A. Stage A builds only what linux-node needs. The code is laid out so macOS and multi-node can be added later without rework.

**Protecting the existing legacy-node-1/legacy-node-2 config (hard requirement).** `~/.garage-installer/config.json` holds the running legacy-node-1/legacy-node-2 cluster's `rpcSecret` and `adminToken`. Phase 3 never writes, moves or renames that file. §6.2 explains how this is enforced.

---

## 1. What changes from today's install

| | Today (Deno wizard) | Phase 3 (garage-tui) |
|---|---|---|
| Target OS | Ubuntu/Debian only. `checkOS()` reads `/etc/os-release`, so preflight fails on macOS | Ubuntu and macOS, detected with `uname -s` / `uname -m` |
| Docker | System Docker on Linux | Whatever is already installed: system Docker, rootless Docker, or Colima. It is detected, not chosen (§6) |
| Node count | 2 only (`replication_factor = 2`) | 1, 2 or 3 |
| Install user | Any SSH user with Docker access | A dedicated service user (e.g. `garage`) with Docker access and no `sudo`/`admin` rights |
| Garage process in the container | Non-root via `user: "<uid>:<gid>"` | Still non-root. How depends on the Docker type that was detected (§6.3) |
| Networking | `network_mode: host` | Published `ports:`. Under Colima, "host" networking means the VM, which the LAN can't reach (§6.3) |
| Docker found via | The default socket | Whatever `docker` resolves to for the service user over a non-interactive SSH session. The installer records the path and socket so garage-tui's existing tabs keep working (§6.2) |

Existing 2-node clusters (legacy-node-1/legacy-node-2) are **not migrated** and keep working unchanged.

---

## 2. Non-goals for Phase 3

- Installing, upgrading or configuring Docker or Colima. That is a prerequisite, and the installer only checks it.
- Migrating existing clusters.
- Adding or removing nodes in an existing cluster (going from 1 node to 3).
- Clusters with nodes on mixed platforms (macOS and Ubuntu in the same cluster). Revisit after 3-node works on each platform.
- TLS, reverse proxies, public DNS (`root_domain`).
- Editing a running cluster's config after install.
- Windows targets.
- Running `sudo`, or prompting for or storing any password. This is a project convention (`CLAUDE.md`), and it is why creating the user (§4) is a set of printed instructions.

---

## 3. Decisions

**Decided:**
- Docker or Colima is already installed and the service user can run it.
- Garage runs in Docker on both platforms.

**D2 — Decided: the installer is written in Go, in garage-tui.**
- garage-tui already has SSH and `~/.ssh/config` handling, the config loader, the Bubble Tea UI, and the json-api client.
- The Deno wizard stays as it is until Phase 3 covers 2 nodes. After that, whether to retire it is a separate decision.

**D3 — Decided: the installer always reaches a node over SSH, including the local machine.**
- A single node on the Mac you're sitting at is still installed over SSH, as `garage@localhost`. That way, whatever the service user's own Docker/Colima setup is gets exercised exactly as it will be used.

**D4 — Decided: test hosts.**
- **macOS:** `mac-node-1`, with Colima. Reached over the LAN as `mac-node-1.lan`, per the existing `~/.ssh/config` entry.
- **Ubuntu:** `linux-node`, with Docker. Reached over **Tailscale**.
- legacy-node-1 and legacy-node-2 are **not** used for Phase 3 testing. They already run Garage on 3900–3903 in a container named `garage`, and the §6.1 check 7 would stop the installer on them anyway.

What `linux-node` being on Tailscale means for the plan:
- **SSH.** There is no `linux-node` entry in `~/.ssh/config` today, so the name has to resolve through Tailscale's MagicDNS. The tool connects as `garage@linux-node`, and `~/.ssh/config` aliases keep working as they do now if you'd rather add one.
- **Tailscale SSH vs OpenSSH.** If `linux-node` has Tailscale SSH turned on, Tailscale handles port 22 itself. It authorizes by tailnet identity and ACLs and ignores `~/.ssh/authorized_keys`. garage-tui's SSH client (`golang.org/x/crypto/ssh`) has never been tested against that. **[verify in M0: which SSH server answers on linux-node, and that garage-tui's key-based login works as the `garage` user]**. If it's Tailscale SSH, the §4.1 `authorized_keys` step is replaced by a tailnet ACL rule allowing your identity to log in as `garage`.
- **Addresses.** For a single node, `rpc_public_addr` can be any address the node itself can reach. For multi-node (Stage C/D), every node must reach every other node's port 3901. That means using Tailscale addresses (`100.x` or MagicDNS names) across the board, so that mac-node-1 (LAN) and linux-node (tailnet) don't end up reachable on different networks. This only matters if a later cluster mixes them, which §2 rules out for now.
- **Firewall.** Tailscale traffic arrives on the `tailscale0` interface. If ufw is active on linux-node, the §4.1 rule becomes `sudo ufw allow in on tailscale0 to any port 3900:3903 proto tcp` rather than a LAN CIDR. Tailnet ACLs must also allow those ports.

---

## 4. Step 1 — Create the unprivileged service user (admin, one time per host)

The tool's first screen shows these commands with the user name filled in (default `garage`). You run them as an admin. The tool then **verifies** the result over SSH (§4.3), logged in as the new user.

The user ends up with:
- a home directory,
- SSH key login only,
- no `sudo` or `admin` rights,
- Docker access, which you set up using whatever your Docker installation already expects.

### 4.1 Ubuntu

```bash
sudo adduser --disabled-password --gecos "Garage service" garage
sudo install -d -m 700 -o garage -g garage /home/garage/.ssh
sudo install -m 600 -o garage -g garage ~/.ssh/id_ed25519.pub /home/garage/.ssh/authorized_keys

# Docker access: system Docker uses the docker group (as on legacy-node-1/legacy-node-2 today).
# For rootless Docker, follow your existing setup for this user instead.
sudo usermod -aG docker garage

# 2- and 3-node only, and only if ufw is active (use whichever matches how nodes reach each other)
sudo ufw allow from <lan-cidr> to any port 3900:3903 proto tcp
sudo ufw allow in on tailscale0 to any port 3900:3903 proto tcp   # Tailscale, e.g. linux-node
```

If the host uses **Tailscale SSH** rather than OpenSSH, `authorized_keys` isn't consulted. Allow login as `garage` in the tailnet ACL instead (§3, D4).

### 4.2 macOS

```bash
# Create a standard (non-admin) user. sysadminctl requires a password; "-password -"
# prompts for one interactively. The tool never sees it or uses it, because login is by SSH key.
sudo sysadminctl -addUser garage -fullName "Garage Service" -shell /bin/zsh -home /Users/garage -password -
sudo createhomedir -c -u garage
sudo dscl . create /Users/garage IsHidden 1

sudo install -d -m 700 -o garage -g staff /Users/garage/.ssh
```

Install the public key of the machine you run `garage-tui` **from**, not the node's own key. Run these on your workstation (the `~` is the workstation's; `-t` lets sudo ask for the password):

```bash
scp ~/.ssh/id_ed25519.pub <admin>@<node>:/tmp/garage-tui.pub
ssh -t <admin>@<node> "sudo install -m 600 -o garage -g staff /tmp/garage-tui.pub /Users/garage/.ssh/authorized_keys && rm /tmp/garage-tui.pub"
```

Then, back on the node:

```bash
# Remote Login must be on: System Settings → General → Sharing → Remote Login.
# If it's limited to specific users, add garage:
sudo dseditgroup -o edit -a garage -t user com.apple.access_ssh
```

Colima runs per user. The `garage` user therefore needs its own running Colima instance (`colima start`, run as `garage`), or some other way to reach a Docker daemon. Whether that instance survives a reboot depends on how you've set Colima up, and the tool checks it in §7 step 9; it does not manage it.

### 4.3 What the tool verifies about the user (over SSH, as the new user)

| Check | Ubuntu | macOS |
|---|---|---|
| Key login works | connects as `garage@host` | same |
| No admin rights | `id -Gn` contains none of `sudo`, `adm`, `wheel`, `root` | `id -Gn` contains none of `admin`, `wheel` |

Docker access is checked separately, in the pre-install checks (§6). If a check fails, the tool stops and shows the command from §4.1/§4.2 that fixes it.

---

## 5. Step 2 — Choose the deployment type

| Type | `replication_factor` | Survives a node going down? | Notes shown to the user |
|---|---|---|---|
| **1 node** | 1 | No. One disk means no redundancy. | "Development only. A failed disk loses data." |
| **2 nodes** | 2 | Reads yes, writes **no**. Seen live in this project: creating a bucket failed with a quorum error while legacy-node-2 was down. | "No fault tolerance for writes. Same as today's installer." |
| **3 nodes** | 3 | Yes, one node can be down. | The smallest setup with real fault tolerance. Put the nodes in separate zones if the hardware allows. |

`consistency_mode` stays at Garage's default (`consistent`). The node count can't be changed after install (§2), so the screen says the choice is final for this install. The **first implementation slice covers only the 1-node path**; the 2- and 3-node options are shown but disabled until Stage C (2 nodes) and Stage D (3 nodes).

---

## 6. Pre-install checks (Docker/Colima) and changes to the config file

### 6.1 Pre-install checks

These run over SSH as the service user, after step 2 and before anything is written to the node. Every check reports **pass**, **warn** or **fail**. Any fail blocks the install and shows what to do about it. The checks follow the same idea as `src/checks/system.ts` but work on both platforms.

| # | Check | How | Fail means |
|---|---|---|---|
| 1 | Platform | `uname -s`, `uname -m`: only `Linux`/`Darwin` × `x86_64`/`aarch64`/`arm64` are accepted. `/etc/os-release` is read for display only | Unsupported platform |
| 2 | `docker` CLI is found in a **non-interactive** SSH session | `command -v docker`. If that fails, try the usual locations: `/usr/bin`, `/usr/local/bin`, `/opt/homebrew/bin`. Record the absolute path | "Docker isn't on the PATH for SSH sessions." This is common on macOS, where Homebrew's `/opt/homebrew/bin` comes from the shell profile, which a non-interactive SSH session doesn't load **[verify in M0]** |
| 3 | Daemon reachable as this user | `docker info`. If it fails on macOS, try the Colima socket `unix://$HOME/.colima/default/docker.sock`. Record whichever socket worked as `dockerHost` | No running daemon reachable (Colima not started, or the user lacks access). The fix is shown for each case: start Colima as this user, or add the user to the docker group |
| 4 | Docker type (informational) | `docker info --format` output: `rootless` among the security options means rootless; a daemon name or context of `colima` means Colima; otherwise system Docker. Also record the daemon's OS/architecture | Never fails; the result shapes §6.3 |
| 5 | Compose available | `docker compose version`, or else `docker-compose --version` | Compose missing |
| 6 | Image available for this architecture | `docker manifest inspect dxflrs/garage:<version>` includes the daemon's platform (linux/arm64 under Colima on Apple Silicon was confirmed earlier this project) | No image for this platform, or no registry access |
| 7 | No existing Garage container | `docker ps -a --filter name=^garage$` is empty | A container called `garage` already exists. Stop: this is either an existing install or a name clash, and the tool never touches it |
| 8 | Ports 3900–3903 free on the **host** | `ss -ltn` on Linux, `lsof -nP -iTCP -sTCP:LISTEN` on macOS | Port in use |
| 9 | Disk space for the workdir | `df -Pk "$HOME"` (POSIX). Today's `df -BG` is GNU-only | Less than the configured capacity plus headroom |
| 10 | Workdir can be bind-mounted | Colima: the workdir must be under a path Colima mounts (by default `$HOME`) **[verify in M0: Colima's default mounts and whether they're writable]**. Docker on Linux: the workdir exists and the service user can write to it | Workdir isn't visible inside the VM, or isn't writable |
| 11 | Restarts after reboot (**warn only**) | Linux system Docker: `systemctl is-enabled docker`. Rootless: `loginctl show-user $USER -p Linger`. Colima: no reliable remote check, so the warning just reminds you that Colima must be started at boot for Garage to come back | Garage may not come back after a reboot. This doesn't block the install |

### 6.2 Config files: one per cluster, and the existing one is never touched

Today there is exactly one config file, `~/.garage-installer/config.json`. It belongs to the running legacy-node-1/legacy-node-2 cluster and holds that cluster's `rpcSecret` and `adminToken`. If those were lost, the cluster could no longer be administered from here. Phase 3 introduces more clusters (linux-node, then mac-node-1, then mac-node-1+mac-node-2), so each new cluster gets **its own file**:

```
~/.garage-installer/
  config.json                    ← legacy-node-1/legacy-node-2. READ-ONLY to Phase 3, forever.
  clusters/                      ← new, mode 0700
    linux-node.json           ← Stage A, mode 0600
    mac-node-1.json                ← Stage B
    mac-node.json                  ← Stage C (mac-node-1 + mac-node-2)
  state/
    linux-node.install.json   ← resumable install checkpoints (§7), per cluster
```

Rules, enforced in code and not by convention:
1. **`config.Save()` refuses to write the legacy `config.json` path** and returns an error. It does the same for any path outside `~/.garage-installer/clusters/`. This is a structural guard in the same spirit as Phase 2's `requireNonBlank`: no code path can overwrite the legacy-node-1/legacy-node-2 config, even by mistake. A unit test asserts it.
2. **A new install will not overwrite an existing cluster file.** The first write uses create-if-absent semantics (`O_CREATE|O_EXCL`). If `clusters/<name>.json` already exists, the install stops and asks for a different cluster name. Later updates to the *same* cluster's file (for example while resuming) write a temp file and rename it, with mode `0600`.
3. **The cluster name is chosen at install time.** It defaults to the host name (`linux-node`), must match `[a-z0-9-]+`, and becomes the file name.
4. **The legacy file is fingerprinted.** A live-test step in each stage records the SHA-256 of `config.json` before the install and checks it is unchanged afterwards.
5. **Safety backup already taken.** On 2026-12-07, before any Phase 3 work, `config.json` was copied to `~/.garage-installer/config.json.legacy1-legacy2.bak-2026-12-07` (mode `0600`, byte-identical). The existing `config.json.bak-test` was left alone.

Note, not acted on: the existing `config.json` has mode `0644`, so other local users on this Mac can read it, secrets included. `chmod 600 ~/.garage-installer/config.json` would fix that. That's your call: Phase 3 doesn't modify the file, not even its permissions.

**How garage-tui picks a cluster.**
- With no flags it behaves exactly as today and opens `config.json` (legacy-node-1/legacy-node-2).
- `-cluster linux-node` opens `clusters/linux-node.json`.
- The existing `-config <path>` still works for any file.
- A cluster picker screen is a later nicety and not needed for Stage A.

**Shape of a cluster file.** It's the same shape as today's file. New fields are optional and default to today's behavior, so `config.json` still loads unchanged. The values below are linux-node's, as found by the §12 checks:

```jsonc
{
  "clusterName": "linux-node",  // new
  "deploymentType": "single",      // new: "single" | "dual" | "triple"; absent means "dual"
  "nodes": [{
    "name": "linux-node",
    "host": "linux-node",
    "sshUser": "garage",           // new: the service user
    "platform": "linux",           // new: detected by check 1
    "arch": "amd64",               // new: detected by check 1, normalized to Docker naming (§12)
    "dockerKind": "system",        // new: "system" | "rootless" | "colima"; absent means "system"
    "dockerBin": "/usr/bin/docker",   // new, from check 2; absent means "docker"
    "dockerHost": "",                 // new, from check 3; empty means the default socket
    "workdir": "/home/garage/garage"  // new: compose, garage.toml, data and meta
  }],
  "cluster": { /* unchanged: rpcSecret, adminToken, ports, replicationFactor, … */ }
}
```

For a Colima node *(Stage B)*, `dockerBin`/`dockerHost` will typically be `/opt/homebrew/bin/docker` and `unix:///Users/garage/.colima/default/docker.sock`.

Every remote docker command, including garage-tui's existing `docker exec garage /garage json-api …`, becomes `DOCKER_HOST=<dockerHost> <dockerBin> …` when those fields are set. That one change lets the OVERVIEW, NODES, BUCKETS and KEYS tabs work on the new nodes.

### 6.3 Compose file

```yaml
services:
  garage:
    image: dxflrs/garage:${GARAGE_VERSION}
    container_name: garage
    restart: unless-stopped
    user: "${UID}:${GID}"          # system Docker only, as today; omitted for rootless (see below)
    ports:
      - "3900:3900"   # S3
      - "3901:3901"   # RPC between nodes
      - "3902:3902"   # S3 web
      - "3903:3903"   # admin + /metrics
    volumes:
      - ./garage.toml:/etc/garage.toml:ro
      - ./meta:/var/lib/garage/meta
      - ./data:/var/lib/garage/data
    environment:
      - RUST_LOG=garage=info
```

**Keeping Garage non-root in the container** depends on the Docker type found by check 4:
- **System Docker:** `user: "<uid>:<gid>"` of the service user, exactly as today. Garage runs as that user and its files are owned by it.
- **Rootless Docker:** **no** `user:` line. Container root already *is* the service user on the host. Setting `user:` would map to a subordinate UID such as 100999, which the service user couldn't read or back up.
- **Colima:** `user: "<uid>:<gid>"` of the service user. **[verify in M0: whether files written through Colima's `virtiofs`/`sshfs` mounts end up owned by the macOS user either way, and whether a mismatched UID inside the VM causes permission errors on the data directory.]**

**`ports:` instead of `network_mode: host`:** under Colima, host networking means the VM's network, which the LAN can't reach. Published ports work the same way on every Docker type, so one template covers all three.
- `rpc_public_addr` must be the address of the **machine**, not of the container or VM.
- **[verify in M0]** Whether Colima's forwarded ports listen on the Mac's LAN interfaces or only on `127.0.0.1`. This doesn't matter for a single node used locally. It decides how multi-node macOS (Stage C) works: it may need Colima started with `--network-address`, which is your Colima setup to change, not the tool's.

---

## 7. The single-node install flow (after steps 1 and 2)

Each step saves a checkpoint to `~/.garage-installer/state/<cluster>.install.json` (§6.2), so a failed or interrupted install can resume. Ctrl+C stops cleanly at the current step.

1. **Choose the node.** Enter an SSH host or alias and the service user (default `garage`).
2. **Verify the user** (§4.3).
3. **Pre-install checks** (§6.1). All fails must be fixed before continuing; warnings are shown and acknowledged.
4. **Settings:** workdir (default `~/garage`), capacity, ports, Garage version. Defaults are prefilled and shown together on one screen.
5. **Write the config and start Garage:**
   - Generate `rpc_secret`, `admin_token` and `metrics_token` locally with `crypto/rand`.
   - Write `garage.toml` with mode `0600`. It is today's template from `src/garage/cluster.ts` with `replication_factor = 1`, plus `metrics_token`, and no `bootstrap_peers` for a single node.
   - Write the §6.3 compose file, then run `docker compose pull && docker compose up -d` using the recorded `dockerBin`/`dockerHost`.
   - Secrets are never logged. They are shown only once, on the summary screen.
6. **Wait for Garage to come up.** Poll `json-api GetClusterStatus` until the node reports up, with a timeout. On failure, show the last lines of `docker logs garage`, truncated the same way as Phase 2's event log.
7. **Assign the layout:** one node in zone `dc1` with the chosen capacity, via `json-api UpdateClusterLayout` and then `ApplyClusterLayout` **[verify in M0: exact payloads, taken from the OpenAPI spec and not by probing a live cluster with guessed payloads, which is the mistake §0 of the Phase 2 plan records]**. Then wait for `GetClusterHealth` to report healthy.
8. **Smoke test** (this replaces the old validation runner):
   - Create a throwaway bucket `garage-tui-selftest-<timestamp>` and a key using the guarded Phase 2 client.
   - Put, get and delete one object over the published S3 port.
   - Delete the key and the bucket.
   - Report each step. If any step fails, clean up anyway and show what was left behind.
9. **Reboot check** (optional, offered rather than forced). Reboot the node, then confirm Garage is healthy again. Whether this passes depends on your Docker/Colima starting at boot (§6.1 check 11) and on the container's `restart: unless-stopped`.
10. **Save and summarize.**
    - Write `~/.garage-installer/clusters/<cluster>.json` (§6.2: create-only, `0600`, never `config.json`). Confirm `config.json`'s SHA-256 is unchanged.
    - Show the S3 endpoint, region, admin token (once) and the workdir.
    - Offer to switch straight to the OVERVIEW tab.

**Uninstall** (single node):
1. Run `docker compose down`.
2. Remove the image.
3. Delete the workdir's `data`/`meta` only after a **type-to-confirm** that matches the node name. This is the same safety pattern as Phase 2's deletes.
4. Rename the cluster file to `clusters/<cluster>.json.uninstalled-<date>`, without deleting it: it is the only copy of that cluster's secrets. Never touch `config.json`.

Docker, Colima and the service user are never touched. The screen shows the admin commands to remove the user (`deluser --remove-home garage` / `sysadminctl -deleteUser garage`).

---

## 8. 2-node *(Stage C: mac-node-1 + mac-node-2)* and 3-node *(Stage D, not scheduled)*

These reuse §7 with these differences:
- Steps 1–5 run once per node. Each node needs its own §4 user and passes the §6.1 checks.
- `rpc_public_addr` is set to each machine's LAN address (`mac-node-1.lan`/`mac-node-2.lan` for Stage C).
- All nodes share the same `rpc_secret`.
- `bootstrap_peers` lists the other nodes, as the current template does.
- Step 7 connects the nodes and assigns all of them in one layout change. For 3 nodes the zones can be configured (default: one zone each).
- An extra pre-install check: the RPC port (3901) on each node is reachable from the others. This is where ufw, the macOS firewall or Colima's localhost-only forwarding (§6.3) would show up as problems.
- Health means every node is up and every partition has quorum.

---

## 9. Architecture additions in `garage-tui`

```
internal/
  install/
    platform.go      detect OS/arch; per-platform commands (df, port check)
    dockercheck.go   §6.1 checks 2–7 and 10–11; detects dockerBin/dockerHost/dockerKind
    preflight.go     runs all §6.1 checks; returns []Check (pass/warn/fail + fix text)
    compose.go       garage.toml + compose generation (ported from src/garage/cluster.ts, §6.3 changes)
    layout.go        UpdateClusterLayout/ApplyClusterLayout via the guarded client
    state.go         resumable checkpoints
    install.go       runs the steps in order; each step is an independently testable function
  sshexec/           every docker command uses the node's dockerBin/dockerHost
  tui/screens/
    install_*.go     one screen per step, the same pattern as the existing screens
```

- `install` has no Bubble Tea imports. The TUI calls it through `tea.Cmd`s, the same split as `garage`/`poller` today.
- Unit tests cover what can be tested without SSH: TOML and compose generation (golden files, one per Docker type), platform command selection, parsing of `df`/`ss`/`lsof`/`docker info` output (from real captured output on each platform), and state resume.
- Steps that need SSH are tested live on mac-node-1 and linux-node. This follows the project rule against mocking SSH or Docker.

---

## 10. Milestones

Each stage ends with a review by you before the next stage starts, the same review point as at the end of Phase 1 and Phase 2. **Every stage's live test** also checks that `~/.garage-installer/config.json` (legacy-node-1/legacy-node-2) has the same SHA-256 before and after, and that the legacy-node-1/legacy-node-2 cluster still shows healthy in garage-tui with no flags.

### Stage A: single node on Ubuntu, `linux-node` (urgent, first)

| # | Milestone | Done when |
|---|---|---|
| **A0** | M0 checks for linux-node. **Done 2026-12-07** (§12). Remaining: confirm the `UpdateClusterLayout`/`ApplyClusterLayout` payloads from the OpenAPI spec (docs only, no live probing). | Payloads written into §12. |
| **A1** | Per-cluster config (§6.2): `clusters/` directory, `Save()` with the legacy-path and outside-`clusters/` refusals plus create-only on first write, the `-cluster` flag, the new node fields, `dockerBin`/`dockerHost`-aware docker commands. | Unit tests prove `Save()` refuses `config.json` and won't overwrite an existing cluster file. `config.json` still loads unchanged. garage-tui with no flags still shows legacy-node-1/legacy-node-2 healthy. |
| **A2** | Pre-install checks (§6.1), Linux paths only: platform with architecture-name mapping (§12), docker CLI/daemon/type, compose (plugin first), image manifest, existing container, ports (`ss`), disk, workdir, boot. Plus the user check (§4.3). | All pass on linux-node. Fail cases triggered at least once where it's safe and read-only (for example, pointing at a port that's in use, or a nonexistent docker path). |
| **A3** | Install screens: user, deployment type (only 1 node enabled), settings, pre-install results, cluster name. | linux-node reaches "ready to install". |
| **A4** | Single-node install end to end on linux-node (§7 steps 5–10): toml + compose (`user: "1004:1004"`, published ports), layout, health, smoke test, writing the cluster file, resume after Ctrl+C. | Healthy, smoke test passes, `garage-tui -cluster linux-node` shows the node and BUCKETS/KEYS work, `docker top garage` shows uid 1004 (not root), resume works, `config.json` unchanged. |
| **A5** | Single-node uninstall on linux-node. | Container and image gone; data kept unless the type-to-confirm is completed; the cluster file is renamed, not deleted; `config.json` unchanged. Then reinstall once, to prove uninstall leaves a clean host. |

**Review point: end of Stage A.**

### Stage B: single node on macOS, `mac-node-1` (urgent, second)

| # | Milestone | Done when |
|---|---|---|
| **B0** | M0 checks for mac-node-1. You create the `garage` user (§4.2) and its Colima first. Then confirm every remaining **[verify in M0]**: the PATH and socket in a non-interactive SSH session, file ownership through Colima's mounts, writable mounts, and whether Colima's forwarded ports reach the LAN. Capture `docker info` for test fixtures. | Findings in §12; plan corrected before B1. |
| **B1** | macOS branches of the pre-install checks: `lsof` port check, `dockerBin`/`dockerHost` discovery, Colima detection, mount check, reboot warning. | All pass on mac-node-1. |
| **B2** | Single-node install and uninstall on mac-node-1 (repeat A4/A5 there). | Same acceptance as A4/A5, on mac-node-1. |

**Review point: end of Stage B.** After this, the single-node install is complete on both platforms.

### Stage C: two nodes, `mac-node-1` + `mac-node-2`

| # | Milestone | Done when |
|---|---|---|
| **C0** | Set up mac-node-2 as in B0, and check that port 3901 is reachable between the two Macs. | Findings in §12. |
| **C1** | 2-node install (§8): shared secret, peers, both nodes assigned in one layout change, RPC reachability check. | Healthy; smoke test passes; with one node stopped, reads still work and writes fail, observed and reported to you. |

### Stage D: three nodes (not scheduled)

Cluster stays writable with any one node stopped. Planned only once Stage C is done.

---

## 11. Risks

- **A non-interactive SSH session's PATH and socket on macOS** (§6.1 checks 2–3) are the most likely first-run failure. Detecting and recording `dockerBin`/`dockerHost` is meant to handle it, but B0 needs to confirm it against a real Colima user.
- **File ownership through Colima's mounts** (§6.3) is the least certain part of keeping Garage non-root on macOS.
- **Colima's port forwarding to the LAN** may only listen on localhost. That affects only multi-node macOS, but it's worth learning in B0 rather than at Stage C.
- **Coming back after a reboot depends on your Docker/Colima setup**, which the tool deliberately doesn't manage. It warns (check 11) and offers a reboot test (step 9), but can't fix this itself.
- **The Deno wizard and garage-tui overlap** while both can install. That ends once the 2-node path (Stage C) is done and you decide whether to retire the Deno install flow.
- **The Deno wizard can still overwrite `config.json`.** Its own install flow writes that path. Running a fresh `deno task dev` install while legacy-node-1/legacy-node-2 matters would replace those keys. Phase 3 can't guard against that, because it's the Deno code path, not garage-tui. The 2026-12-07 backup (§6.2) covers it for now.

---

## 12. M0 findings

### linux-node (Ubuntu): 2026-12-07

All checks were run read-only over SSH as `garage`. Nothing was written to the host, and no image was pulled.

| Item | Result |
|---|---|
| Service user | `garage`, uid/gid 1004. Groups: `garage`, `users`, `docker`. No `sudo`/`adm`. Created by you per §4.1 |
| SSH server | **OpenSSH** (`OpenSSH_9.6p1 Ubuntu-3ubuntu13.20`), not Tailscale SSH, so the `authorized_keys` route in §4.1 applies unchanged. Public-key auth only in practice (the server also offers `password`, but the user has none) |
| Name resolution | `linux-node` resolves via MagicDNS to `100.100.195.11`. There is no `~/.ssh/config` entry and none is needed |
| garage-tui's Go SSH client | **Works** as `garage@linux-node` with no config entry (`sshexec.NewClient` + `Run`, temporary probe test, since removed) |
| 1 Platform | `Linux` / `x86_64`, Ubuntu 24.04.5 LTS |
| 2 `docker` CLI in a non-interactive session | `/usr/bin/docker`, on the default PATH |
| 3 Daemon | Reachable. Docker 29.10.1, `linux/x86_64`, default context, `DOCKER_HOST` unset |
| 4 Docker type | **system** (security options: apparmor, seccomp, cgroupns; no `rootless`). §6.3 therefore uses `user: "1004:1004"` |
| 5 Compose | `docker compose` v5.8.1. There is no standalone `docker-compose`, so the tool must use the plugin form |
| 6 Image | `dxflrs/garage:v2.1.0` manifest includes `linux/amd64` |
| 7 Existing `garage` container | None. No containers running at all |
| 8 Ports 3900–3903 | Free |
| 9 Disk | `$HOME` is on its own volume (`/dev/sdb`, mounted at `/home`), about 1.6 TiB free |
| 10 Workdir | `/home/garage` writable. `~/garage` doesn't exist yet |
| 11 Boot | `docker` and `containerd` both `enabled` |
| Firewall | ufw inactive |

**Plan corrections from linux-node:**
- `uname -m` reports `x86_64`, but Docker manifests say `amd64` (and `aarch64` vs `arm64`). Check 6 needs an explicit architecture-name mapping and must not compare the strings directly.
- Docker's own `{{.Architecture}}` also reports `x86_64`, so the same mapping applies to check 4's output.
- `docker-compose` (v1) is absent here, as it is on any current Docker install. Keep the fallback, but prefer and test the `docker compose` plugin form first.

### mac-node-1 (macOS), preliminary: 2026-12-07

These checks ran read-only over SSH as **`admin`**, the admin user who owns the existing Colima, because the `garage` user doesn't exist yet. Redo them as `garage` once it does (B0).

| Item | Result |
|---|---|
| Platform | macOS 26.5.1, Darwin 25.5.0, `arm64` (Apple M4 Max, 16 cores, 128 GiB) |
| Users | `admin` (uid 501) is the only account with uid ≥ 500, and it's in `admin`. **There is no `garage` user yet**, so §4.2 still needs doing |
| SSH | Remote Login is limited to the `com.apple.access_ssh` group, so the `dseditgroup` line in §4.2 is required. The remote login shell is zsh |
| B0 follow-up (2026-12-08) | `garage` user created. §4.2 originally installed `~/.ssh/id_ed25519.pub` **from the node**, which is the node's key, not the workstation's, so login failed until the workstation key was copied over. §4.2 is now fixed. `colima start` over SSH also needs `PATH=/opt/homebrew/bin:/usr/local/bin:$PATH` (colima calls `limactl`, and checks for `docker`) |
| 2 `docker` CLI | **`/usr/local/bin/docker`**, a symlink into Docker Desktop (`/Applications/Docker.app`, installed alongside Colima). Neither `/usr/local/bin` nor `/opt/homebrew/bin` is on the PATH in a non-interactive SSH session (confirmed; this was a [verify in M0] item). `/opt/homebrew/bin` has `colima` 0.10.3, `limactl` (Lima 2.3.0), a standalone `docker-compose` 5.7.0 and `docker-buildx`. `docker.lima` is Lima's wrapper for an instance named `docker`, unrelated to Colima |
| 3 Daemon | `admin`'s Colima `default` profile is running (Virtualization.framework, virtiofs, aarch64, 8 CPU / 32 GiB / 100 GiB). The socket is at `~/.colima/default/docker.sock`. **That VM already runs other people's workloads** (the zetaris and help-app stacks), which is another reason the `garage` user needs its own Colima instead of sharing this one |
| Docker inside the VM | `colima ssh -- docker …` works with no sudo, because the VM user is in the `docker` group. It runs Docker 29.5.2 on Ubuntu 24.04.4, aarch64, with Compose 5.1.4. `colima ssh` keeps arguments intact (spaces and quotes survive) and takes about 0.24 s |
| 10 Mounts | The Mac home directory is mounted **read-write over virtiofs at the same path** inside the VM (`/Users/admin`). `mounts: []` in colima.yaml means "default", which is home, writable. The VM's own `$HOME` is `/home/<user>.guest` |
| Host stats sources (Phase 4 M6) | `sysctl`, `vm_stat`, `netstat -ibn`, `route -n get default`, `iostat -Id` and `df` each take under 10 ms. `macmon` 0.11.0 is installed (`macmon pipe -s 1` takes about 0.8 s). `top -l 2 -s 1` takes about 1 s |

**Plan corrections so far:**
- **The `docker` CLI is a hard prerequisite on macOS.** `colima start` with the docker runtime refuses to run without one on the PATH ("dependency check failed for docker: docker not found", seen 2026-12-08 as `garage`, because the PATH lacked `/usr/local/bin`). So there's no `colima ssh -- docker` fallback. Check 2 already looks in `/usr/local/bin` and `/opt/homebrew/bin`. Its fix text for macOS: Docker Desktop's CLI or `brew install docker`. `colima start` over SSH needs `PATH=/opt/homebrew/bin:/usr/local/bin:$PATH`.
- **Docker Desktop and Colima on the same Mac:** on darwin, check 3 must try the Colima socket (`$HOME/.colima/default/docker.sock`) **before** the default one, so Garage can never land in Docker Desktop's VM by accident.

### mac-node-1 as `garage`: B0 done, 2026-12-08

| Item | Result |
|---|---|
| Service user | `garage`, uid 502, gid 20 (`staff`). Groups: staff, everyone, localaccounts, com.apple.access_ssh, a sharepoint group, _lpoperator. No `admin` ✅. Login shell zsh, so every SSH command runs under zsh |
| Colima | `garage`'s own `default` profile: 2 CPU / 2 GiB / 20 GiB, vz, virtiofs. Started over SSH with no desktop login (no Virtualization.framework problem) ✅. The docker context `colima` is current |
| Default socket | `/var/run/docker.sock` is a symlink to `admin`'s Docker Desktop socket (dead while Desktop isn't running). This confirms the darwin "Colima socket only" rule |
| Compose | `docker compose` is **not** available to `garage` (Desktop's plugin is linked only in `admin`'s `~/.docker/cli-plugins`). Standalone binaries exist: `/usr/local/bin/docker-compose` (Desktop, 5.1.3) and `/opt/homebrew/bin/docker-compose` (5.7.0). Neither is on the SSH PATH |
| File ownership through virtiofs | A container run as `--user 502:20` writing to a bind mount under `/Users/garage` creates files owned by 502:20, seen identically in the container and on the Mac ✅. `user: "<uid>:<gid>"` works under Colima |
| Mounts | `/Users/garage` is read-write over virtiofs inside the VM. Inside the VM, `garage` is uid 502, gid 1000, in `docker` |
| Published ports reach the LAN | Lima's SSH forwarder listened on `*:3999` and the workstation got HTTP 200 from `mac-node-1.lan:3999` ✅. **This answers the Stage C question: no `--network-address` is needed.** The macOS firewall didn't block it |
| Port listing | `lsof` as a normal user shows only that user's sockets. `netstat -an -p tcp` shows every listener (for example another user's `*.8000`), so check 8 uses netstat on macOS |
| Boot | `garage` has no LaunchAgents, and no LaunchDaemon mentions colima. Colima won't come back after a reboot (warning) |
| Disk | 357 GiB free on the Mac data volume |

### B1: macOS pre-install checks, 2026-12-08

`internal/install/preflight.go`:
- **Platform:** darwin/arm64 and darwin/amd64 are accepted, and the detail line shows `sw_vers -productVersion`.
- **Docker CLI:** `findBin` checks `command -v`, then `/usr/bin`, `/usr/local/bin` and `/opt/homebrew/bin`. On macOS the fix text names Docker Desktop's CLI or `brew install docker`.
- **Docker daemon:** on darwin, only `$HOME/.colima/default/docker.sock` is tried, and its kind is `colima`. If it isn't running, the check fails with the `colima start` command to run.
- **Docker Compose:** `detectCompose` (shared with uninstall) prefers the plugin and otherwise records the standalone binary's absolute path as `ComposeBin`, which `composeCmd` then uses. This fixed a latent bug: the fallback used to call a bare `docker-compose`.
- **Ports:** macOS uses `netstat -an -p tcp` (`listeningPortsDarwin`, golden-tested against a scrubbed mac-node-1 capture).
- **Workdir:** under Colima, the parent directory must also be writable inside the VM, checked with `colima ssh -- test -w`. The check says whether the directory is read-only or not mounted at all.
- **Boot:** passes if a LaunchDaemon mentions colima. Otherwise it warns, naming a LaunchAgent if one exists, since a LaunchAgent runs only at desktop login.
- Remote commands avoid globs, because zsh aborts the whole command on "no matches found".

**Acceptance:** `TestLivePreflight` against `garage@mac-node-1.lan` passes every check, with only the boot warning. `TestLivePreflightFailures` on mac-node-1 passes. linux-node's Linux results are unchanged.
- The `garage` user's Colima should be small (for example `colima start --cpu 2 --memory 2 --disk 20`), because the Mac already runs a large VM.

**Still open, not specific to a host:** the exact `UpdateClusterLayout`/`ApplyClusterLayout` payloads (from the OpenAPI spec). Also all of mac-node-1/Colima.

### B2: install on mac-node-1, 2026-12-08

`go run . install --silent --host mac-node-1 --user garage --capacity 10` installed Garage v2.6.0 (10 GiB, zone dc1). The smoke test passed and the config was saved to `clusters/mac-node-1.json`.
- **The first run failed at the image pull.** Colima writes `"credsStore": "osxkeychain"` into the service user's `~/.docker/config.json`. The helper (`docker-credential-osxkeychain`, from Docker Desktop) is in `/usr/local/bin`, which isn't on the SSH PATH. Fix: `sshexec.DockerEnv` puts an absolute docker or docker-compose binary's directory first on PATH, so credential helpers and plugins beside it are found. With no stored credentials, the helper answers "credentials not found" and the pull goes ahead anonymously, even without a desktop login. The re-run resumed at step 2.
- **Verified afterwards:** `monitor --json` reaches the admin API and /metrics through the SSH tunnel. S3 on `mac-node-1.lan:3900` answers from the LAN (403 without credentials, as expected). Host stats are skipped on darwin until Phase 4 M6.
- **Uninstall (A5 check), 2026-12-08**, run through the shell's Uninstall screen with the data deletion confirmed:
  - the container is gone and the image `dxflrs/garage:v2.6.0` was removed;
  - `/Users/garage/garage` was deleted and ports 3900–3903 are free;
  - the cluster file was renamed to `mac-node-1.json.uninstalled-2026-12-08T054507`;
  - `config.json` is unchanged;
  - Colima, Docker and the `garage` user were left alone.

  No reinstall was done here: Stage C's two-node install on a clean mac-node-1 proves that.

**Stage B is complete.**
