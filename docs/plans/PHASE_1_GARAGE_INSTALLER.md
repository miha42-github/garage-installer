# Phase 1 Implementation Plan — Go + Bubble Tea Garage TUI

**Scope of this document:** Phase 1 only — a read-only, real-time **status and monitoring** dashboard. No configuration editing, no install/uninstall, no bucket/key mutation. Those are explicitly deferred to later phases (§8), and this plan's architecture is shaped so they attach cleanly later without a rewrite.

This is a new, standalone Go module. It does not modify, import, or depend on anything in `src/`. It reads the same `~/.garage-installer/config.json` the Deno wizard already writes and nothing else is shared between the two tools. See [NEW_TUI_PLAN.md](archive/NEW_TUI_PLAN.md) for the research and reasoning behind this choice.

---

## 1. Data source decision (verified live against your cluster)

The existing TypeScript code gets status data two ways: parsing `garage bucket list`'s ANSI-colored text table over SSH, and raw `fetch()` calls to the admin HTTP API. Both are fragile — text-table parsing breaks if column formatting changes, and the existing admin-API reachability check was returning `HTTP 400` even when the node was actually fine (wrong auth/path), which is exactly the kind of silent-lie status reporting this rebuild needs to avoid.

**Phase 1 uses `garage json-api <Verb>` exclusively**, run over SSH via `docker exec garage /garage json-api <Verb>` — a clean JSON-output CLI mode Garage has shipped since v2.0.0 (your cluster runs v2.1.0). Verified live against `legacy-node-1` this session:

- `json-api GetClusterStatus` → per-node `id`, `hostname`, `addr`, `isUp` (bool), `lastSeenSecsAgo`, `garageVersion`, `role.zone`, `role.capacity`, `dataPartition{available,total}`, `metadataPartition{available,total}`.
- `json-api GetClusterHealth` → cluster-wide `status` ("healthy"/etc.), `connectedNodes`/`knownNodes`, `storageNodes`/`storageNodesUp`, `partitions`/`partitionsAllOk`/`partitionsQuorum`.
- `json-api ListBuckets` → array of `{id, created, globalAliases, localAliases}`.
- `json-api ListKeys` → array of `{id, name, created, expiration, expired}`.

This is why Phase 1 stays SSH-only rather than also standing up an HTTP client for the admin API: one execution path (SSH), one output format (JSON, not text-table-parsed or HTML-esque HTTP error bodies), consistent with how the rest of this project already assumes SSH reachability to both nodes and nothing more. Direct HTTP calls to port 3903 (with `cluster.adminToken` as a bearer token, per Garage's admin API docs) are a valid future optimization if SSH round-trip latency becomes a real problem for 5s polling — not needed to hit "foolproof" for Phase 1, so it's out of scope here.

---

## 2. Non-goals for Phase 1 (explicitly deferred)

| Deferred capability | Where it lives today | Phase |
|---|---|---|
| Cluster config view/edit | `src/tui/panes/config.ts`, `src/wizard/services/configLoader.ts` | Phase 3 |
| Bucket create/delete, key create/delete, permission grant/revoke | `src/wizard/workflows/bucketAdmin.ts`, `src/garage/admin.ts` | Phase 2 |
| Install/uninstall orchestration | `src/wizard/workflows/install.ts`, `uninstall.ts` | Phase 4 (may stay wizard-only) |
| S3 PUT/GET/DELETE validation runner | `src/tui/panes/validate.ts` | Phase 3 |

Phase 1 buckets/keys screens are **read-only lists** (id, aliases, created date / id, name, expiration) — no create/delete actions bound to any key yet. That's deliberate: it proves out the rendering and SSH-polling plumbing on the lowest-risk, non-destructive surface first, per your instruction to emphasize status reporting before anything mutating.

---

## 3. Go module layout

```
garage-tui/                        # new top-level dir, sibling to src/, own go.mod
  go.mod
  go.sum
  main.go                          # entrypoint: parse flags, load config, start Bubble Tea program
  internal/
    config/
      config.go                    # GarageClusterFile struct mirroring configLoader.ts's shape; loader only, no writer in Phase 1
      config_test.go
    sshexec/
      client.go                    # SSH connection (golang.org/x/crypto/ssh) + `docker exec garage /garage json-api <Verb>` runner
      client_test.go               # table-driven tests against a local SSH test server (see §6)
    garage/
      types.go                     # ClusterStatus, ClusterHealth, Bucket, Key structs — JSON tags matching the verified shapes in §1
      client.go                    # GetClusterStatus() / GetClusterHealth() / ListBuckets() / ListKeys(), each a thin wrapper over sshexec + json.Unmarshal
      client_test.go               # table-driven tests using recorded fixtures (the actual JSON captured in §1, committed as testdata)
    poller/
      poller.go                    # ticks every N seconds, fetches all 4 endpoints across both nodes concurrently, emits a Snapshot
    tui/
      model.go                     # root tea.Model: holds Snapshot, active tab, error/event log
      update.go                    # tea.Msg handling: tick, snapshot-received, snapshot-error, key presses, resize
      view.go                      # top-level layout: header, tab bar, active screen, footer/hint line
      screens/
        overview.go                # cluster-wide panel: health status, quorum, connected/known nodes, partitions
        nodes.go                   # per-node panel: one card per node — isUp, lastSeen, zone, capacity, storage used/avail
        buckets.go                 # read-only bucket table
        keys.go                    # read-only key table
      styles.go                    # lipgloss style definitions (colors, borders) — one place, not scattered per-screen
  testdata/
    cluster_status.json            # the real GetClusterStatus response captured this session
    cluster_health.json
    buckets.json
    keys.json
  Makefile                         # build / build-all (cross-compile) / test / lint targets, mirroring deno.json's task names
```

---

## 4. Bubble Tea architecture

Elm Architecture, one root `tea.Model`, full `View()` redraw every frame — no incremental diff state anywhere in this app, which is the property that makes this reliable (see [NEW_TUI_PLAN.md](archive/NEW_TUI_PLAN.md) §3.3 on why that class of bug is structurally impossible here).

```go
type Snapshot struct {
    FetchedAt time.Time
    Nodes     []garage.NodeStatus   // from GetClusterStatus
    Health    garage.ClusterHealth  // from GetClusterHealth
    Buckets   []garage.Bucket
    Keys      []garage.Key
    Err       error                 // non-nil if the last poll failed; Snapshot keeps stale data + the error, never blanks the screen
}

type model struct {
    cfg      config.GarageClusterFile
    tab      tab                    // overview | nodes | buckets | keys
    snapshot Snapshot
    events   []string               // rolling event log, same idea as the old TUI's health pane
    width, height int
    quitting bool
}
```

- **Polling**: `tea.Tick(5*time.Second, ...)` re-issues a `pollCmd` that runs `poller.Fetch(cfg)` — a `tea.Cmd` (goroutine), never blocking `Update`. Result comes back as a `snapshotMsg` or `snapshotErrMsg`.
- **Error handling philosophy**: a failed poll (SSH timeout, `json-api` returning malformed output, a node unreachable) updates `Snapshot.Err` and appends to the event log, but **never** clears `Snapshot.Nodes`/`Buckets`/`Keys` — the dashboard always shows the last-known-good state plus a visible "last successful refresh: Ns ago" / "last error: ..." line, rather than going blank. This directly targets the failure mode this session hit twice (blank panes, silently-stale data) in the old TUI.
- **Resize**: `tea.WindowSizeMsg` updates `width`/`height`, `View()` re-lays-out from scratch every time — no cached geometry to go stale.
- **Tabs**: `1`/`2`/`3`/`4` and `tab`/`shift+tab` to cycle, matching the existing wizard's TUI conventions (`[1] config [2] validate [3] health` pattern) so it feels familiar if you've used the old one.
- **Styling**: `lipgloss` for borders/colors (the de-facto standard alongside Bubble Tea, from the same maintainers — Charm). Keep a dark amber-on-black palette consistent with `src/tui/colors.ts`'s existing look if you want visual continuity; that's a styling choice, not an architecture one, so it's easy to change later.

---

## 5. SSH execution layer

`internal/sshexec/client.go` is the one piece of genuinely new infrastructure (everything else is JSON plumbing). Design:

- One persistent SSH connection per node, opened at startup, reused across every poll (not reconnected every 5s) — connection setup is the slow part; keep it warm.
- Auth: mirror `src/wizard/services/sshDefaults.ts`'s behavior — try the SSH key path from config if present, else the common key paths (`~/.ssh/id_ed25519`, `~/.ssh/id_rsa`), else fall back to ssh-agent. Read-only credentials, nothing new to store (this project's existing "passwords never persisted" rule stays true — Phase 1 doesn't touch passwords at all, key-based auth only, matching how the current cluster is actually configured).
- Every call is `session.CombinedOutput("docker exec garage /garage json-api <Verb>")`, with a hard timeout (e.g. 5s) so one wedged node can't hang the whole poll cycle — run the two nodes' fetches concurrently (`errgroup` or plain goroutines + channel) so a slow/dead node doesn't delay the healthy one's data.
- Reconnect-on-failure: if a session command fails with a connection-level error (not a command-exit-code error), mark that node's connection dead and attempt one reconnect on the next poll tick, surfaced as an event-log line either way ("node2: ssh reconnect ok" / "node2: ssh reconnect failed: ..."). Never crash the whole program because one node is unreachable — that's the exact scenario (`legacy-node-2` down for 3 days) this session hit for real, and the dashboard's whole point is to make that visible, not to fall over because of it.

---

## 6. Testing strategy

"Foolproof" is the explicit bar, so testing gets three layers, matching what actually would have caught the old TUI's bugs:

1. **Unit tests on `garage/client.go`** using the real JSON captured in §1 (committed under `testdata/`) — `json.Unmarshal` into the Go structs and assert field values. Cheap, fast, catches shape mismatches immediately if a future Garage version changes the response.
2. **`sshexec` tests against a local in-process SSH server** (`golang.org/x/crypto/ssh` can run a server in a test, no real network needed) returning canned output, including deliberately-broken cases: malformed JSON, non-zero exit code, connection timeout — assert the client surfaces these as typed errors rather than panicking.
3. **Bubble Tea model tests via `teatest`** (Charm's own testing package, `github.com/charmbracelet/x/exp/teatest`): drive the model with synthetic `snapshotMsg`/`snapshotErrMsg`/`tea.WindowSizeMsg` sequences and golden-file-assert the rendered output, specifically including the sequence that broke the old TUI — switch tabs repeatedly, force a slow/failed poll mid-tab-switch, resize mid-render. This is the Go-native equivalent of the pty-capture-and-diff technique that actually found `deno_tui`'s bugs this session (when `deno check` and its unit tests both passed on the broken code) — golden-file view assertions catch rendering regressions that type-checking and logic-only unit tests structurally cannot.

Definition of done for Phase 1 is not "it compiles" or "unit tests pass" — it's "the `teatest` golden-file suite in point 3 passes for the tab-switch/resize/failed-poll scenarios," since that's the class of bug that actually shipped twice already.

---

## 7. Milestones

Sequenced so each one is independently runnable/demoable against your real cluster:

1. **M1 — SSH + config plumbing**: `config.Load()`, `sshexec.Client`, connect to both nodes, run `json-api GetClusterStatus` on each, print raw JSON to stdout. No TUI yet. Proves the foundation before any rendering code exists.
2. **M2 — `garage` client + poller**: typed `ClusterStatus`/`ClusterHealth`/`Bucket`/`Key`, `poller.Fetch()` runs all 4 calls across both nodes concurrently, unit tests from §6.1 and §6.2 passing.
3. **M3 — Bubble Tea skeleton**: root model, tab bar, `overview` screen only, wired to real polling via `tea.Tick`, 5s auto-refresh visible against your live cluster.
4. **M4 — remaining screens**: `nodes`, `buckets`, `keys` screens; event log; error/stale-data display per §4.
5. **M5 — reliability pass**: `teatest` golden-file suite (§6.3) covering tab-switch/resize/failed-poll; deliberately kill `legacy-node-2`'s container again during a manual test run and confirm the dashboard degrades visibly (event log entry, node card goes red) instead of blanking or crashing.
6. **M6 — packaging**: `Makefile` cross-compile targets (`build-linux`/`build-macos`/`build-windows`, mirroring `deno task compile-*`), README section on running it alongside `deno task dev`.

M1–M3 are the highest-value, lowest-risk slice — if you want a checkpoint before committing to the full plan, that's the natural place to pause and look at real output.

---

## 8. Extension points for later phases

Kept explicit so Phase 1's structure doesn't need surgery later:

- **Phase 2 (bucket/key mutation)**: adds `CreateBucket`/`DeleteBucket`/`CreateKey`/`DeleteKey`/`AllowBucket`/`DenyBucket` to `garage/client.go` (same `json-api` pattern, different verbs — Garage's admin API has write endpoints for all of these), plus confirm-dialog screens in `tui/screens/`. The read-only list screens from Phase 1 become the base UI these actions attach to (a `[c]reate` / `[d]elete` keybinding on the existing buckets/keys screens), not new screens from scratch.
- **Phase 3 (config view/edit, validation runner)**: `config.go` gains a `Save()` alongside the existing `Load()`; a new `tui/screens/config.go` and `tui/screens/validate.go` follow the same screen pattern as Phase 1's screens.
- **Phase 4 (install/uninstall)**: biggest scope jump — likely stays wizard-only permanently unless there's a specific reason to duplicate that orchestration logic in Go; flagged as an open decision, not a commitment, in [NEW_TUI_PLAN.md](archive/NEW_TUI_PLAN.md).

---

## 9. Dependencies

```
require (
    github.com/charmbracelet/bubbletea/v2   // TUI framework
    github.com/charmbracelet/lipgloss/v2    // styling
    github.com/charmbracelet/bubbles/v2     // table/viewport/spinner components (buckets/keys tables, event log scroll)
    github.com/charmbracelet/x/exp/teatest  // model testing, dev-dependency
    golang.org/x/crypto                     // ssh
)
```

No cobra/CLI-framework dependency needed for Phase 1 — flag parsing needs are trivial (config path override, maybe `--tick=Ns`), stdlib `flag` is enough.
