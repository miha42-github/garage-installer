# Garage Cluster Installer

**garage-tui** deploys and runs small [Garage](https://garagehq.deuxfleurs.fr/)
S3-compatible object storage clusters, for **development and lab use**. It is
one Go binary that works over SSH: install, monitor, manage buckets and keys,
turn on HTTPS, upgrade, grow and uninstall, from a terminal UI or the command
line.

> ⚠️ **Not for production.** One- and two-node clusters have no fault
> tolerance. For production, run at least 3 nodes in different locations.

> The original **Deno wizard is retired**: no further releases or fixes. See
> [Coming from the Deno wizard](#coming-from-the-deno-wizard).

## Cluster shapes

| Nodes | Copies of each object | With one node down | How to get it |
|---|---|---|---|
| 1 | 1 | Nothing works | `install` |
| 2 | 2 | Reads work, writes fail | `install` with two hosts, or `add-node` |
| 3 | 3 | Reads and writes work | `add-node` to a two-node cluster |

Nodes run Ubuntu Linux (Docker) or macOS (Colima).

## Get it

Download a binary from the
[latest release](https://github.com/miha42-github/garage-installer/releases/latest):
`garage-tui-` followed by `linux-x64`, `linux-arm64`, `macos-arm64`,
`macos-x64` or `windows-x64.exe`. For example, on macOS with Apple silicon:

```bash
curl -LO https://github.com/miha42-github/garage-installer/releases/latest/download/garage-tui-macos-arm64
```

```bash
xattr -d com.apple.quarantine garage-tui-macos-arm64; chmod +x garage-tui-macos-arm64
```

```bash
./garage-tui-macos-arm64
```

Or build it from source with Go 1.26 or newer:

```bash
cd garage-tui && go build -o garage-tui . && ./garage-tui
```

The examples below call the binary `garage-tui`.

## Quick start

### 1. Prepare each node (once, as an admin)

Garage runs as an unprivileged service user (`garage` by default) that you can
reach with an SSH key. garage-tui never uses sudo or passwords, so this part is
yours. Print the exact steps for a node:

```bash
garage-tui node-setup --os ubuntu --host NODE
```

Use `--os macos` for a Mac, where that user also needs its own running Colima.
Nothing starts Colima at boot, so after a reboot run `colima start` as that
user.

### 2. Install

Run `garage-tui` and choose **Install**, or:

```bash
garage-tui install --silent --host NODE1 --host NODE2 --cluster lab --capacity 10 --tls
```

Leave out the second `--host` for a single node, and `--tls` for plain HTTP
only. `--capacity` is the storage, in GiB, that each node offers (default 100).
The newest Garage release is used unless you pass `--version`.

### 3. Create a bucket and a key

```bash
garage-tui -cluster lab
```

Under **Manage**, create a bucket and use `u` to make a key for it. The secret
is shown once.

### 4. Use it

```bash
export AWS_ACCESS_KEY_ID=YOUR_KEY_ID AWS_SECRET_ACCESS_KEY=YOUR_SECRET
```

```bash
aws --region us-east-1 --endpoint-url http://NODE1:3900 s3 ls
```

Clients must use **path-style** addressing. Name the region (`us-east-1` unless
you chose another): a different default in your AWS profile is refused.

## HTTPS

```bash
garage-tui tls enable --cluster lab
```

This adds a small proxy on port **3443** to every node, without restarting
Garage. Certificates come from a private authority created on your computer, so
each client has to trust `~/.garage-installer/tls/lab/ca.crt`:

```bash
aws --region us-east-1 --endpoint-url https://NODE1:3443 --ca-bundle ~/.garage-installer/tls/lab/ca.crt s3 ls
```

For Java, add the authority to a copy of the trust store; `tls enable` prints
the commands. Run it again to renew certificates (valid 825 days), and after
adding a node. Port 3900 stays open without encryption: restrict it with a
firewall if that matters.

## Running a cluster

| Task | TUI | Command |
|---|---|---|
| Health, metrics, host stats, S3 activity | Monitor | `monitor --json` |
| Buckets and keys | Manage | |
| Upgrade Garage, one node at a time | Maintain | `upgrade --cluster NAME` |
| Add a node | Maintain | `add-node --cluster NAME --host HOST` |
| Turn HTTPS on or off | Maintain | `tls enable` / `tls disable` |
| Remove the cluster | Uninstall | `uninstall --silent --cluster NAME` |

Changes to an installed cluster show their plan first and wait for you to type
the cluster name.

- **Upgrade** stays within one major version. On two nodes, writes fail while a
  node restarts. Garage 2.5 and later can't be downgraded in place.
- **Add a node takes the service down** while it runs. It raises the number of
  copies, which Garage doesn't officially support on an existing cluster, so
  back up first.
- **Uninstall** keeps the data unless you ask for it to be deleted.

More: [`docs/`](docs/README.md). Every flag and key:
[`garage-tui/README.md`](garage-tui/README.md).

## Coming from the Deno wizard

garage-tui can monitor and manage a wizard cluster as it is (it appears as
`legacy`). To upgrade it, extend it or add HTTPS, adopt it first:

```bash
garage-tui adopt --name NAME --user SERVICE_USER
```

This writes a cluster file on your computer from what the nodes report. Nothing
on the nodes changes, and the wizard's `config.json` is left alone.

**One gap:** garage-tui doesn't uninstall an adopted cluster. Remove one by
hand (`docker compose down` in its work directory on each node), or with the
wizard's last release,
[v0.1.2](https://github.com/miha42-github/garage-installer/releases/tag/v0.1.2),
if you haven't upgraded or extended it. The wizard's source is still in `src/`
and its guides in the
[v0.1.2 tag](https://github.com/miha42-github/garage-installer/tree/v0.1.2/docs).

## What is on a node

One `dxflrs/garage` container named `garage`, run from the work directory
(`~/garage` by default) holding `docker-compose.yml`, `garage.toml`, `data/`
and `meta/`. With HTTPS, a second container, `garage-tls`, runs from `tls/`
inside it.

| Port | Use |
|---|---|
| 3900 | S3 API |
| 3443 | S3 API over HTTPS (if turned on) |
| 3901 | Between nodes (encrypted by Garage) |
| 3902 | S3 website hosting |
| 3903 | Admin API and metrics |

The admin API listens on every interface **without HTTPS**, so restrict it with
a firewall.

## On your computer

Everything is under `~/.garage-installer/`: one file per cluster in `clusters/`
(it holds the admin token; mode 0600) and the certificate authorities in `tls/`.
Secrets are sent to nodes over SSH, and new access-key secrets are shown once
and never saved.

## What has been tested

On real machines, by hand:

- single-node install on Ubuntu and macOS;
- two-node install on macOS, including with HTTPS, and AWS CLI upload and
  download over it;
- upgrade from 2.1.0 to 2.6.0 on two macOS nodes and on two Ubuntu nodes;
- growing one node to two on macOS, and two to three (a rehearsal and an
  adopted Ubuntu cluster).

Not yet tested: HTTPS on Linux, on a single node or on an adopted cluster;
`tls disable`; rootless Docker; and Java clients.

## Development

```bash
cd garage-tui && make test
```

Releases are built from a `v*` tag. Plans and test logs are in
`PHASE_1…4_GARAGE_INSTALLER.md`, the roadmap in [`docs/plans/ROADMAP.md`](docs/plans/ROADMAP.md), and
history in [`CHANGELOG.md`](CHANGELOG.md).

## Credits

[Garage](https://garagehq.deuxfleurs.fr) is by Deuxfleurs, licensed under
AGPLv3. Report problems with these tools in
[issues](https://github.com/miha42-github/garage-installer/issues).
