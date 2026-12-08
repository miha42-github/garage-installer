# garage-tui

A standalone status/monitoring **and bucket/key administration** dashboard
for the 2-node Garage cluster this repo installs. It runs **alongside** the
Deno wizard (`deno task dev`, one level up) — separate binary, separate
process, no shared code, same config file. See
[`../NEW_TUI_PLAN.md`](../NEW_TUI_PLAN.md) for why it's Go instead of
another Deno/TypeScript UI, and
[`../PHASE_1_GARAGE_INSTALLER.md`](../PHASE_1_GARAGE_INSTALLER.md) /
[`../PHASE_2_GARAGE_INSTALLER.md`](../PHASE_2_GARAGE_INSTALLER.md) for the
implementation plans this was built from.

## What it does

**Status/monitoring (Phase 1):**
- Cluster-wide health: quorum status, connected/known node counts, partition
  health (`OVERVIEW` tab).
- Per-node detail: SSH reachability, Garage's own up/down view of each node,
  zone, version, storage used/available (`NODES` tab).
- Auto-refreshes every 5s (configurable via `-interval`).

**Bucket/key administration (Phase 2), on the `BUCKETS`/`KEYS` tabs:**
- Create/delete buckets (`[c]`/`[d]`) — delete requires typing the bucket's
  exact alias to confirm.
- Create/delete access keys (`[c]`/`[d]`) — a new key's secret is shown
  exactly once, on its own screen, and is never logged or persisted.
- Grant/revoke a key's read+write access to a named bucket (`[g]`/`[r]`
  on the `KEYS` tab).
- `[u]` on the `BUCKETS` tab: the guided "create object-CRUD user for
  bucket" flow — creates a key, grants it read+write (never owner) on the
  selected bucket, shows the secret once. Matches the original
  `../BUCKET_ADMIN.md` spec.

It does **not** edit cluster config or run install/uninstall — those stay
in the Deno wizard. See `PHASE_1_GARAGE_INSTALLER.md` §8 for where that
attaches in a later phase.

**Safety note:** Garage's own admin API provides essentially no protection
against accidental creation (confirmed the hard way during Phase 2's
research — see `PHASE_2_GARAGE_INSTALLER.md` §0). Every mutating action
here goes through an explicit confirm dialog, and deletes require typing
the resource's exact name.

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

**Keys:** `1`–`4` jump to a tab, `Tab`/`Shift+Tab` cycle, `q` quits. On
`BUCKETS`/`KEYS`: `j`/`k` move the selection, `c` create, `d` delete. On
`KEYS` only: `g` grant, `r` revoke. On `BUCKETS` only: `u` guided
create-bucket-user. Any open dialog captures all input until `Enter`
(confirm) or `Esc` (cancel).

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
or a real cluster. Both phases' plans also called for manual **live**
verification against the real cluster (a node-down degrade test for
Phase 1; create/delete/grant/revoke/the guided flow for Phase 2, each run
through the actual compiled binary and cleaned up immediately afterward)
— not automated, since it's inherently a real infrastructure action. That
live testing is also what caught two bugs unit tests couldn't have: a
column-alignment overflow on long bucket/key names, and a Bubble Tea
rendering-diff staleness that only appeared after a specific sequence of
content-height changes across several tab switches (worked around with a
forced screen clear on every tab switch — see the `clearScreenCmd` comment
in `internal/tui/update.go`).
