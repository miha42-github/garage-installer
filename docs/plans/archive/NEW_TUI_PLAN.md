# New Garage TUI — Research & Plan

**Status:** proposal, not started. Nothing in this document has been implemented.
**Goal:** a monitoring + management TUI for the 2-node Garage cluster that doesn't fall over the way the last two attempts did. It ships as a **separate tool that runs alongside** the existing `deno task dev` wizard — it does not replace or modify the wizard.

---

## 1. Why this document exists

Two prior TUI attempts in this codebase both failed for structural reasons, not one-off app bugs:

1. **`neo-blessed` / `blessed`** (documented in [BLESSED_IS_FUCKED.md](BLESSED_IS_FUCKED.md)) — crashed on `blessed.screen()` before any app code ran. Root cause: blessed's widget system depends on Node's CommonJS prototype-chain and stream semantics, and Deno's npm/CJS interop layer doesn't reconstruct that chain correctly. This is a runtime-compatibility dead end, not a fixable bug in our code.

2. **`deno_tui`** (Im-Beast, the library the current `src/tui/` is built on) — this session found and confirmed three separate, reproducible rendering bugs by capturing real terminal output through a pty and diffing it against expected state:
   - **Cross-tab text bleed**: switching tabs left the previous tab's text smeared over the new one, because hiding a component doesn't reliably erase what it drew.
   - **Total blank pane**: a full-pane background `Box` component broke Label compositing entirely the first time it was drawn — the Config tab rendered nothing, ever.
   - **Character-level corruption that survives both fixes above**: `deno_tui`'s `TextObject` does a diff between old and new text to decide which terminal cells to repaint, and that diff gets desynced from what's actually on the terminal after a component is hidden before its first real draw ever flushed. Field labels vanish while values next to them render fine — same row, same Label, partial content loss.

   I patched around the first two (committed, see `src/tui/panes/*.ts` history), but the third is a bug in the library's `Effect.pause()`/`.resume()` semantics and its `rerenderCells`/`omitCells` cell-diffing — not something a call-site patch can fully close. **`deno_tui`'s last release was January 2024** — it has had no release in the 2.5 years since, which tracks with these being unfixed, undiscovered edge cases rather than known issues with an active maintainer.

Given that, "patch `deno_tui` again" is not a foolproof path. This document evaluates what *is*.

---

## 2. What the TUI actually needs to do

Pulled from the existing (working, non-TUI) implementation so the new tool isn't scope-creeping past what's proven necessary:

| Capability | Existing source of truth |
|---|---|
| Per-node health: status, role, zone, host, S3 reachability, Admin API reachability, ping, SSH check | `src/tui/adapters/wizardAdapter.ts` (`collectHealthSnapshot`), `src/wizard/workflows/healthReport.ts` |
| Cluster-level: replication factor/target, quorum state, storage capacity | same |
| Bucket CRUD: list / create / info / delete | `src/garage/admin.ts`, `src/wizard/workflows/bucketAdmin.ts` |
| Key CRUD + permission grant/revoke (read/write/owner, create-bucket) | `src/garage/admin.ts`, `src/wizard/workflows/bucketAdmin.ts` |
| Guided "create object-CRUD user for bucket" flow, secret shown once | `BUCKET_ADMIN.md`, `bucketAdmin.ts` |
| Cluster config view/edit (node names/hosts, replication factor, 4 ports), save to `~/.garage-installer/config.json` | `src/tui/panes/config.ts`, `src/wizard/services/configLoader.ts` |
| End-to-end S3 validation (PUT/GET/DELETE against a scratch bucket) with per-step pass/fail/timing | `src/tui/panes/validate.ts`, `wizardAdapter.ts` (`buildValidateFullSteps`) |
| Live polling (health auto-refreshes every 5s) | `src/tui/main.ts` (`createPollingController`) |

This is a real-time dashboard (health/quorum status, auto-refresh) plus a handful of CRUD forms and confirmation-gated destructive actions (bucket/key delete). It is **not** a complex app — the rendering demands are modest: a handful of panels, a table or two, text inputs, confirm dialogs. That matters for the toolkit decision below: we don't need bleeding-edge widget richness, we need something that reliably repaints a few dozen lines of text without corruption.

The install/uninstall/7-phase orchestration workflow stays out of scope — that already works via the prompt wizard and isn't a monitoring/management surface.

---

## 3. Toolkit research

Evaluated on one criterion above all others, per your ask: **will it reliably render, given we've now been burned twice.** Secondary criteria: fits "single binary, no runtime deps," reuses existing SSH/Docker/Garage logic, cross-compiles like the existing `deno task compile-*` targets.

### 3.1 Deno-native options (ruled out or high-risk)

| Option | Finding | Verdict |
|---|---|---|
| **`deno_tui`** (current) | Unmaintained since Jan 2024; three confirmed rendering bugs this session, one unpatched at the library level. | **Reject.** Already proven unreliable. |
| **Melker** (`wistrand/melker`) | Pure-Deno, HTML/CSS-like TUI framework, flexbox layout, sandboxed subprocess model. Interesting design, but CalVer-versioned (implying very recent/rapid churn), 1 watcher / 1 fork on GitHub — effectively a solo project with no track record. Requires Deno 2.5+; Node support explicitly "experimental." | **Reject for now.** Too immature to bet "foolproof" on; revisit in 12+ months if it gains adoption. |
| **`nberlette/tui`** | Lightweight cross-runtime TS TUI framework. 2 GitHub stars, 0 forks, single maintainer, very recent (Jan 2026) first activity. | **Reject.** Essentially untested by anyone but its author. |
| **`@deno-ink/core`** (JSR) | A Deno-native *port* of Ink's rendering approach. The port itself is a young, single-maintainer artifact — porting React's reconciler + Yoga's flexbox engine to Deno-native TypeScript is a big undertaking, and a fresh reimplementation is exactly the kind of thing that produced `deno_tui`'s edge-case bugs. | **Reject as a Deno-native package**, but see 3.2 — the *original* Ink is a different story. |

The pattern here: every actively-developed pure-Deno TUI option is either abandoned or a low-adoption solo project. There isn't a mature, battle-tested, Deno-native TUI library to point at right now.

### 3.2 Real Ink, via Node (not the Deno port)

[Ink](https://github.com/vadimdemedes/ink) (`vadimdemedes/ink`) is the React renderer for CLIs. It's not a Deno library — it's an npm package that runs under Node. It's directly relevant because:

- It's what **Claude Code, Codex, and Gemini CLI are built with** — i.e. the tool I'm running as, and its peers, are Ink apps. It also ships in Gatsby, Parcel, Yarn, Terraform CDK, Prisma, Shopify's and Cloudflare Wrangler's CLIs.
- Its rendering is React's reconciler (diffing a virtual tree) + Yoga (a battle-tested C++/WASM flexbox engine, also used by React Native). This is a fundamentally different, much more heavily-exercised code path than `deno_tui`'s hand-rolled Signal/Effect system.
- Modern Ink (v4+) is pure ESM, not the stream/prototype-chain trickery that sank `blessed` under Deno's CJS interop. That specific failure mode doesn't apply here.

The catch: we haven't personally verified Ink runs cleanly under Deno's npm compat layer (`"nodeModulesDir": "auto"`, `npm:ink` specifier) — or, more simply, as a small **separate Node.js process** invoked by the Deno binary, sidestepping Deno/npm interop entirely. Given "foolproof" is the bar, this needs a half-day spike (see §6) before being trusted, but it starts from a much stronger base than either prior attempt.

### 3.3 Go — `charmbracelet/bubbletea`

- Elm Architecture (Model/Update/View): update state, then render the *entire* view to a string every frame. This is the "immediate-mode full redraw" pattern that terminal-rendering research consistently recommends as the reliable choice — there's no incremental-diff state to desync, which is exactly the class of bug that broke `deno_tui`.
- Bubble Tea v2 (2026): production-proven, 25,000+ dependent projects, adopted inside NVIDIA/Azure/AWS/GitHub-adjacent tooling, tens of thousands of GitHub stars.
- **Directly relevant prior art**: [k9s](https://github.com/derailed/k9s) (Kubernetes cluster dashboard) and [lazydocker](https://github.com/jesseduffield/lazydocker) (Docker container dashboard) are exactly this shape of tool — a real-time infra dashboard over Docker/cluster state — built in Go, widely used, reliable. This Garage TUI is architecturally the same category of tool as lazydocker, just for a 2-node Garage/Docker cluster instead of arbitrary containers.
- Go has mature, standard-library-adjacent SSH (`golang.org/x/crypto/ssh`) and a first-party Docker client (`github.com/docker/docker/client`) — everything `src/ssh/connection.ts` and `src/docker/manager.ts` do today has a direct, well-worn Go equivalent.
- Compiles to a single static binary and cross-compiles trivially (`GOOS`/`GOARCH`), matching this repo's existing `deno task compile-linux` / `compile-macos` / `compile-windows` pattern almost exactly.
- Cost: a second language/toolchain in the repo, and re-implementing (not reusing) the SSH/Docker/Garage-admin plumbing that already exists in TypeScript. `garage` CLI calls themselves are just `docker exec garage /garage ...` over SSH — thin enough to reimplement without much risk of behavioral drift.

### 3.4 Rust — `ratatui`

- Similarly mature: 21.7k GitHub stars, 38.2M crates.io downloads, used in production at Netflix/OpenAI/AWS/Vercel per public case studies. Also immediate-mode-style rendering.
- Same category of prior art available (e.g. `bottom`, various Docker/k8s dashboards in `awesome-ratatui`).
- Steeper implementation cost than Go for this team (ownership/borrow-checker overhead for what's fundamentally CRUD + polling + forms), longer compile times, less immediately-obvious SSH/Docker library ergonomics than Go's. No compelling advantage over Bubble Tea for this specific tool's complexity level.
- **Not recommended over Go** for this project — noted for completeness since it's the other mature systems-language option.

### 3.5 Python — `Textual`

- Actively developed, well-regarded, used in production (Bloomberg's Memray). Batteries-included widget set, good testing story.
- Requires a Python runtime present on the target machine — directly conflicts with this project's "single binary, no runtime dependencies" design goal (stated in `CLAUDE.md`) unless bundled via PyInstaller/similar, which reintroduces packaging complexity this project has deliberately avoided.
- **Not recommended** given the existing single-binary constraint, unless that constraint is explicitly waived for this tool.

### 3.6 Hand-rolled raw ANSI (no third-party TUI library)

- This is literally what the previous team fell back to after `blessed` failed (see `BLESSED_IS_FUCKED.md`, "what we did instead") — a raw-mode stdin loop + manual ANSI cursor positioning, and it reportedly worked (`deno task dev` started successfully; the later move to `deno_tui` was for a *richer* UI, not because the raw approach was broken).
- Zero new dependencies, zero interop risk, stays in TypeScript/Deno, one binary, one language, direct reuse of every existing service module.
- Cost is entirely on us: no layout engine, no widget library — every box, table, and form is hand-drawn with cursor-positioning math. For this tool's actual scope (§2: a handful of panels, tables, and forms) that's a bounded, known amount of work, not open-ended.
- The reliable pattern research converges on: redraw the *entire* screen from an in-memory buffer every tick (diff the buffer, not the DOM/component tree) — same principle Bubble Tea and Ratatui use internally, just implemented by hand instead of by a library.

---

## 4. Recommendation

Ranked by "foolproof" given the track record:

1. **Go + Bubble Tea, as a standalone companion binary** (recommended). Best combination of proven reliability in exactly this problem domain (cluster/container dashboards), zero shared risk with the two failed attempts (different runtime entirely), single static binary consistent with how this project already ships, and a well-worn SSH/Docker story. Main cost is standing up a second toolchain and re-implementing (not reusing) the thin SSH/`garage` CLI/Docker wrapper layer — which is small and mechanical, not risky.

2. **Hand-rolled raw-ANSI TUI in Deno/TypeScript** (strong fallback, pick this if a second language is a hard no). Lowest-risk option that stays inside the existing stack and reuses `src/garage/admin.ts`, `src/ssh/connection.ts`, `wizardAdapter.ts` directly with no port/rewrite. More UI code to write by hand, but the "why" is fully in our control — no third-party rendering black box to debug next time.

3. **Real Ink via a Node subprocess** (worth a half-day spike, not a starting commitment). Highest ceiling for polish (proper flexbox, the same renderer Claude Code itself uses) if the Deno↔Node process boundary proves clean in practice. Promote to primary only after a spike confirms it.

4. Rust/Ratatui and Python/Textual: not recommended for this project (see 3.4, 3.5) — noted for completeness, not proposed further below.

**This document does not pick for you** — §6 lays out a cheap way to de-risk #1 vs #3 before committing engineering time, and either #1 or #2 satisfies "runs in parallel to the currently working wizard" cleanly since both are fully separate from `src/tui/` and `mod.ts`.

---

## 5. Proposed architecture (Go + Bubble Tea path)

```
garage-tui/                        # new, separate Go module — does not touch existing src/
  main.go                          # entrypoint, cobra/flag parsing, loads ~/.garage-installer/config.json
  internal/
    model/                         # Bubble Tea Model/Update/View per screen
      health.go                    # health dashboard (default screen)
      buckets.go                   # bucket list/create/delete
      keys.go                      # key list/create/delete/permissions
      config.go                    # view cluster config (edit = defer to wizard, see below)
    garage/
      admin.go                     # bucket/key CRUD — port of src/garage/admin.ts's command mapping
      ssh.go                       # golang.org/x/crypto/ssh wrapper — port of src/ssh/connection.ts
      health.go                    # port of collectHealthSnapshot's probe logic
    config/
      loader.go                    # reads the SAME ~/.garage-installer/config.json the Deno wizard writes
  go.mod
```

Key decisions baked into this layout:
- **Shared config file, not shared code.** The Go TUI reads the same `~/.garage-installer/config.json` the Deno wizard already writes (`src/wizard/services/configLoader.ts`'s `GarageClusterFile` shape) — that's the integration point between the two tools, not a shared library. Keeps them genuinely independent ("runs in parallel," per your ask) — a bug in one can't touch the other's process.
- **Config editing stays in the existing wizard**, at least initially. The Go TUI is read-only for cluster config (view only) in phase 1; if you want in-TUI editing later, it writes the same JSON file, same shape, no schema changes needed.
- **Distribution mirrors the existing pattern**: add `garage-tui-linux-x64` / `-macos-x64` / `-windows-x64` build targets alongside the existing `dist/garage-installer-*` binaries, likely via a `Makefile` or a second `deno.json`-style task runner script, so `deno task build-all` (or a parallel `make build-all`) produces both binaries together.

---

## 6. De-risking spike (do this before committing to a full build)

Half a day, before writing the real thing:

1. **Go/Bubble Tea spike**: a throwaway `main.go` that SSHs to `legacy-node-1` and `legacy-node-2` (reusing the real `~/.garage-installer/config.json`), runs `docker exec garage /garage status`, and renders live per-node health in a Bubble Tea `tea.Model` with a 5s polling tick — i.e. the single hardest part of the existing `health.ts` pane, re-created from scratch. If this renders cleanly and survives resize/tab-away-and-back without corruption, that's the strongest possible validation of the recommendation in §4.
2. **Ink-via-Node spike** (optional, if you want #3 on the table): the same health screen, built as a `npx ink` script invoked as a child process from `mod.ts`, piping SSH results in. If this is clean too, it becomes a real alternative to Go — same TypeScript ecosystem, just Node instead of Deno for the render loop.

Whichever spike survives resize + repeated tab-switching + a forced slow SSH response without visual corruption is the one to build out. That's the exact test this session's pty-capture-and-diff technique (used to find all three `deno_tui` bugs) should be re-run against, since it's what actually caught the problems last time — not `deno check`, not unit tests, both of which passed on the broken code.

---

## 7. Open questions for you

- **Go vs. staying in TypeScript** (recommendation #1 vs #2): is a second toolchain in this repo acceptable, or is single-language a hard constraint? This is the single biggest fork in the plan.
- **Scope for v1**: health dashboard only, or health + bucket/key admin in the same v1? (Bucket/key admin is the part you actually asked to get "going again" — it may be worth shipping health-only first, since it's the highest-risk rendering surface, then adding CRUD screens once the rendering approach is proven live.)
- **Distribution**: single combined binary that does both wizard and dashboard (bigger rewrite, one artifact), or two separate binaries as sketched in §5 (smaller, faster to ship, matches "runs in parallel")? This document assumes the latter.

---

## Sources

- [Im-Beast/deno_tui](https://github.com/Im-Beast/deno_tui) — last release Jan 29 2024
- [wistrand/melker](https://github.com/wistrand/melker)
- [nberlette/tui](https://github.com/nberlette/tui)
- [@deno-ink/core (JSR)](https://jsr.io/@deno-ink/core)
- [vadimdemedes/ink](https://github.com/vadimdemedes/ink)
- [charmbracelet/bubbletea](https://github.com/charmbracelet/bubbletea)
- [ratatui/ratatui](https://github.com/ratatui/ratatui)
- [Textualize/textual](https://github.com/Textualize/textual)
- [derailed/k9s](https://github.com/derailed/k9s), [jesseduffield/lazydocker](https://github.com/jesseduffield/lazydocker) — prior art for this exact tool category
- [golang.org/x/crypto/ssh](https://pkg.go.dev/golang.org/x/crypto/ssh)
- This repo's [BLESSED_IS_FUCKED.md](BLESSED_IS_FUCKED.md) and the `deno_tui` bug fixes from this session (`git log` on `src/tui/panes/config.ts`, `validate.ts`, `health.ts`)
