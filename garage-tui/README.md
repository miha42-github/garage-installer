# garage-tui

One Go binary that **installs, monitors, manages and uninstalls** Garage
clusters over SSH. It is a separate Go module, written in
[Bubble Tea](https://github.com/charmbracelet/bubbletea), and has no
runtime dependencies. For why it's Go and not another Deno UI, see
[`../NEW_TUI_PLAN.md`](../docs/plans/archive/NEW_TUI_PLAN.md).

garage-tui is this repository's tool; the Deno wizard one level up is retired.
Clusters of one to three nodes, on Ubuntu Linux (Docker) or macOS (Colima). For
an overview and quick start, see the [main README](../README.md).

## What it does

Run `garage-tui` with no arguments to open the shell: a menu beside a
content pane.

| Section | What it does |
|---|---|
| **Clusters** | Picks the cluster that Monitor, Manage and Uninstall work on. These are the clusters garage-tui installed or adopted (`~/.garage-installer/clusters/<name>.json`), plus the wizard's cluster (`~/.garage-installer/config.json`, shown as `legacy`). |
| **Install** | Installs Garage on one or two nodes: SSH and user checks, pre-install checks, then compose up and layout. The checks run one at a time, and if a check fails it shows the fix. |
| **Monitor** | Live health, from Garage's admin API and Prometheus `/metrics`, plus host stats. |
| **Manage** | Buckets and keys. |
| **Maintain** | Upgrade Garage, add a node, turn HTTPS on or off, adopt a wizard cluster. |
| **Uninstall** | Stops and removes a cluster that garage-tui installed, optionally deleting its data. |

### Install

- **Targets:**
  - Ubuntu Linux, with Docker (Engine or rootless).
  - macOS, with [Colima](https://github.com/abiosoft/colima) as the Docker engine.
- **Service user:** Garage runs as an unprivileged `garage` user on the node. The tool never uses sudo and never stores passwords. Login is by SSH key only.
- **Pre-install checks:**
  - OS;
  - Docker and Compose (the plugin or the standalone binary);
  - the Docker socket (Colima's on macOS);
  - free ports 3900–3903;
  - disk space;
  - on macOS, that Colima can write the work directory, and whether Colima starts at boot.
- **Versions:** Garage defaults to the **latest** `dxflrs/garage` release; `--version` pins one.
- **Capacity:** set it with `--capacity` (in GiB).
- **S3 region:** `us-east-1` by default, the AWS default that many S3 clients assume and some can't change. Set another with `--region` (or the S3 region field in the TUI). It is written to `garage.toml` as `s3_region` and saved in the cluster file. Clusters installed before this option, and the Deno wizard's, use `garage`. Every node of a cluster shares one region.
- **Container hostname:** the compose file sets `hostname:`, so Garage reports the node's name and not the container ID.
- **Resume:** the install writes a checkpoint after each step. Run it again to pick up where it stopped.
- **Your existing config:** the wizard's `config.json` is never modified. Each cluster gets its own file under `~/.garage-installer/clusters/`.

### Monitor

| Tab | Shows |
|---|---|
| **OVERVIEW** | Cluster health, quorum, partitions, and metric tiles with history (S3 requests, errors, latency, traffic, resync queue). |
| **NODES** | One card per node: SSH reachability, Garage's own view of the node, zone, version and storage. It also has an htop-style meter strip (described below). |
| **ACTIVITY** | S3 tables by endpoint and bucket, with sorting, filtering and pause. |

- **The meter strip on NODES:**
  - Linux: host CPU, memory, swap, disk I/O and network.
  - macOS: the Mac and the Colima VM, each labelled, plus the container's own figures.
- **The event log:** lists changes only:
  - a node becomes unreachable, or reachable again;
  - the admin API stops answering, or answers again;
  - a scrape fails;
  - Garage restarts;
  - resync failures, or the resync queue keeps growing;
  - a volume drops below 10 % free;
  - S3 errors start on an endpoint.

### Manage

| Tab | Actions |
|---|---|
| **BUCKETS** | Create and delete buckets. `[u]` is the guided "new bucket user" flow: it creates a key and grants it read+write on the selected bucket (never owner). |
| **KEYS** | Create and delete access keys. Grant or revoke a key's read+write on a bucket. |

A new key's secret is shown **once**, on its own screen, and is never
logged or saved. Garage's admin API has almost no guard against mistakes
(see [`docs/plans/PHASE_2_GARAGE_INSTALLER.md`](../docs/plans/PHASE_2_GARAGE_INSTALLER.md) §0).
Every change therefore needs a confirmation, and a delete needs you to
type the exact name.

### Maintain

Changes to an installed cluster, run by the same code as the commands below:
upgrade Garage, add a node (one to two, or two to three), turn HTTPS on or off,
and adopt a Deno wizard cluster. A change shows its plan and waits for the cluster name to be typed. An
unfinished one offers only resume or roll back. `m` returns to the menu and
leaves it running, `esc` twice interrupts it, and quitting while one runs takes
two presses.

### Uninstall

- Removes the container and the image, and frees the ports.
- The data is kept unless you type the cluster name to delete it. Deleting covers the objects, metadata, `garage.toml` and the compose file.
- The cluster file is archived (renamed with an `.uninstalled-<time>` suffix), not deleted.
- The `garage` user, and on macOS its Colima, are left in place.
- It only works on clusters that garage-tui installed. The `legacy` wizard cluster can't be uninstalled here.
- `garage-tui upgrade | add-node | adopt | tls
    Changes to an installed cluster; each has a section below.

garage-tui uninstall --silent` does the same without the TUI (see Commands).

## Preparing a node (one time, as an admin)

The Install screens start with the deployment type (1, 2 or 3 nodes) and then ask for each node. They show this checklist for Ubuntu or macOS (choose with `←`/`→` on the Node OS row), with your host, user and workstation key filled in. `ctrl+s` saves it to `~/.garage-installer/`, and `garage-tui node-setup` prints it without the TUI. After you connect, the next screen checks the node and points each failed check at the step that fixes it.

garage-tui connects as an unprivileged `garage` user, so that user has to
exist first. The full steps are in
[`docs/plans/PHASE_3_GARAGE_INSTALLER.md`](../docs/plans/PHASE_3_GARAGE_INSTALLER.md) §4. In
short:

- **Ubuntu:**
  - create `garage` (with `adduser --disabled-password`);
  - install your **workstation's** public key in its `authorized_keys`;
  - add it to the `docker` group.
- **macOS:**
  - create a standard (non-admin) `garage` user;
  - copy your **workstation's** public key to its `authorized_keys` (`scp`, then `sudo install`);
  - allow it in Remote Login;
  - as `garage`, run `colima start`. Docker Desktop's CLI works as the docker client.

The install's first checks confirm that key login works and that the user
has no admin rights. If a check fails, the tool shows the command that
fixes it.

## Running it

Download a binary from the
[latest release](https://github.com/miha42-github/garage-installer/releases/latest),
or build from source with Go 1.26 or newer:

```bash
go build -o garage-tui .
./garage-tui
```

On macOS, clear the quarantine flag on a downloaded binary:

```bash
xattr -d com.apple.quarantine garage-tui-macos-arm64 && chmod +x garage-tui-macos-arm64
```

### Commands

```text
garage-tui [-cluster NAME | -config FILE] [-interval 2s]
    Open the shell. With no flags, the legacy config.json cluster is
    selected if it exists.

garage-tui install
    Open the shell at Install.

garage-tui install --silent --host HOST [--user garage] [--cluster NAME]
                   [--workdir ~/garage] [--capacity 100] [--version latest]
                   [--region us-east-1] [--tls]
    Install one node, or two with --host twice, without the TUI. --tls turns
    on HTTPS afterwards (--tls-port, --tls-name). Run it again to resume.

garage-tui uninstall --silent --cluster NAME [--delete-data --confirm NAME]
    Stop and remove a cluster garage-tui installed, without the TUI. The data
    is kept unless you pass both --delete-data and --confirm NAME (the cluster
    name again). The cluster file is archived. Run it again after a failure to
    finish; after success it says the cluster is already uninstalled. Exit
    codes: 0 done, 1 failed, 2 refused (bad flags).

garage-tui node-setup --os ubuntu|macos --host HOST [--user garage] [--key FILE]
    Print the one-time checklist for preparing a node (the service user, your
    workstation's SSH key, Docker or Colima) with the host, user and key
    filled in. Nothing is run. The Install screen shows the same steps.

garage-tui monitor --json [-cluster NAME | -config FILE] [-i 2s] [-n 0]
    Print one JSON object per poll (metrics, rates, health). -n 0 runs
    until Ctrl+C.
```

`--host` can be a host name or an `~/.ssh/config` alias. SSH settings come
from `~/.ssh/config` first (Host aliases, HostName, User, Port,
IdentityFile). After that it uses the SSH agent, then
`~/.ssh/id_ed25519`, `id_rsa` or `id_ecdsa`. It never uses passwords.

### Keys

| Where | Keys |
|---|---|
| Menu | `↑`/`↓` or `j`/`k` to move · `Enter` to open · `q` to quit |
| Monitor / Manage | `←`/`→` or `Tab` to switch tab · number keys to jump to a tab · `Esc` to go back to the menu |
| OVERVIEW, NODES | `v` tile style · `w` history window · `+`/`-` poll interval (1–10 s) |
| ACTIVITY | `[`/`]` table · `s`/`S` sort · `/` filter · `f` filter on or off · `Space` pause |
| BUCKETS | `c` create · `d` delete · `u` new bucket user |
| KEYS | `c` create · `d` delete · `g` grant · `r` revoke |
| Dialogs | capture every key until `Enter` (confirm) or `Esc` (cancel) |

Filter examples: `Put` matches any text column containing "put";
`endpoint:=PutObject` is an exact match; `p95:>10ms req:>=1` compares
numbers in the column's units; `!bucket:tmp` negates. A space means AND
and a comma means OR.

### Installing two nodes

In the TUI, choose two nodes on the first screen. Headless, give `--host` twice:

```bash
garage-tui install --silent --host NODE1 --host NODE2 --capacity 10 [--version v2.1.0]
```

Both nodes must pass the checks before anything is written. Each gets its own
zone, so every object has a copy on both. Three nodes can't be installed yet.

### Adopting a Deno wizard cluster

```bash
garage-tui adopt --name NAME --user SERVICE_USER
```

Reads `~/.garage-installer/config.json` and each node's `garage.toml` and
compose file, checks that they agree with each other, and writes
`~/.garage-installer/clusters/NAME.json` (0600). The secrets come from the
nodes; it says so if `config.json` holds different ones. Nothing on a node changes and
`config.json` is left as it is. Uninstall is refused for adopted clusters.
`upgrade` accepts them and changes only the image tag.

### Upgrading Garage

```bash
garage-tui upgrade --cluster NAME [--version v2.6.0] [--one-node]
```

Moves a garage-tui cluster to a newer release of the same major version, one
node at a time: pull, record the contents and write a test object, sync tables,
then for each node stop, copy its metadata, change the image tag, start, and
wait until it is healthy and serves the test object. It shows the plan and asks
for the cluster's name first. In the TUI: Maintain.

- On two nodes, reads continue and **writes fail while a node restarts**.
- Run the same command again to resume. `--one-node` stops after one node.
- Garage 2.5 and later can't be downgraded in place. `--rollback` restores each
  upgraded node's metadata copy, only while the upgrade is unfinished. If every
  node was upgraded, writes made since are lost.

### Adding a node

```bash
garage-tui add-node --cluster NAME --host NEW_HOST [--user USER] [--workdir DIR]
garage-tui add-node --cluster NAME --rollback     # undo an unfinished run
```

Grows a cluster from one node to two, or two to three, keeping a copy of the data
on every node. Prepare the new node first (`node-setup`). It reads every node,
shows what will change and waits for the cluster name to be typed. In the TUI: Maintain.

**The service is down while it runs.** It raises `replication_factor`, which
Garage does not officially support on an existing cluster, so it stops every
node, copies each one's metadata, moves the old layout aside instead of deleting
it, and checks that buckets, keys and a test object survived. Rerun the same
command to resume. `--rollback` works only while a run is unfinished.

Writes are refused for the whole run: every access key loses write permission
and gets it back once the checks pass, or on rollback. Reads work except while
the nodes are stopped. The new node gets a short `rpc_timeout_msec` while it
joins, so it fetches its copy after about a minute instead of ten.

With three nodes, reads and writes continue with any one node down. For an
adopted cluster the new node gets a copy of the existing compose file, so it
must be Linux if that file uses host networking.

Uninstall, in the TUI or with `uninstall --silent`, works through every node of a
cluster. A node that can't be reached is left alone and reported; run it again
once the node is back. The cluster file is moved aside only when every node is
done.

### HTTPS

Turn it on at install (`--tls` with `install --silent`, or the HTTPS setting on
the TUI's settings screen), or afterwards:

```bash
garage-tui tls enable --cluster NAME [--port 3443] [--name EXTRA]...
garage-tui tls disable --cluster NAME
```

Garage doesn't serve HTTPS, so `enable` runs a Caddy proxy on each node, in its
own compose project (`<workdir>/tls`). Garage isn't restarted or changed, and
port 3900 stays open without encryption. In the TUI: Maintain.

The certificates come from a private authority created on this computer, in
`~/.garage-installer/tls/NAME/`; its key never leaves it. Clients must trust
`ca.crt` there, and use path-style addressing. `enable` prints the AWS CLI and
Java settings, then checks each node by writing and reading an object over HTTPS
from this computer. Run it again to renew certificates (valid 825 days), or after
adding a node.

## Building for distribution

```bash
make build-all   # dist/garage-tui-{linux-x64,linux-arm64,macos-x64,macos-arm64,windows-x64.exe}
```

Releases are built by `.github/workflows/release.yml` when a `v*` tag is pushed,
with `CGO_ENABLED=0 go build -trimpath -ldflags='-s -w'`.

## Testing

```bash
make test        # go test ./... -race
```

- **`internal/garage`, `internal/metrics`, `internal/hoststats`,
  `internal/install`:** these parse real output captured from live
  clusters and hosts (`testdata/`). Node IDs, IPs and host names are
  scrubbed. Shapes are never guessed by hand.
- **`internal/sshexec`:** tests run against an in-process SSH server,
  including failure cases (non-zero exit, malformed output, timeout).
- **`internal/tui`:** `Update`/`View` are driven with synthetic message
  sequences, plus a full-lifecycle `teatest` run. These are what catch
  rendering regressions.
- **Live tests:** opt-in tests against a real host
  (`GARAGE_TUI_LIVE_*`, for example
  `GARAGE_TUI_LIVE_PLATFORM=darwin`). They are skipped by default.

Installs, uninstalls and bucket/key changes were also checked by hand
against real nodes, using the compiled binary. The test log for each stage
is in [`docs/plans/PHASE_3_GARAGE_INSTALLER.md`](../docs/plans/PHASE_3_GARAGE_INSTALLER.md) §12.

## Plans

| Doc | Covers |
|---|---|
| [`docs/plans/PHASE_1_GARAGE_INSTALLER.md`](../docs/plans/PHASE_1_GARAGE_INSTALLER.md) | Status dashboard |
| [`docs/plans/PHASE_2_GARAGE_INSTALLER.md`](../docs/plans/PHASE_2_GARAGE_INSTALLER.md) | Bucket/key administration |
| [`docs/plans/PHASE_3_GARAGE_INSTALLER.md`](../docs/plans/PHASE_3_GARAGE_INSTALLER.md) | Platform-independent install: one to three nodes, upgrades, adoption and HTTPS; §12 is the test log |
| [`docs/plans/PHASE_4_GARAGE_INSTALLER.md`](../docs/plans/PHASE_4_GARAGE_INSTALLER.md) | Monitoring v2: metrics, host stats, ACTIVITY, events |
