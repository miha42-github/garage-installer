# Phase 3 Implementation Plan — Platform-Independent Install (Ubuntu + macOS, 1/2/3 nodes)

**Scope of this document:** Phase 3 moves **installation** into `garage-tui`. It installs Garage in **Docker** (Ubuntu) or **Docker via Colima** (macOS), under a **dedicated unprivileged user**, as a **1-, 2- or 3-node** deployment. Work starts with a **single node**. Two and three nodes come later in this same phase, built on the single-node work.

**Assumption (decided):** Docker or Colima is **already installed**, and the service user can already run `docker` commands. The installer does not install, configure or start Docker. It **checks** that Docker is usable before installing anything (§6) and stops with a clear message if it isn't.

This replaces what [`PHASE_1_GARAGE_INSTALLER.md`](PHASE_1_GARAGE_INSTALLER.md) §8 planned for Phase 3 (config view/edit plus the validation runner) and Phase 4 (install/uninstall, possibly wizard-only forever). Both are folded in here:
- Config viewing becomes part of the install flow and its summary screen.
- The S3 validation runner becomes the post-install smoke test (§7, step 8).
- Install moves into Go rather than staying wizard-only.

**Status (2026-12-09):** Stages A and B (single node, Ubuntu and macOS) are done and released as v0.2.0. This revision plans **Stage C (two nodes on macOS)** and records the decisions that also change the single-node and three-node paths: availability wording (§13, D5–D6), S3 region chosen at install (D7), a headless uninstall (§7.1, D8), TLS for every node count (§14, D9) and Docker/Colima setup instructions for both platforms (§4.4). §15 lists, per decision, what changes for 1, 2 and 3 nodes. The rest of this document still describes the single-node work as it was planned; §12 has what was found building it. Every claim marked **[verify in M0]** is something I believe but have not yet confirmed for this setup. M0 exists to confirm them before any product code depends on them.

**Delivery order (decided).** The work is done in stages. Each stage is finished and reviewed before the next one starts (§10).

| Stage | Target | Priority |
|---|---|---|
| **A** | **Single node on Ubuntu: `linux-node`** (system Docker, over Tailscale) | **Urgent, first** |
| **B** | **Single node on macOS: `mac-node-1`** (Colima). Changes Stage A only where macOS forces it | **Urgent, second** |
| **C** | **Two nodes: `mac-node-1` + `mac-node-2`** (macOS/Colima), plus a headless uninstall, install-time region and TLS | **Next** (§10) |
| **D** | **Three nodes, by upgrading the existing legacy-node-1/legacy-node-2 cluster in place to Garage 2.6 and adding a third node.** First time garage-tui changes a running cluster (§16) | **Last**, after C |

Anything marked *(Stage B)* or *(Stage C)* below is deliberately **not** built or tested during Stage A. Stage A builds only what linux-node needs. The code is laid out so macOS and multi-node can be added later without rework.

**Protecting the existing legacy-node-1/legacy-node-2 config (hard requirement).** `~/.garage-installer/config.json` holds the running legacy-node-1/legacy-node-2 cluster's `rpcSecret` and `adminToken`. Phase 3 never writes, moves or renames that file. §6.2 explains how this is enforced. **Stage D (§16) works on that very cluster**, so the rule is kept and extended: garage-tui takes a verified backup of the file and of each node's metadata before changing anything, adopts the cluster through a **new** cluster file, and leaves `config.json` as it is.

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

Existing 2-node clusters (legacy-node-1/legacy-node-2) are not touched by Stages A–C and keep working unchanged. **Stage D upgrades and expands that cluster in place (§16, D10).**

---

## 2. Non-goals for Phase 3

- Installing, upgrading or configuring Docker or Colima. That is a prerequisite, and the installer only checks it.
- Migrating an existing cluster to a different layout or platform. (Upgrading one in place and adding a node are **in scope** from Stage D: §16.)
- Removing nodes from a cluster, and moving data between clusters.
- Clusters with nodes on mixed platforms (macOS and Ubuntu in the same cluster). Revisit after 3-node works on each platform.
- Public DNS and `root_domain` (virtual-hosted-style S3 URLs). TLS is **not** a non-goal any more: see §14.
- Editing a running cluster's config, **before Stage D**. Stages A–C only install and uninstall. From Stage D, changes to running clusters (upgrade, enable TLS, change settings, add a node) are in scope, under the safety rules in §16.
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

**D5 — Decided: describe availability and durability exactly, not as "lab only" (2026-12-09).**
- The old wording ("development and lab use only", "no fault tolerance") was too blunt. What we can honestly promise depends on the node count and is set by Garage's quorums (§13).
- Data is durable on the node's filesystem across a node going down or restarting, subject to the fsync setting (D6). That is true for 1, 2 and 3 nodes.
- **Single node:** reads and writes both fail while the node is down. **Two nodes:** writes fail while either node is down; reads continue on one node. **Three nodes:** writes continue with two nodes up and fail with one; reads continue down to two nodes by default.
- Every statement in the README, the TUI's deployment-type screen and the install summary uses the §13 wording.

**D6 — To decide: durability and read-availability settings (§13.3).**
- `metadata_fsync` and `data_fsync` (both default off in Garage): turn them on so acknowledged writes survive a crash or power loss, at some cost in speed. Proposed default: **on**.
- `consistency_mode` for three nodes: `consistent` (default; reads need 2 of 3) or `degraded` (reads work with 1 of 3, but read-after-write is no longer guaranteed). Proposed default: `consistent`, with `degraded` as an explicit choice.

**D7 — Decided: the S3 region is chosen at install, default `us-east-1` (2026-12-09).**
- Many S3 clients assume `us-east-1` and some, such as Zetaris, can't change it. Implemented for single-node installs as `--region` and a TUI field; it is written as `s3_region` in `garage.toml` and saved as `s3Region` in the cluster file.
- It is one value per cluster. All nodes get the same one, and it can't be changed per node.
- Clusters whose file has no `s3Region` (the Deno wizard's, and garage-tui installs from before this option) are treated as `garage`.

**D8 — Decided: uninstall must also run headless (2026-12-09).**
- `garage-tui uninstall --silent` mirrors `install --silent` (§7.1). It is needed for scripted teardown and for testing, and Stage C's two-node uninstall builds on it.

**D9 — Decided in principle, details open: TLS for 1-, 2- and 3-node clusters (§14).**
- Garage itself doesn't terminate TLS for S3 or the admin API, so TLS means a proxy in front of it, installed by garage-tui. Planned as an install option, built after the two-node install works (milestone C5).

**D10 — Decided: Stage D works on the existing 2-node cluster, and running clusters are in scope (2026-12-09).**
- Stage D is not a fresh 3-node install. It is: **upgrade the running legacy-node-1/legacy-node-2 cluster in place to Garage 2.6, then expand it from two nodes to three**. It comes last, after Stage C.
- So garage-tui will change running clusters: upgrades, lifecycle operations (stop, start, restart, version change), enabling TLS and adding a node. §16 sets the rules and the operations. Everything built in Stages A–C should be written so it can be reused for them.
- The running cluster holds real data and the keys in `config.json`. The safety rules in §16.1 apply from the first line of code, and every operation is rehearsed on the mac-node pair before it touches that cluster.

**D11 — Decided: the first three-node install is a trial on non-standard ports, next to the running cluster (2026-12-09).**
- Before touching the legacy cluster, Stage D does a **fresh three-node install on non-standard ports** on the same machines (the two legacy nodes plus the new third node). It proves basic install, uninstall, metrics and monitoring on three nodes without going near the running cluster's containers, ports or data.
- That needs **configurable ports and a configurable container name** (§16.6). Today the ports (3900–3903) and the container name `garage` are fixed, and the pre-install check refuses to continue when a container called `garage` exists, which is exactly what the legacy hosts have. Both are added in Stage C (C0d), so the two-node install gets them too.
- The trial is throwaway: it is uninstalled when done, and the legacy cluster is never part of it.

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
# the key of the machine you run garage-tui FROM, not the node's own: copy it
# over first (scp <workstation key>.pub <admin>@<node>:/tmp/garage-tui.pub), then
sudo install -m 600 -o garage -g garage /tmp/garage-tui.pub /home/garage/.ssh/authorized_keys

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

### 4.4 Docker (Ubuntu) and Docker + Colima (macOS) — one-time admin setup

garage-tui doesn't install Docker or Colima (§2), but it shows these steps, one set per platform, next to the user steps in §4.1/§4.2. Each row is the same job on both platforms. The pre-install checks (§6.1) then confirm the result.

| Step | Ubuntu (system Docker) | macOS (Colima) |
|---|---|---|
| 1. Install the engine, as the admin | `sudo apt install docker.io docker-compose-v2` (or Docker's own apt repository) | `brew install colima docker docker-compose` (as the admin user who owns Homebrew). The binaries land in `/opt/homebrew/bin`, readable by every user |
| 2. Let the service user use it | `sudo usermod -aG docker garage` (§4.1). Log in again for it to apply | Nothing to add to a group. The service user runs **its own** Colima (step 3), so it never shares the admin's VM or Docker Desktop |
| 3. Start it as the service user | Docker runs as a system service: `sudo systemctl enable --now docker` | Run once as `garage`, with Homebrew on the PATH: `PATH=/opt/homebrew/bin:/usr/local/bin:$PATH colima start --cpu 2 --memory 2 --disk 20`. The `docker` CLI must be on that PATH, from Homebrew or Docker Desktop's `/usr/local/bin/docker` |
| 4. Compose | The plugin (`docker compose`) comes with `docker-compose-v2` | The standalone `docker-compose` from Homebrew. garage-tui finds it by absolute path (§12, B1). To get the plugin form as well, link it into `~/.docker/cli-plugins/` as `garage` |
| 5. Come back after a reboot | Automatic: Docker is a system service, and the container has `restart: unless-stopped` | Not automatic. Colima has to be started at boot as `garage`: a **LaunchDaemon** with `UserName` set to `garage`, running `colima start --foreground` with `HOME` and `PATH` set. A LaunchAgent isn't enough, because it only runs after a desktop login. **[verify in C0c: the daemon starts the VM at boot with nobody logged in]** |
| 6. Check | `docker info` as `garage` | `colima status` and `docker context show` (should say `colima`) as `garage`, over SSH |
| 7. Firewall, for two or more nodes | `sudo ufw allow from <lan-cidr> to any port 3900:3903 proto tcp`, or the `tailscale0` form (§4.1) | Published ports already reach the LAN (§12, B0), and the macOS firewall didn't block them there. The Mac's firewall setting may differ, so the RPC check (§8) is what confirms it |

Sizing on macOS: keep the `garage` user's Colima small, because the Mac may already run a large VM for other work.

### 4.5 The install-instructions UX (gate for Stage C, milestone C0e)

What the Install screen does today falls short, and it matters most on macOS:
- It shows **Ubuntu commands only** (`adduser`, `usermod -aG docker`), before it knows which node you mean. There is nothing for macOS: no `sysadminctl`, Remote Login, Colima, Homebrew PATH or compose.
- The commands have a **`<your-key>.pub` placeholder** and never use the host or user you type. On macOS the right key is the workstation's, not the node's (this tripped up the mac-node-1 setup).
- **It says nothing about Docker beyond "must already be installed".**
- **Checks only run after you've filled in four screens,** so a missing prerequisite is found late.
- The deployment-type screen still says "Development only: a failed disk loses data" (D5 replaces that).

**Design to build in C0e** (to be confirmed with you before coding):
1. **Pick the node's OS first** (Ubuntu or macOS, one key), then show **one numbered checklist for that OS**, in the order of §4.1/§4.2/§4.4: user, key, Docker or Colima, compose, boot, firewall.
2. **Fill everything in.** The host and service user you entered appear in the commands. The tool finds the workstation's public key (`~/.ssh/*.pub`, preferring ed25519) and shows the real `scp`/`ssh -t` commands for it, so nothing is left to translate.
3. **Run the checks as soon as the host and user are entered,** before the settings screens. Each checklist item turns pass or fail as the §6.1 checks run, and the first failure shows the exact fix for that OS. The checks that exist already (user, no admin rights, Docker CLI and socket, compose, Colima mounts, boot) are reused, not rewritten.
4. **Copy-ready output.** `ctrl+s` saves the filled-in checklist as a text guide, `~/.garage-installer/node-setup-<host>-<os>.md`, for the admin to read and follow. It is a guide, not a script, because the steps run in different places (the workstation, the node as an admin, the node as the service user). garage-tui never runs it and never uses sudo. The same text is available without the TUI: `garage-tui node-setup --os macos --host <host> [--user garage]`.
5. **macOS specifics get their own lines,** each with the reason: Remote Login limited to a group; a non-interactive SSH session lacks Homebrew's PATH; Colima is per user, so the service user needs its own; the `docker` CLI is required for `colima start`; Colima doesn't restart after a reboot without a LaunchDaemon.
6. **Two nodes** (Stage C): the checklist runs for each node, side by side, with the RPC reachability check between them.
7. **The wording** of the deployment-type screen uses §13's text.

---

## 5. Step 2 — Choose the deployment type

| Type | `replication_factor` | Write / read quorum | With one node down | Data on disk | Text shown to the user |
|---|---|---|---|---|---|
| **1 node** | 1 | 1 / 1 | **Reads and writes fail** until the node is back | Intact on the node's disk when it returns. One disk, so no second copy if it is lost | "Single copy of your data. The service is unavailable while the node is down." |
| **2 nodes** | 2 | 2 / 1 | **Writes fail; reads continue** on the surviving node. Seen live in this project: creating a bucket failed with a quorum error while one node was down | Every object is on both nodes' disks | "Reads survive one node being down. Writes need both." |
| **3 nodes** | 3 | 2 / 2 (`consistent`) | **Reads and writes both continue.** With two nodes down, writes fail, and reads fail too in `consistent` mode | Every object is on all three disks | "Writes survive one node down; reads survive one down (`consistent`) or two (`degraded`)." |

§13 explains how these follow from Garage's quorum rules, D6 covers the two settings that change them, and C2 is the live failure test that confirms them.

`consistency_mode` stays at Garage's default (`consistent`) unless D6 changes it. The node count can't be changed after install (§2), so the screen says the choice is final for this install. The **first implementation slice covers only the 1-node path**; the 2- and 3-node options are shown but disabled until Stage C (2 nodes) and Stage D (3 nodes).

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
4. **Settings:** workdir (default `~/garage`), capacity, ports, Garage version, **S3 region (default `us-east-1`, D7)**. Defaults are prefilled and shown together on one screen.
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

### 7.1 Headless uninstall (D8)

```text
garage-tui uninstall --silent --cluster NAME [--delete-data --confirm NAME]
```

- **Same steps as the TUI's Uninstall screen,** run by the same `install.Uninstaller` code: compose down, remove the image, and only with data deletion, delete `data/`, `meta/`, `garage.toml` and the compose file. Then rename the cluster file to `<name>.json.uninstalled-<time>`. Progress lines go to stdout, in the style of `install --silent`.
- **Data is kept by default.** Deleting it takes **both** `--delete-data` and `--confirm NAME` where NAME is exactly the cluster name. This is the headless version of the type-to-confirm. A missing or wrong `--confirm` stops before anything is touched, with exit code 2.
- **Never works on the legacy cluster** (`config.json`), as in the TUI, and never touches `config.json`.
- **Idempotent and resumable:** a container, image or directory that is already gone counts as done. Running the same command again after a failure finishes the job.
- **Exit codes:** 0 done, 1 a step failed (it says which and what is left), 2 bad usage or a refused confirmation.
- **Two or more nodes** (Stage C): the same command works through every node in the cluster file, in order. A node that can't be reached is reported and left alone, the command exits 1, and rerunning it after the node is back finishes the job. The cluster file is renamed only when every node is done.

---

## 8. 2-node *(Stage C: mac-node-1 + mac-node-2)* and 3-node *(Stage D, not scheduled)*

These reuse §7 with these differences:
- Steps 1–5 run once per node. Each node needs its own §4 user and §4.4 Docker/Colima setup, and passes the §6.1 checks.
- `replication_factor` is 2 (Stage C) or 3 (Stage D). It is fixed for the life of the cluster (§2).
- `rpc_public_addr` is each machine's LAN address (`mac-node-1.lan` and `mac-node-2.lan` for Stage C).
- All nodes share the same `rpc_secret`, and the same `s3_region` (D7). Both are generated or chosen once per cluster, not per node.
- `bootstrap_peers` lists the other nodes, as the current template does.
- **Layout:** one layout change assigns every node. Stage C puts each node in its **own zone** (`dc1`, `dc2`) so that every object has a copy on each node. **[verify in C1: each partition has a copy on each node]**. For three nodes the zones are configurable, with one zone each by default.
- **Extra pre-install check:** port 3901 on each node is reachable from the others. This is where ufw, the macOS firewall or Colima's forwarding would show up.
- **Health means** every node is up and every partition has quorum.
- **Smoke test** runs through each node's S3 port as well as once through the cluster, so a node that is up but not serving S3 is caught.
- **Cluster file:** `deploymentType` is `dual` or `triple`, `nodes[]` has one entry per node, and `s3Region` and `replicationFactor` are cluster-wide.
- **Install order and partial failure:** nodes are installed one at a time and each saves its own checkpoint. If node 2 fails, node 1 stays running and the install resumes at node 2. Nothing is rolled back automatically.
- **Uninstall** is §7.1 across all nodes.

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
| **C0a** | **Headless uninstall** (§7.1, D8), single node first. **Implemented 2026-12-09; the live test on a node is still to run.** `uninstall --silent` with `--delete-data --confirm`. Tests for a refused confirmation, the legacy refusal and idempotence. | Live on `mac-node-1`: uninstall leaves a clean host, a rerun is a no-op, `config.json` unchanged. |
| **C0b** | Region housekeeping (D7). Commit the `--region` work. Backfill `s3Region` in an existing cluster file, after asking you (the file holds secrets). | Existing clusters read as `garage` until backfilled; new installs record the region. |
| **C0d** | **Configurable ports and container name** (D11, §16.6): `--ports`/`--port-offset` and `--container-name` (default `garage`), used by the compose file, `garage.toml`, every check, the smoke test, uninstall, monitoring and host stats. Defaults unchanged. | Install with an offset (for example +100) on `mac-node-1` beside a default-port install: both run, both show in garage-tui, uninstalling one leaves the other untouched. |
| **C0e** | **Install-instructions UX** (§4.5). **Built 2026-12-09: needs your review, and the macOS checklist followed on `mac-node-2`.** OS-specific checklist with the host, user and key filled in, early checks with per-OS fixes, a saved setup script, `node-setup` without the TUI, D5 wording on the type screen. **Gate:** done and reviewed by you before C0c and C1. | Ubuntu and macOS checklists both work end to end on a fresh node. You follow the macOS one on `mac-node-2` using nothing but the screen. |
| **C0c** | Set up `mac-node-2` as in B0, now using the §4.4 steps, and check that port 3901 is reachable both ways between the two Macs. Test the boot LaunchDaemon (§4.4 step 5) on one node. | Findings in §12; §4.4 corrected where reality differs. |
| **C1** | **Two-node install** (§8): shared secret and region, peers, both nodes assigned in one layout change (one zone each), RPC reachability check, per-node S3 smoke test, `deploymentType: dual`, resume after a failure on node 2. The install screen takes two nodes. Includes the D6 fsync settings. | Healthy; smoke test passes through both nodes; `garage-tui -cluster <name>` shows both nodes with host stats, and BUCKETS and KEYS work. |
| **C2** | **Failure test** (§13.4), run with your approval: stop one node, observe, start it again. | Reads continue and writes fail with one node down, as §13 says. Data intact afterwards. Results recorded in §12, and §5 and §13 corrected if Garage behaves differently. |
| **C3** | Two-node uninstall through the TUI and `uninstall --silent` (§7.1). | Both nodes clean; cluster file archived once; a rerun is a no-op; an unreachable node is reported and the rerun finishes after it returns. |
| **C4** | **Wording and docs** (D5): README, `garage-tui/README.md`, CLAUDE.md, the deployment-type screen and the install summary use §13's text. Removes the "lab use only" and "no fault tolerance" claims. | A grep for the old wording finds nothing. |
| **C5** | **TLS** (§14), designed once and built for the node counts we have: single node first, then two nodes. | `aws s3 ls` over HTTPS with a trusted CA works against both; plain HTTP is closed or redirected, as decided. |

**Review point: end of Stage C.** C4 doesn't need a second node and can go first.

### Stage D: upgrade the legacy cluster to 2.6, then add a third node (last)

The target is the running legacy-node-1/legacy-node-2 cluster. The first step is the three-node trial on non-standard ports (D0a), which leaves the running cluster alone. Each later step is rehearsed on the mac-node pair first (§16.5), and none starts without your approval.

| # | Milestone | Done when |
|---|---|---|
| **D0a** | **Three-node trial on non-standard ports** (D11): fresh install of a new cluster on the two legacy hosts plus the third node, using the C0d ports, container name and a separate workdir. Basic install, uninstall, metrics, monitoring, smoke test, and the failure test (§13.4) on this throwaway cluster. | Three nodes healthy beside the running legacy cluster; the legacy containers, ports and data are untouched (verified before and after); uninstall removes only the trial. |
| **D0** | **Read-only survey** of the legacy cluster: Garage version, layout and zones, `replication_factor`, data and metadata sizes, how the Deno wizard laid out compose and `garage.toml`, volumes, free disk, whether any backup exists. Nothing is written. | Findings in §12. The open questions in §16.4 each have an answer, or a decision for you. |
| **D1** | **Lifecycle foundation** (§16.2): backup (metadata snapshot plus config files), preview-then-confirm, one-node-at-a-time with a health gate, resumable checkpoints, a rollback path. Built and tested on the mac-node pair. | Version change (e.g. v2.1.0 → 2.6) and restart of a two-node mac cluster work with the backup and health gates; a deliberately failed step rolls back or resumes. |
| **D2** | **Adopt the legacy cluster** (§16.3): a new cluster file for it, `config.json` untouched and backed up, compose style preserved. | `garage-tui -cluster <name>` shows the same cluster as the no-flag default. `config.json` SHA-256 unchanged. |
| **D3** | **Upgrade legacy-node-1/legacy-node-2 to 2.6** in place, one node at a time. | Both nodes on 2.6, healthy, objects readable and writable, keys unchanged. Write downtime per node recorded (§16.4). |
| **D4** | **Add the third node** (§16.4): new node installed as in Stage C, joined to the running cluster and added to the layout, with data rebalanced. | Three nodes healthy; resync finished; the replication-factor decision (§16.4) carried out. |
| **D5** | Three-node failure test (§13.4) and the D6 `consistency_mode` choice. | Results in §12; §5 and §13 corrected if needed. |

What this stage changes in the code already written is in §15.

---

## 11. Risks

- **A non-interactive SSH session's PATH and socket on macOS** (§6.1 checks 2–3) are the most likely first-run failure. Detecting and recording `dockerBin`/`dockerHost` is meant to handle it, but B0 needs to confirm it against a real Colima user.
- **File ownership through Colima's mounts** (§6.3) is the least certain part of keeping Garage non-root on macOS.
- **Colima's port forwarding to the LAN** may only listen on localhost. That affects only multi-node macOS, but it's worth learning in B0 rather than at Stage C.
- **Coming back after a reboot depends on your Docker/Colima setup**, which the tool deliberately doesn't manage. It warns (check 11) and offers a reboot test (step 9), but can't fix this itself.
- **The Deno wizard and garage-tui overlap** while both can install. That ends once the 2-node path (Stage C) is done and you decide whether to retire the Deno install flow.
- **The trial shares hosts, disks and CPU with the running legacy cluster** (D0a). It must use its own container name, workdir, compose project and ports, check free disk first, and never run a command that matches the legacy container (`name=^garage$` filters, `docker compose` in the wrong directory). Compose project names are set explicitly so the two can't collide.
- **Stage D changes a running cluster with real data.** A bad upgrade or layout change can lose availability or data. §16.1's rules (verified backup, one node at a time, health gates, a rollback path, rehearsal on the mac pair first) are the mitigation, and none of them is optional.
- **A two-node cluster can't write while either node restarts.** A rolling upgrade therefore means a short write outage per node (§16.4). It must be announced and timed, not discovered.
- **The wizard's cluster isn't laid out like garage-tui's** (host networking, its own compose and paths). The tool has to work with that layout and not rewrite it (§16.3).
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

---

## 13. Availability and durability (D5, D6)

### 13.1 What the quorums mean

Garage stores every object on `replication_factor` nodes. A write succeeds when **write quorum** nodes have it, and a read succeeds when **read quorum** nodes answer. In `consistent` mode (Garage's default) the two are chosen so a read always sees the last write:

| Nodes | `replication_factor` | Write quorum | Read quorum | Up nodes needed to write | Up nodes needed to read |
|---|---|---|---|---|---|
| 1 | 1 | 1 | 1 | 1 | 1 |
| 2 | 2 | 2 | 1 | **2** | 1 |
| 3 | 3 | 2 | 2 | 2 | **2** |

**This corrects the three-node read claim in the draft requirements.** Reading with only one of three nodes up is not the default. In `consistent` mode three nodes need two up to read. Reads with one node up need `consistency_mode = "degraded"`, which lowers the read quorum to 1 and gives up the guarantee that a read sees the latest write (the write quorum stays 2). `dangerous` lowers both quorums to 1 and is not offered. The three-node figures match Garage's documentation. The two-node figures follow the same rule and are to be confirmed by the failure test (C2).

### 13.2 What this means for each deployment

| | One node down | Data on disk | Honest summary |
|---|---|---|---|
| **1 node** | Reads and writes fail until it returns | One copy, intact when it returns; lost if the disk is lost | Not available while down. Durable across restarts and crashes (D6) |
| **2 nodes** | Writes fail; reads continue | Two copies, one on each node's disk | Reads survive a node. Writes need both. Either disk alone holds all the data |
| **3 nodes** | Reads and writes continue. With two down, writes fail and (consistent mode) reads fail | Three copies | Survives one node down for both reads and writes |

Text for the README, the deployment-type screen and the install summary: *"This cluster keeps your data on the nodes' disks and keeps it through a node being down or restarted. With one node down: [reads and writes fail | writes fail, reads continue | reads and writes continue]."* The remaining honest limits are not about node count: no TLS yet (§14), no backups, and a single physical site.

### 13.3 Durability settings (D6, to decide)

- `metadata_fsync = true` and `data_fsync = true` make a write wait until it is on disk. Garage's defaults are `false`, which is faster but can lose recent writes, or damage the metadata database, on a power loss or hard crash. "The data stays durable on the filesystem after a node becomes inoperable" needs these on. The cost is write speed. **[verify in C1: both option names and their defaults, from the configuration reference of the Garage version installed]**
- `consistency_mode = "degraded"` for three nodes is the only way to read with a single node up (D6). Every node must share it.
- Both go in `garage.toml` at install time. Changing them later means editing every node's file and restarting every node, so they are install-time choices, like the region.

### 13.4 Failure test (C2, and Stage D)

Run only with your approval, because it stops a node. For each node count, on a scratch bucket: stop one node, try a read and a write, start it again, confirm the object written before is intact and that nothing was lost, and confirm the cluster heals (the resync queue drains). Stage D adds the two-nodes-down case. Record what happened in §12. If Garage differs from §13.1, correct §5, §13 and the user-facing text.

---

## 14. TLS for 1-, 2- and 3-node clusters (D9)

**What Garage does and doesn't do.** Garage's RPC traffic between nodes is already authenticated and encrypted with the cluster's `rpc_secret`. Its S3 API (3900), web (3902) and admin API (3903) are plain HTTP, and Garage doesn't terminate TLS itself, so HTTPS for clients and for the admin API means a TLS proxy in front. **[verify in C5: Garage's reverse-proxy documentation for the version installed]**

**Proposed design (to be confirmed in C5).**
- A TLS proxy container (Caddy is the leading candidate: small, one config file) runs beside Garage in the same compose project on each node. It listens on 443 for S3 and, optionally, on another port for the admin API, and forwards to Garage on the compose network.
- **Certificates.** The nodes are on a `.lan` or tailnet, so a public CA can't issue for them. garage-tui creates a small local CA for the cluster, issues each node's certificate from it, and shows you how to trust the CA on client machines. Certificates are stored with the secrets (mode 0600) and never logged. A certificate and key you supply (for example from an internal CA or Tailscale) is the alternative.
- **Plain ports.** S3 on 3900 stays for internal use and for the install's own smoke test. Whether it is also closed to the LAN once TLS is on is a C5 decision.
- **Clients.** The S3 endpoint becomes `https://<node>:443`. Clients need the CA (`--ca-bundle` for the AWS CLI). The install summary prints the endpoint and where the CA file is.
- **garage-tui's own connections** keep using SSH tunnels to the admin API, so monitoring and Manage don't depend on TLS.

**Per node count.** The design is the same for all three:
- **1 node:** one proxy, one certificate.
- **2 and 3 nodes:** one proxy and one certificate per node, all signed by the one cluster CA. Clients can use any node. Spreading clients across nodes (DNS round-robin or a load balancer) is out of scope here.

**Open questions for C5:** local CA versus a supplied certificate as the default; whether plain 3900 stays open to the LAN; and how an existing cluster gets TLS added. That is a lifecycle operation (§16.2), so it waits for the D1 foundation.

---

## 15. Where this changes the single-node and three-node paths

One list of what each decision touches beyond the two-node work. "Done" means in the code today (single node: v0.2.0, plus the `--region` work on the `feature/two-node` branch).

| Decision | Single node (Stages A/B) | Two nodes (Stage C) | Three nodes (Stage D) |
|---|---|---|---|
| **D5 wording** | **Changes.** README, `garage-tui/README.md`, CLAUDE.md, the install summary and the deployment-type screen swap "lab only / no fault tolerance" for §13's text (C4) | New text for two nodes | New text for three nodes |
| **D6 fsync** | **Changes.** The `garage.toml` template gains `metadata_fsync` and `data_fsync`. Existing single-node clusters keep their file until someone edits it | Same template | Same template |
| **D6 consistency mode** | No effect (quorums are 1/1) | No effect on the default quorums | **Adds** an install choice: `consistent` or `degraded` |
| **D7 region** | **Done** for new installs (`--region`, TUI field, `s3Region` in the cluster file). Older cluster files read as `garage`; backfilling needs your approval | Shared by both nodes | Shared by all three |
| **D8 headless uninstall** | **New** (`uninstall --silent`, C0a). The TUI's Uninstall screen is unchanged and uses the same code | Same command, loops over both nodes (§7.1) | Same, three nodes |
| **D9 TLS** | **Adds** an install option and a proxy in the compose file. TLS on an *already installed* single node is an "enable TLS" lifecycle operation (§16.2), built on the D1 foundation. Until then, only new installs get TLS | One proxy per node, one CA | Same. The legacy cluster gets TLS through the same lifecycle operation |
| **§4.4 setup text** | **Changes.** The Install screen's node-preparation help gets the Ubuntu and macOS columns | Shown once per node | Same |
| **Ports and container name (D11)** | **Changes.** Fixed 3900–3903 and `garage` become settings, saved in the cluster file (which already records ports). Defaults stay, so existing clusters are unaffected | Needed so two clusters, or a cluster and a trial, can share a host | Used by the three-node trial next to the legacy cluster (D0a) |
| **Lifecycle on running clusters (D10)** | **New.** Version change, restart, stop and start, enable TLS and change settings become operations on an installed single-node cluster, once D1 exists | Same, across both nodes, one at a time | **The legacy cluster is the target.** In-place upgrade to 2.6, then add a node, adopting its existing layout (§16) |
| **Settings and cluster file** | `deploymentType: single`, one node. Compose already sets `hostname:`, which avoids the container-ID-as-hostname problem | `deploymentType: dual`, two nodes, `replicationFactor: 2` | `triple`, `replicationFactor: 3`, zone choices |
| **Install flow code** | Single node assumed in places: `ClusterFile()` builds one node, and `RunSilent` takes one `--host` | **Changes.** Settings holds a node list; the checks, install and smoke test loop over nodes; `--host` repeats | Reuses Stage C's loop; adds zone assignment |
| **Monitoring** | The NODES tab pairs the one node with Garage's one status entry (a single-node special case) | Normal pairing by hostname; both nodes' host stats | Same |
| **Health meaning** | One node up, with quorum | Both up for writes; one up shows readable-but-not-writable | Two up is healthy for writes; one up is down for writes (reads only with `degraded`) |

The three-node column is the to-do list for Stage D, which targets the legacy cluster (§16). The single-node edits marked **Changes** are small, and they are placed in C0a–C5 so they land with the two-node work and not as separate releases.

---

## 16. Lifecycle management of running clusters (D10)

From Stage D, garage-tui changes clusters that are already running. That includes the legacy cluster that holds real data, so this section is the rulebook, written before any code for it.

### 16.1 Safety rules (all of them, for every operation)

1. **Survey first, read-only.** Look before changing anything: version, layout, replication factor, health, disk space, and what is on each node.
2. **A verified backup comes first.** For each node: a metadata snapshot (Garage's own snapshot command, **[verify in D0: name and availability in the running version]**) and a copy of `garage.toml` and the compose file. For the cluster: a copy of its config file, with a SHA-256 recorded before and after. The operation stops if a backup fails. Object data isn't copied: it is replicated, and the plan never deletes it.
3. **Show the plan, then ask.** Print exactly what will change on each node (image tag, config lines, layout change) and wait for a typed confirmation, the same pattern as the type-to-confirm on deletes. A `--silent` form needs an explicit `--yes-i-have-a-backup`-style flag, designed in D1.
4. **One node at a time, with a health gate.** Do one node, wait until the cluster reports healthy (every node up, quorum for every partition, resync queue drained or stable) and only then do the next. A failed gate stops the run and leaves the other nodes alone.
5. **Say what stops working.** Before a restart, say what the cluster can't do meanwhile. For two nodes, writes fail while either node is down (§13).
6. **Resumable and reversible.** Every step is checkpointed. Before changing a node, record the previous image tag and files so the step can be undone.
7. **Never lose the keys.** `config.json` is never written, moved or renamed (§6.2). Secrets are never logged or printed.
8. **Rehearse first.** Each operation is run on the mac-node pair (installed at an older version where that's the point) and succeeds there before it is allowed near the legacy cluster.

### 16.2 Operations

| Operation | What it does | First needed for |
|---|---|---|
| **Survey** | Read-only report of the cluster's state | D0 |
| **Backup** | Rule 2, on its own, runnable any time | D1 |
| **Change version** | Pull the new image, change the image tag in compose, `up -d`, health gate; roll back to the old tag if the gate fails | D3 (upgrade to 2.6) |
| **Restart / stop / start** | One node or the whole cluster, with rule 5's warning | D1 |
| **Change settings** | Edit `garage.toml` lines (fsync, consistency mode, region, TLS) and restart, node by node | After D1; includes enabling TLS (§14) |
| **Add a node** | §16.4 | D4 |

Each one is a function in `internal/install` (or a sibling package) with no Bubble Tea imports, used by both the TUI and a `--silent` command, as for install and uninstall.

### 16.3 Adopting the legacy cluster

- It was installed by the Deno wizard, so its compose file, paths and networking are the wizard's: host networking, `user: uid:gid`, paths from the wizard's prompts. **garage-tui adapts to that layout and does not convert it.** Changing the image tag is the only edit to its compose file; switching to published ports would be a separate, deliberate change.
- Adoption creates a **new** file, `clusters/<name>.json`, from what the cluster's own files and `config.json` say. That makes it appear in the cluster list like any other, which already works for the legacy entry today. `config.json` stays as is, and the old no-flag behaviour keeps working.
- Before D2, garage-tui has to learn the wizard's layout from the nodes themselves (D0), not assume it.

### 16.4 Open questions to answer before D3 and D4

These need answers from the running cluster's version and from Garage's documentation, **not from guesses or live experiments with made-up payloads**. D0 and the rehearsal on the mac pair settle them.
- **Upgrade path.** Is 2.1 → 2.6 a direct upgrade, or are there release-note steps (metadata format, layout version) in between? Do the two nodes need to run the same version at the same time, and for how long may they differ?
- **Write outage during a rolling restart.** With two nodes, writes fail while a node restarts. How long does each restart take on this hardware? Do we ask for a write-free window?
- **Replication factor when going from 2 to 3 nodes.** The existing cluster has `replication_factor = 2`. §13's three-node table assumes `replication_factor = 3`. **Adding a node doesn't raise the replication factor by itself.** A three-node cluster left at 2 still keeps two copies of each object, spread across three nodes, and its availability is different from §13.1's: an object whose two copies are on the nodes still up can be read and written, but one whose copy is on the down node can't be written. Garage's documentation has to say whether `replication_factor` can be raised on a running cluster, and how. **[verify in D0, from Garage's documentation for 2.6]** The answer decides whether §13's three-node numbers apply to this cluster at all, so it must be settled before D4. If it can't be raised safely, the options are to run three nodes at `replication_factor = 2`, or to stand up a new three-node cluster and copy the data across. That is your decision, with the facts in front of you.
- **Third node's platform and place.** Which machine is it, what OS, does it use the garage-tui layout or the wizard's, and does it reach the other two on port 3901?
- **Layout and zones.** The new node's zone and capacity, and how rebalancing is monitored and when it counts as done.
- **Rollback.** Garage may not run a newer version's metadata with the older binary. If it can't, rollback after the first node upgrade means restoring that node's snapshot, so the snapshot is not optional.

### 16.5 Rehearsal on the mac pair

**Decided 2026-12-09: upgrading the two-node mac cluster is the rehearsal for the legacy cluster.** The mac-node pair stands in for it: install it at an older version (for example v2.1.0, what the wizard installs by default) and run the upgrade to 2.6, restarts and settings changes on it. The third-node step needs a third machine. Options: a third service user with its own Colima on one of the Macs, linux-node (mixed platforms, which §2 rules out for production clusters but is fine for a throwaway rehearsal), or rehearsing only the add-node steps that don't need real hardware. **Decide this before D1.**

### 16.6 Non-standard ports and names (D11, C0d)

What is fixed today, and so has to become a setting:
- **Ports:** `install.Ports` (S3 3900, RPC 3901, web 3902, admin 3903) is used in about a dozen places: the `garage.toml` template, the compose `ports:` lines, the port-free check, the smoke test's tunnel, the install summaries, and `clusterconn`, which already reads the admin port from the cluster file. Plan: a `Ports` value in Settings, saved in the cluster file (the field exists), with `--port-offset N` as the simple form and individual flags as the override. All four must be free on the node, and RPC ports must be reachable between nodes.
- **Container name:** `garage` is in the compose file, the existing-container check, uninstall, and the host-stats collector. Plan: `containerName` in Settings and the cluster file, default `garage`; the existing-container check looks for **that** name only, so a legacy container called `garage` no longer blocks a trial named otherwise.
- **Workdir and compose project:** the trial uses its own workdir (for example `~/garage-trial`), and its compose project name is set explicitly, so neither `docker compose` runs nor volumes can collide with the legacy install.
- **Firewall:** the new ports need allowing on each node, as in §4.4 step 7.
- **Metrics and monitoring:** they already take the admin port from the cluster file, so a trial cluster is monitored like any other once its file records its ports.
- **Tests:** compose and `garage.toml` golden files with a non-default port set, port-check tests, and a live install with an offset beside a default-port install.

