# garage-tui

A standalone, read-only status/monitoring dashboard for the 2-node Garage
cluster this repo installs. It runs **alongside** the Deno wizard
(`deno task dev`, one level up) — separate binary, separate process, no
shared code, same config file. See [`../NEW_TUI_PLAN.md`](../NEW_TUI_PLAN.md)
for why it's Go instead of another Deno/TypeScript UI, and
[`../PHASE_1_GARAGE_INSTALLER.md`](../PHASE_1_GARAGE_INSTALLER.md) for the
implementation plan this was built from.

## What it does (Phase 1)

- Cluster-wide health: quorum status, connected/known node counts, partition
  health (`OVERVIEW` tab).
- Per-node detail: SSH reachability, Garage's own up/down view of each node,
  zone, version, storage used/available (`NODES` tab).
- Read-only bucket and key lists (`BUCKETS` / `KEYS` tabs).
- Auto-refreshes every 5s (configurable via `-interval`).

It does **not** create/delete buckets or keys, edit cluster config, or run
install/uninstall — those stay in the Deno wizard for now. See
`PHASE_1_GARAGE_INSTALLER.md` §8 for where each of those attaches in a
later phase.

## Running it

```bash
go build -o garage-tui .
./garage-tui
```

or during development:

```bash
go run .
```

It reads `~/.garage-installer/config.json` by default — the same file the
Deno wizard's install flow writes — so if you've already got a cluster set
up via `deno task dev`, there's nothing else to configure. Flags:

```
-config string   path to config.json (default: ~/.garage-installer/config.json)
-interval        polling interval (default: 5s)
```

SSH auth resolves through `~/.ssh/config` first (matching real `ssh`
behavior — Host aliases, HostName/User/Port/IdentityFile overrides), then
falls back to an SSH agent or `~/.ssh/id_ed25519` / `id_rsa` / `id_ecdsa`.
No passwords, ever — same rule as the rest of this project.

**Keys:** `1`–`4` jump to a tab, `Tab`/`Shift+Tab` cycle, `q` quits.

## Building for distribution

```bash
make build-all   # dist/garage-tui-{linux-x64,macos-x64,macos-arm64,windows-x64.exe}
```

Mirrors `deno.json`'s `compile-*` / `build-all` tasks one level up, just a
different toolchain.

## Testing

```bash
make test        # go test ./... -race
```

Three layers, per `PHASE_1_GARAGE_INSTALLER.md` §6:

1. `internal/garage`: unit tests against real JSON captured from a live
   v2.1.0 cluster (`testdata/*.json`), not hand-guessed shapes.
2. `internal/sshexec`: tests against a local in-process SSH server,
   including deliberately-broken cases (non-zero exit, malformed output,
   timeout).
3. `internal/tui`: `Update`/`View` driven directly with synthetic message
   sequences (tab-switch, resize, failed-poll), plus one full-lifecycle
   test via `teatest`. This is what actually catches rendering
   regressions — the deno_tui screen this replaces passed its type
   checker and unit tests on every one of its three confirmed rendering
   bugs; none of those tools would have caught them either.

All of the above run against fakes — nothing here touches a real network
or a real cluster. The plan's M5 milestone also included a **live** test
(stop a node's container, confirm the dashboard degrades visibly instead
of blanking, restart it) — that was run manually against the real cluster
during development, not automated, since it's inherently a real
infrastructure action.
