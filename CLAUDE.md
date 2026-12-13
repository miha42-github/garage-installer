# Garage Cluster Installer — Claude Context

## What This Is

**garage-tui** (`garage-tui/`, Go, Bubble Tea v2) installs and runs small
S3-compatible clusters using [Garage](https://garagehq.deuxfleurs.fr/), for
development and lab environments: install (1 or 2 nodes), monitor, manage,
upgrade, add a node (to 3), adopt, HTTPS, uninstall. Every action has a TUI and a
command-line form.

**Not for production.** One- and two-node clusters have no fault tolerance.

The **Deno wizard (`mod.ts`, `src/`) is retired** since v0.3.0: no releases,
fixes or features. The source stays because it is still the only tool that
uninstalls a wizard cluster.

## Commands

```bash
cd garage-tui && go run .          # the TUI
cd garage-tui && make test         # go test ./... -race
python3 scripts/check_docs.py      # links, examples, region
```

Releases: push a `v*` tag; `.github/workflows/release.yml` builds garage-tui.

## Layout

| Path | Contents |
|---|---|
| `garage-tui/internal/install` | Install, preflight, upgrade, add-node, adopt, TLS, uninstall |
| `garage-tui/internal/tui` | Shell and screens |
| `garage-tui/internal/{garage,metrics,hoststats,sshexec,config}` | Admin API, parsers, SSH, cluster files |
| `docs/` | User documentation; `docs/plans/` plans, test logs, roadmap |
| `examples/` | AWS CLI, Node.js and web UI examples |

## Conventions

- **No sudo.** Docker is used through the docker group or the user's Colima.
- **Passwords never written to disk;** secrets never logged or printed.
- `~/.garage-installer/config.json` (the wizard's) is never written, moved or renamed.
- For cluster facts, read the running nodes, not local files.
- Garage defaults to the newest release, never a pinned version.
- Do **not** mock SSH or Docker in tests.
- The repository is public: placeholders, never real host names, user names or LAN addresses.
- Comments only for non-obvious why.

## Docs

| Path | Contents |
|---|---|
| `garage-tui/README.md` | Commands, keys, testing |
| `docs/README.md` | User documentation index |
| `docs/plans/PHASE_3_GARAGE_INSTALLER.md` | Install and lifecycle design; §12 is the live test log |
| `docs/plans/PHASE_5_GARAGE_INSTALLER.md` | Documentation clean-up |
| `docs/plans/ROADMAP.md` | Open work |
