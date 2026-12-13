# Phase 5 Plan — Documentation and examples: survey, then remedy

**Status:** stages A to F done 2026-12-13, in one pull request. Results in §9.

## 1. Goal

After v0.3.0, someone new should find only documentation that is true of
garage-tui: every command in it works, and every example runs.

## 2. First survey (2026-12-13)

From file dates, searches and reading the openings of files. It finds where the
problems are; it is **not** a page-by-page review (that is Stage A).

### 2.1 Planning documents

Eleven sit in the repository root, about 4,700 lines, beside the five files that
belong there (`README`, `CHANGELOG`, `CONTRIBUTING`, `CLAUDE`, `LICENSE`).

| File | What it is |
|---|---|
| `PHASE_1…4_GARAGE_INSTALLER.md` | garage-tui plans and test logs. Current as history; Phase 1–3 status text lags the release. |
| `NEW_TUI_PLAN.md` | Why garage-tui is Go. Still says "not started". |
| `garage-tui-design-spec.md`, `UI_REDESIGN.md` | The abandoned Deno screen. |
| `NEW_UX.md`, `BUCKET_ADMIN.md`, `WIZARD_REFACTORING.md` | Wizard work. |
| `DOC_UPDATES.md` | An earlier documentation clean-up plan, from 2025-11. |
| `FUTURES.md` | Roadmap; still lists work that has shipped. |

### 2.2 `docs/`

Nine pages, about 6,700 lines. Apart from the index and the FAQ, none has
changed since 2025-12-06, before garage-tui existed.

| Page | Lines | Problem seen |
|---|---|---|
| `architecture.md` | 824 | Describes the wizard's modules and Garage v2.1.0. |
| `state-persistence.md` | 914 | The wizard's checkpoint format only. |
| `troubleshooting.md` | 1115 | Wizard install, `sudo` steps, region `garage`. |
| `cluster-management.md` | 845 | Upgrades by editing the image tag by hand, which `upgrade` replaces; assumes two nodes. |
| `quick-reference.md` | 634 | Same, plus region `garage`. |
| `aws-cli-configuration.md` | 375 | Says the region **must** be `garage`. New clusters use `us-east-1`, so following it fails. |
| `nodejs-express-integration.md` | 1871 | Region `garage`; no HTTPS. |
| `FAQ.md` | 128 | Recent; its secret-rotation steps need checking against garage-tui's layout. |
| `README.md` | 34 | Index of the above. |

### 2.3 `examples/`

Unchanged since 2025-11-16.

- The Node.js scripts and both READMEs default to region `garage`.
- `examples/README.md` gets keys with `cd /opt/garage` and a `garage-1`
  service; garage-tui uses neither.
- No example uses HTTPS or a private certificate authority.
- `package.json` allows Node.js 16, which is out of support, and `multer` 1.x.
  Dependencies have not been audited.
- None of the examples has been run against a v0.3.0 cluster.

### 2.4 Other leftovers

- `CONTRIBUTING.md` is 742 lines of Deno instructions under a short Go note.
- `.claude/commands/` (`dev`, `test`, `health-debug`) drive the wizard.
- `deno.json`, `deno.lock`, `scripts/build.sh`: wizard build files.
- The release workflow's actions target Node.js 20, which GitHub is retiring.

### 2.5 Added since

`examples/web-ui/` runs the third-party Garage UI against a cluster. Its
`docker run` command was used once, over HTTPS; the script has not been run
against Docker.

## 3. Decisions (agreed 2026-12-13)

| # | Decision |
|---|---|
| D1 | Delete the wizard's guides. They remain in git history and in the v0.1.2 tag. |
| D2 | Keep the wizard's source (`src/`, `mod.ts`, Deno files) for now: it is the only tool that uninstalls a wizard cluster. Remove it once garage-tui can uninstall adopted clusters. |
| D3 | Move old planning documents to `docs/plans/archive/`. |
| D4 | Move `FUTURES.md` to `docs/plans/ROADMAP.md` and prune what has shipped. |

## 4. Target layout

```
README.md  CHANGELOG.md  CONTRIBUTING.md  CLAUDE.md  LICENSE
docs/
  README.md           index
  operations.md       install, upgrade, add a node, uninstall, adopt
  https.md            enable, renew, client trust (AWS CLI, Java, Node.js)
  clients.md          region, path-style, AWS CLI and SDKs
  troubleshooting.md  failures seen with garage-tui, and their fixes
  FAQ.md
  plans/
    PHASE_1…5_GARAGE_INSTALLER.md
    ROADMAP.md
    archive/
examples/
  aws-cli/  nodejs/  web-ui/
garage-tui/README.md  command and key reference
```

Each fact has one home. Other pages link to it.

## 5. Stages

### A. Finish the survey
Read every page and example. Give each section a verdict: keep, rewrite, move or
delete. Check each command against `garage-tui`'s own usage text and each claim
against the code or a test log. Record the table here.

### B. Move the plans
`git mv` into `docs/plans/`. Fix every Markdown link, and the plan file names in
`CLAUDE.md`, the READMEs and code comments. No content changes in this PR, so
the history stays readable.

### C. Rewrite `docs/`
Write the pages in §4 from the verdicts, reusing what still holds. Delete the
rest in the same PR.

### D. Fix the examples
- Read region, endpoint and CA from the environment; default to `us-east-1`.
- Show HTTPS: `AWS_CA_BUNDLE` for the AWS CLI, `NODE_EXTRA_CA_CERTS` for Node.js.
- Update Node.js and the dependencies; commit a lockfile; run `npm audit`.
- Replace the key instructions with garage-tui's **Manage**.
- Run every example against a throwaway cluster, over HTTP and HTTPS. For
  `web-ui`, include an upload and a download.
- Delete any example that nobody will maintain.

### E. Remaining leftovers
`CONTRIBUTING.md` rewritten for Go; `.claude/commands/` replaced or removed;
workflow actions updated; wizard files per D2.

### F. Keep it true
A CI check on pull requests: Markdown links and anchors resolve, the examples
parse (`bash -n`, `node --check`), and no page tells a reader to use region
`garage` without saying it is for wizard clusters.

## 6. Done when

- The root holds only the five standard files.
- Every command in `README.md`, `docs/` and `examples/` has been run as written,
  or is marked as not run.
- Every example passes against a v0.3.0 two-node cluster with HTTPS.
- The check in Stage F passes.

## 7. Rules

- The repository is public: no real host names, user names or LAN addresses.
- Live checks use a throwaway cluster, never one holding data.
- One pull request, one commit per stage (changed 2026-12-13 from one pull
  request per stage).

## 8. Not in scope

Product changes. Gaps found along the way go to the roadmap, including:
uninstalling an adopted cluster, and installing three nodes in one step.

## 9. Results (2026-12-13)

### Stage A: verdicts

Method: the FAQ and the shell examples were read in full; the large guides by
their headings, command blocks and selected sections, not line by line, since D1
removes them.

| Item | Verdict | Why |
|---|---|---|
| `architecture.md`, `state-persistence.md` | Delete | Wizard internals |
| `cluster-management.md`, `quick-reference.md` | Delete; new `operations.md` | Hand upgrades, two-node wizard layout |
| `aws-cli-configuration.md`, `nodejs-express-integration.md` | Delete; new `clients.md` and the examples | Region `garage`, no HTTPS. The long Express walkthrough (date partitioning, services) is not reproduced. |
| `troubleshooting.md` | Rewrite | Wizard install and `sudo` steps |
| `FAQ.md` | Rewrite | Rotation steps assumed wizard paths |
| Shell examples | Rewrite | See below |
| Node.js examples | Rewrite | Region, dependencies, Express open to the network |

Found while reading, and fixed:

- `basic-usage.sh` overwrote the default AWS profile's credentials, and its
  cleanup emptied and removed the whole bucket.
- The examples tried to create buckets, which a key from **Manage** can't.
- `website-hosting.sh` said Garage can't enable websites by command (it can) and
  printed a host name that wouldn't match.
- The Express example took uploads and deletes from anyone who could reach it.

### Stages B to F

- **B** plans moved; links and code comments updated.
- **C** `docs/` rewritten.
- **D** every AWS CLI and Node.js example passed on a two-node macOS cluster over
  HTTP and HTTPS, and the sample website was served on port 3902. Node.js 22,
  `npm audit`: no findings. `web-ui/run.sh` started the UI and it answered; no
  upload through it was tried.
- **E** `CONTRIBUTING.md`, `CLAUDE.md`, the roadmap and `.claude/commands/`
  rewritten for Go; workflow actions updated. `.claude/settings.json` still
  lists wizard commands.
- **F** `scripts/check_docs.py`, run on each pull request. A second workflow
  checks Go formatting, vet and tests on pull requests and on `main`.

### Not verified

- Most commands in `docs/operations.md` and `docs/FAQ.md` were checked against
  garage-tui's usage text, not run as written. The FAQ says so for rotation.
- The updated release workflow runs only on the next tag.
