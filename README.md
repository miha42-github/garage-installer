# Garage Cluster Installer

Tools for deploying and running small [Garage](https://garagehq.deuxfleurs.fr/)
S3-compatible object storage clusters for **development and lab use**.

> ⚠️ **Not for production.** One- and two-node clusters have no fault
> tolerance. For production, run at least 3 nodes in different locations.

**garage-tui** is the tool to use. It is one Go binary that installs,
monitors, manages and uninstalls clusters. It supports a **single node**
today, on Ubuntu Linux (Docker) or macOS (Colima), and two-node clusters
are next. Full docs: [`garage-tui/README.md`](garage-tui/README.md).

> **The Deno wizard is deprecated.** It is the original TypeScript
> installer for two-node Ubuntu/Debian clusters. It still works, and it
> stays in the repo until garage-tui can install two-node clusters and
> take over the clusters the wizard made, but it gets no new features:
> only fixes that keep existing clusters running. See
> [Legacy: Deno wizard](#legacy-deno-wizard-deprecated).

| | **garage-tui** (Go) | Deno wizard (deprecated) |
|---|---|---|
| Cluster shapes | **Single node** today; two nodes next | Two nodes |
| Node OS | Ubuntu Linux (Docker), macOS (Colima) | Ubuntu 20.04+ / Debian 11+ (Docker) |
| Runs as | An unprivileged `garage` service user | Your SSH user (in the `docker` group) |
| Garage version | Latest release by default | `v2.1.0` by default (configurable) |
| S3 region | `us-east-1` by default (`--region`) | `garage` |
| Monitoring | Health, Prometheus metrics, host stats, S3 activity, events | Health report |
| Buckets and keys | Create, delete, grant, revoke, guided bucket user | Interactive bucket/key admin |
| Binaries | [v0.2.0](https://github.com/miha42-github/garage-installer/releases/tag/v0.2.0) and later | [v0.1.2](https://github.com/miha42-github/garage-installer/releases/tag/v0.1.2) (last release) |

Both tools share `~/.garage-installer/`. garage-tui also monitors and
manages a cluster the wizard installed, shown in its cluster list as
`legacy`, and it never modifies the wizard's `config.json`.

## Quick start: garage-tui

```bash
# macOS on Apple silicon; see the release for Linux, Intel Mac and Windows builds
curl -LO https://github.com/miha42-github/garage-installer/releases/latest/download/garage-tui-macos-arm64
xattr -d com.apple.quarantine garage-tui-macos-arm64; chmod +x garage-tui-macos-arm64
./garage-tui-macos-arm64
```

Before you install on a node, create an unprivileged `garage` user on it,
with your workstation's SSH key. On macOS, that user also needs its own
running Colima. The steps are in
[`garage-tui/README.md`](garage-tui/README.md#preparing-a-node-one-time-as-an-admin).
After that, choose **Install** in the menu, or run it without the TUI:

```bash
./garage-tui-macos-arm64 install --silent --host <node> --capacity 10
```

## What gets installed

On each node, both tools run one `dxflrs/garage` container, named
`garage`, from a work directory:

```
~/garage/
├── docker-compose.yml
├── garage.toml      # mounted read-only
├── data/            # objects   (garage-tui; the wizard asks where)
└── meta/            # metadata  (garage-tui; the wizard asks where)
```

The networking differs between the tools:
- **The wizard** uses host networking. The container runs as your user's uid:gid.
- **garage-tui** publishes the ports, because under Colima and rootless Docker "host" isn't the machine's network. With system Docker the container runs as `garage`'s uid:gid. Under rootless Docker, container root is already the `garage` user.

| Port | Use |
|---|---|
| 3900 | S3 API |
| 3901 | RPC (between nodes) |
| 3902 | S3 website hosting |
| 3903 | Admin API and Prometheus `/metrics` |

The admin API (3903) listens on every interface, so restrict it with
firewall rules.

## Using the cluster

```bash
aws configure set aws_access_key_id YOUR_ACCESS_KEY
aws configure set aws_secret_access_key YOUR_SECRET_KEY
aws configure set default.region us-east-1   # "garage" for wizard clusters and older garage-tui installs
aws configure set default.s3.addressing_style path

aws s3 mb s3://my-bucket --endpoint-url http://NODE_IP:3900
aws s3 cp test.txt s3://my-bucket/ --endpoint-url http://NODE_IP:3900
```

To get access keys, create a key in garage-tui's **Manage** section (or use
the wizard's bucket admin). The secret is shown once.

More docs and examples:
- [AWS CLI configuration](docs/aws-cli-configuration.md)
- [Node.js + Express integration](docs/nodejs-express-integration.md)
- [`examples/`](examples/)

Day-2 commands on a node:

```bash
ssh <user>@<node> "docker exec garage /garage status"
ssh <user>@<node> "docker logs garage"
ssh <user>@<node> "cd ~/garage && docker compose restart"
```

## Security

- **Garage:** the containers run non-root. The config is mounted read-only.
- **RPC secret:** generated with a cryptographic random source.
- **SSH:**
  - keys are preferred;
  - passwords are never written to disk;
  - garage-tui uses keys only, and never sudo.
- **Access-key secrets:** shown once, and never logged or saved.
- **Between nodes:** traffic is encrypted by Garage's RPC.

## Development

```bash
# Deno wizard (deprecated)
deno task dev           # run from source
deno task test          # unit tests (services layer)
deno task build-all     # dist/ binaries for Linux, macOS, Windows

# garage-tui (needs Go 1.26+)
cd garage-tui
go run .                # run from source
make test               # go test ./... -race
make build-all          # dist/ binaries
```

The tests don't mock SSH or Docker. garage-tui's parsers are tested
against real captured output, and installs are checked by hand on real
nodes.

## Legacy: Deno wizard (deprecated)

> Deprecated: use garage-tui for new clusters. The wizard is kept for the
> two-node clusters it has already installed, until garage-tui can take
> those over. It prints a deprecation notice when it starts. Its guides are
> in [`docs/`](docs/README.md).

From source (needs [Deno](https://deno.land/), 1.40+):

```bash
git clone https://github.com/miha42-github/garage-installer.git
cd garage-installer
deno task dev
```

Or use a v0.1.2 binary, for example on Linux:

```bash
wget https://github.com/miha42-github/garage-installer/releases/download/v0.1.2/garage-installer-linux-x64
chmod +x garage-installer-linux-x64 && ./garage-installer-linux-x64
```

The wizard walks you through these steps:
1. node discovery;
2. an SSH connectivity test;
3. pre-flight checks;
4. configuration (storage, ports, version);
5. deployment with Docker Compose;
6. cluster layout;
7. verification.

It saves its progress after each step, so you can resume a partial
install. Its menu also has validation, a health report and bucket/key
admin.

### Wizard prerequisites

- **Your machine:**
  - an SSH client, and network access to both nodes;
  - SSH key or password credentials;
  - the AWS CLI, for validation.
- **Each node:**
  - Ubuntu 20.04+ or Debian 11+, with an SSH server;
  - the same user on both nodes, in the `docker` group;
  - Docker and Docker Compose. Install these yourself: the wizard won't use sudo. See [Installing Prerequisites](docs/troubleshooting.md#installing-prerequisites);
  - at least 16 GB of disk space;
  - ports 3900–3903 free;
  - internet access to pull the image.

## Documentation

| | |
|---|---|
| [`docs/`](docs/README.md) | Deprecated wizard's guides: [troubleshooting](docs/troubleshooting.md), [state and resume](docs/state-persistence.md), [architecture](docs/architecture.md), [FAQ](docs/FAQ.md) |
| [`garage-tui/README.md`](garage-tui/README.md) | garage-tui: commands, keys, node preparation, testing |
| `PHASE_1…4_GARAGE_INSTALLER.md` | garage-tui implementation plans and test logs |
| [`FUTURES.md`](FUTURES.md) | Roadmap |
| [`CHANGELOG.md`](CHANGELOG.md), [`CONTRIBUTING.md`](CONTRIBUTING.md) | History and contributing |

## Roadmap

- **Next:** two-node clusters in garage-tui (Phase 3, Stage C).
- **Then:** garage-tui takes over the wizard's clusters (including uninstall), after which the Deno wizard can be retired.
- **Later:** three nodes, TLS, and more. See [FUTURES.md](FUTURES.md).

## Credits and support

- **Garage:** by [Deuxfleurs](https://garagehq.deuxfleurs.fr), licensed under AGPLv3, with funding from the EU Next Generation Internet programme.
- **Garage docs:** https://garagehq.deuxfleurs.fr/documentation/ · Matrix: `#garage:deuxfleurs.fr`
- **Issues with these tools:** https://github.com/miha42-github/garage-installer/issues
