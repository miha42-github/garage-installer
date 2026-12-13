# Phase 2 Implementation Plan — Bucket & Key Administration

**Scope of this document:** Phase 2 only — bucket create/delete, key create/delete, and permission grant/revoke, attached to the read-only `BUCKETS`/`KEYS` screens Phase 1 already built. Cluster config editing and install/uninstall stay out of scope (Phase 3/4, per [`PHASE_1_GARAGE_INSTALLER.md`](PHASE_1_GARAGE_INSTALLER.md) §8).

This extends the same `garage-tui` Go module from Phase 1 — no new binary, no new toolchain decision to make.

---

## 0. A safety finding from Phase 2 research (read this first)

While verifying the mutation endpoints' JSON payload shapes for this plan, I probed `CreateBucket`/`CreateKey` with an empty `{}` payload expecting a "missing required field" error — the same thing `DeleteBucket`, `DeleteKey`, and `AllowBucketKey` correctly return for `{}`. Instead, **Garage treats every `CreateBucket`/`CreateKey` field as optional and executes immediately**: it created a real, unnamed bucket and a real access key on the live cluster with no confirmation of any kind. I caught it via `ListBuckets`/`ListKeys` immediately after and deleted both; the cluster is back to its prior state (4 buckets, 1 key), verified.

This is the single most important input to this plan: **Garage's admin API provides zero protection against accidental creation.** A stray keypress, a bug in a confirm-dialog, or a malformed request can silently create real resources — creation isn't "safely rejected" the way you'd hope, it just... happens. Every design decision below about confirmation, validation, and testing methodology follows directly from having just watched this happen firsthand.

---

## 1. What Phase 2 adds

| Capability | CLI equivalent (verified via `--help`, read-only) | Garage json-api verb |
|---|---|---|
| Create bucket | `garage bucket create <name>` | `CreateBucket` |
| Delete bucket | `garage bucket delete --yes <name>` | `DeleteBucket` |
| Create key | `garage key create [name] [--expires-in ...]` | `CreateKey` |
| Delete key | `garage key delete --yes <key-pattern>` | `DeleteKey` |
| Grant bucket permission to key | `garage bucket allow <bucket> --key <k> --read/--write/--owner` | `AllowBucketKey` |
| Revoke bucket permission from key | `garage bucket deny <bucket> --key <k> --read/--write/--owner` | `DenyBucketKey` |
| Guided "create object-CRUD user for bucket" | — (composed from the above) | `CreateKey` + `AllowBucketKey` |

The guided flow matches the original design in [`BUCKET_ADMIN.md`](archive/BUCKET_ADMIN.md): create a key, grant it `--read --write` on a bucket, explicitly *not* `--owner`, show the secret once. That spec was written for the legacy CLI wizard and never fully wired into any TUI — Phase 2 is where it actually lands in a TUI.

### Non-goals for Phase 2

- Bucket aliases (`AddBucketAlias`/`RemoveBucketAlias`) — buckets are created with exactly one global alias (the name given at creation) and nothing more.
- Key expiration editing after creation (`UpdateKey`) — settable only at creation via `--expires-in`.
- Bucket quotas (`maxSize`/`maxObjects`, visible in `GetBucketInfo`'s response) — display-only if shown at all, not editable.
- Everything already deferred by Phase 1 §8 (config edit, validation runner, install/uninstall).

---

## 2. Payload shapes — verified vs. needs-confirmation

Learned safely via `--help` and the error messages from *correctly-rejected* empty payloads (not from executing anything):

**Confirmed** (from real `{}`-payload rejection errors this session):
- `DeleteBucket`: requires `id` (bucket ID, not name/alias).
- `DeleteKey`: requires `id` (key ID).
- `AllowBucketKey`: requires `bucketId`.

**Needs confirmation during M1, via the OpenAPI spec (`https://garagehq.deuxfleurs.fr/api/garage-admin-v2.html` / its JSON spec) or Garage's source — not via further live probing:**
- `CreateBucket`'s exact field for setting the initial alias (the CLI's `<name>` arg has to map to *something* in the JSON body — likely `globalAlias`, needs verification).
- `CreateKey`'s `name`/`expiration` field names and format (the CLI's `--expires-in` takes a duration string; the JSON API likely wants an RFC3339 timestamp or a different shape entirely).
- `AllowBucketKey`/`DenyBucketKey`'s full shape beyond `bucketId` — almost certainly `accessKeyId` and a `permissions: {read, write, owner}` object based on the CLI flags and `GetKeyInfo`'s response shape (which already showed a `permissions: {createBucket: bool}` object for the global key-level permission), but the bucket-level permission object's exact field names aren't yet confirmed.

**M1's first task is closing these gaps against documentation, then validating the *exact* resulting request shape in a **local integration test that creates and immediately deletes a uniquely-named, obviously-a-test resource** (e.g. `garage-tui-phase2-selftest-<timestamp>`) — never a bare/empty probe payload again.

---

## 3. Safety design (the part that matters most)

Direct consequence of §0. Every mutating action gets:

1. **A confirm step in the TUI, always** — no action fires on a single keypress. `[c]reate` or `[d]elete` opens a confirm dialog; only `Enter`/`y` on *that* dialog actually sends the request. This mirrors the existing Deno wizard's pattern (`BUCKET_ADMIN.md` §"Security Requirements": *"Require confirmation for destructive actions: bucket delete, key delete, permission revoke"*) and extends it to *creation* too, which the original spec didn't call out but today's incident makes clearly necessary.
2. **Delete confirmations require typing the resource's name/alias**, not just `y` — a single stray `y` keypress must not be able to delete a bucket. (Garage's own CLI requires `--yes` as an explicit flag for exactly this reason; the TUI's bar should be at least as high, arguably higher since a TUI keypress is easier to fat-finger than typing a full CLI flag.)
3. **`garage-tui`'s own request builders never construct an empty/all-defaults payload.** Every `CreateBucket`/`CreateKey` call in `internal/garage/client.go` takes a required, validated name as a Go function parameter — there is no code path that can call the underlying API with a payload equivalent to `{}`, structurally, regardless of what the TUI layer does above it.
4. **Secrets are shown once, never logged, never written to disk.** `CreateKey`'s response secret is displayed in a dedicated, dismiss-only screen (not the rolling event log, not the buckets/keys table) and is never included in `summarizeSnapshot`-style event strings. `garage-tui` doesn't currently write a log file at all (unlike the Deno wizard's `garage-installer.log`) — Phase 2 must not change that without re-checking this rule first.
5. **Client methods are the only thing that talk to Garage** — screens/models never format a raw JSON payload themselves. This is what makes point 3 actually enforceable: there's exactly one place per operation where the request gets built.

---

## 4. Architecture

```
garage-tui/internal/
  garage/
    client.go        # + CreateBucket, DeleteBucket, CreateKey, DeleteKey,
                      #   AllowBucketKey, DenyBucketKey, GetBucketInfo, GetKeyInfo
    client_test.go    # + tests for every new method, request-shape assertions
                      #   (a test that inspects what JSON a call WOULD send,
                      #   not just what it does with a canned response —
                      #   this is what would have caught §0's mistake before
                      #   it ever touched a real cluster)
  tui/
    screens/
      buckets.go      # + create/delete key bindings, dispatches to a confirm dialog
      keys.go         # + create/delete/permission key bindings
      confirm.go      # NEW: reusable confirm-dialog sub-model (type-to-confirm for delete, y/n for create)
      secret.go        # NEW: one-shot secret-reveal screen for CreateKey's response
    model.go          # + a "mode" beyond the 4 tabs: browsing vs. confirming vs. viewing-a-secret
    update.go         # + handles the confirm dialog's own key input before falling through to tab switching
```

The confirm-dialog and secret-reveal screens are modal in the sense that they capture all keyboard input while active — `update.go` needs a `dialog` field on `Model` that, when non-nil, gets first refusal on every `tea.KeyPressMsg` before the normal tab-switching logic runs (same pattern the old deno_tui Config pane used for its edit-mode key capture, which worked correctly there — see `src/tui/main.ts`'s `configPane.handleKey(key)` guard, still present in this repo's history).

---

## 5. Milestones

1. **M1 — verified payload shapes + client methods, no UI yet.** Close the "needs confirmation" gaps in §2 against docs/source. Implement all six new `garage.Client` methods with request-shape unit tests. One local, throwaway, obviously-named integration test against the real cluster (create `garage-tui-phase2-selftest-<ts>` bucket and key, verify via List*, delete both, verify gone) — run once, by hand, not as part of `go test`.
2. **M2 — confirm dialog + secret-reveal sub-models**, wired into `Model` but not yet triggered by any real action (a debug keybinding is fine for this milestone).
3. **M3 — bucket create/delete** on the `BUCKETS` screen, full confirm-dialog flow, `teatest` coverage for "delete without confirming does nothing" and "create requires a non-empty name."
4. **M4 — key create/delete + secret reveal** on the `KEYS` screen, same confirm-dialog pattern, plus a test asserting the secret never appears in `m.events`.
5. **M5 — permission grant/revoke**, plus the guided "create object-CRUD user for bucket" flow (`BUCKET_ADMIN.md`'s original spec: create key → grant read+write, never owner → show secret once).
6. **M6 — reliability pass**: `teatest` golden/content assertions for every new confirm-dialog path (including the "typed name doesn't match, refuse to delete" case), and one more manual live-cluster pass creating/deleting real (obviously-named, immediately-cleaned-up) resources through the actual compiled TUI — not `go run` shortcuts — to catch anything the unit tests structurally can't.

---

## 6. Decided

Type-the-name-to-confirm for delete (§3 point 2) is confirmed as the bar to build to, not just a recommendation — stricter than `BUCKET_ADMIN.md`'s original yes/no spec, deliberately, given §0. No further sign-off needed before M3.
