# Garage Cluster Installer — Claude Context

## What This Is

Tools that deploy and run small S3-compatible object storage clusters using [Garage](https://garagehq.deuxfleurs.fr/), for development and lab environments.

- **`garage-tui/` (Go) is the primary tool**: install, monitor, manage and uninstall, from one TUI. It installs one or two nodes (Ubuntu/Docker, macOS/Colima), grows a cluster to three and upgrades it. New work goes here.
- **The Deno wizard (`mod.ts`, `src/`) is retired** as of v0.3.0: no releases, fixes or features. The source stays for reference. Releases ship only garage-tui (`.github/workflows/release.yml`).

**Not for production.** 2-node clusters have no fault tolerance.

---

## Quick Commands

```bash
deno task dev           # Run from source (all permissions)
deno task test          # Unit tests (services layer only)
deno task compile       # Build binary for current platform
deno task build-all     # Cross-compile Linux/macOS/Windows

# Run the deno_tui screen instead of the default prompt-driven wizard.
# The TUI has known rendering reliability bugs and no bucket/key admin
# screen — only opt in if you're actively working on src/tui/.
GARAGE_USE_TUI=1 deno task dev
```

---

## garage-tui (primary tool)

`garage-tui/` is a **separate Go module** (Bubble Tea v2), not part of the
Deno app. See [`garage-tui/README.md`](garage-tui/README.md) for commands,
keys and testing, and the plans:
[`docs/plans/archive/NEW_TUI_PLAN.md`](docs/plans/archive/NEW_TUI_PLAN.md) (why Go),
[`docs/plans/PHASE_1_GARAGE_INSTALLER.md`](docs/plans/PHASE_1_GARAGE_INSTALLER.md) (status),
[`docs/plans/PHASE_2_GARAGE_INSTALLER.md`](docs/plans/PHASE_2_GARAGE_INSTALLER.md) (bucket/key admin),
[`docs/plans/PHASE_3_GARAGE_INSTALLER.md`](docs/plans/PHASE_3_GARAGE_INSTALLER.md) (install; §12 is the live test log),
[`docs/plans/PHASE_4_GARAGE_INSTALLER.md`](docs/plans/PHASE_4_GARAGE_INSTALLER.md) (monitoring v2).

```bash
cd garage-tui && go run .     # shell: Clusters, Install, Monitor, Manage, Maintain, Uninstall
make test                     # go test ./... -race
```

---

## Deno wizard (retired)

Everything below describes the retired Deno wizard.

## Architecture

```
mod.ts                          Entry point; routes to TUI or legacy wizard
src/
  wizard.ts                     Wizard facade; maintains node1/node2/clusterConfig
  wizard/
    workflows/
      install.ts                7-phase installation orchestration
      uninstall.ts              Cluster teardown
      validation.ts             Health check workflow
      healthReport.ts           Real-time health metric collection
      bucketAdmin.ts            Interactive bucket/key management
    services/
      configLoader.ts           Load garage-cluster-config.json
      sshDefaults.ts            Auto-detect SSH key/user/port
      endpointChecks.ts         Reachability + command probes
    prompts/
      nodePrompts.ts            SSH node discovery prompts
      clusterPrompts.ts         Storage/port/version prompts
    types.ts                    NodeConfig, ClusterConfig interfaces
    context.ts                  WizardContext (shared runtime state)
  tui/
    main.ts                     deno_tui shell; keyboard nav; mode switching
    panes/health.ts             Health monitoring pane (active debug focus)
    adapters/wizardAdapter.ts   collectHealthSnapshot(); createPollingController()
    colors.ts                   Color scheme (C.green, C.red, C.amber, etc.)
  ssh/connection.ts             SSHConnection wrapper over npm:ssh2
  docker/manager.ts             DockerManager — image pull, compose deploy, health checks
  garage/
    admin.ts                    GarageAdmin — bucket/key CRUD via CLI
    cluster.ts                  GarageCluster — layout config, RPC secret gen
  checks/system.ts              SystemChecker — OS, Docker, disk, ports
  state.ts                      StateManager — JSON checkpoint/resume
  cleanup.ts                    CleanupManager — rollback on failure
  logger.ts                     Timestamped file logger → garage-installer.log
  ui/
    display.ts                  Tables, color helpers
    spinner.ts                  withSpinner() progress wrapper
```

### Execution paths

- **Default:** `mod.ts → Wizard class → workflows` — prompt-driven wizard (cliffy). Includes install, validate, health report, and bucket/key admin.
- **TUI (opt-in, `GARAGE_USE_TUI=1`):** `mod.ts → runTUI() → src/tui/main.ts → wizardAdapter → workflows` — deno_tui screen covering config/validate/health only. Known rendering bugs (see git history on config.ts/validate.ts/health.ts); no bucket/key admin screen.

---

## Key Types

```typescript
// src/wizard/types.ts
NodeConfig    { host, user, authMethod, keyPath?, password?, port }
ClusterConfig { storageGb, garageVersion, s3Port, adminPort, rpcPort, rpcSecret }

// src/tui/adapters/wizardAdapter.ts
HealthSnapshot {
  nodes: Array<{ host, role, zone, ssh, s3, admin, ping, status: HealthStatus }>
  buckets: number
  keys: number
  clusterReachable: boolean
}
HealthStatus  "ok" | "degraded" | "down" | "unknown"
```

---

## State Files (auto-generated, git-ignored)

| File | Purpose |
|------|---------|
| `.garage-installer-state.json` | 7-phase install checkpoint |
| `garage-cluster-config.json` | Post-install cluster config (host, ports, keys) |
| `garage-installer.log` | Runtime audit log |

---

## Current Work

v0.3.0: the first release with multi-node install, upgrade, add-node, adopt and HTTPS. Untested live: HTTPS on Linux, a single node or an adopted cluster.

---

## Dependencies

```
npm:ssh2@^1.15.0          SSH client
deno.land/x/tui@2.1.11   Terminal UI framework
deno.land/x/cliffy@v1.0.0 Interactive prompts + tables
jsr:@std/assert           Testing
jsr:@std/fmt              ANSI colors (legacy path)
deno.land/x/crayon@3.3.3  ANSI colors (TUI path)
figlet@1.7.0              ASCII banner
```

---

## Testing

Tests cover the services layer only. Integration tests require live SSH targets.

```bash
deno task test
# Runs: src/wizard/services/*.test.ts + src/tui/adapters/wizardAdapter.test.ts
```

Do **not** mock SSH/Docker in tests — the project avoids mock/prod divergence.

---

## Conventions

- **No sudo.** Docker is accessed via the docker group; containers run non-root.
- **Passwords never written to disk.** Only SSH key paths are persisted.
- **Graceful SIGINT.** Ctrl+C triggers cleanup before exit.
- **Log everything.** Use `ctx.logger` for audit trail; `ctx.display` for user-facing output.
- **Resume-friendly.** State checkpoints after each phase; partial installs can be resumed.
- **TypeScript strict mode off** — `deno.json` uses `deno.window` + `deno.unstable` libs.
- Comments only for non-obvious WHY — not what.

---

## Docs

| Path | Contents |
|------|---------|
| `docs/architecture.md` | System design |
| `docs/troubleshooting.md` | Common issues |
| `docs/state-persistence.md` | Checkpoint/resume details |
| `docs/plans/ROADMAP.md` | Roadmap (3+ nodes, TLS, monitoring) |
| `docs/plans/archive/garage-tui-design-spec.md` | Full TUI mock-ups and interaction spec |
| `docs/plans/archive/UI_REDESIGN.md` | TUI implementation strategy |
