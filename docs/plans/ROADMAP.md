# Roadmap

**[← README](../../README.md)**

Open work, as of 2026-12-13. Nothing here is promised. What has shipped is in the
[changelog](../../CHANGELOG.md).

## Gaps

- Uninstall a cluster adopted from the Deno wizard; then remove the wizard's source.
- Install three nodes in one step (today: two, then `add-node`).
- A backup and restore command.
- Settings for website hosting and bucket quotas.
- Supply your own certificates for HTTPS; HTTPS for the admin API.

## Reliability

- `upgrade` doesn't refuse writes while a node restarts, as `add-node` does.
- Warn when a cluster file and its nodes disagree.
- Creating a bucket with a node down can leave a nameless bucket; refuse instead.
- Guidance, or help, for clients to fail over between nodes.
- Install-time durability settings (`metadata_fsync`, `consistency_mode`).

## Not yet tested

- HTTPS on Linux, on a single node and on an adopted cluster; `tls disable`.
- A Java client.
- Rootless Docker.
- The secret rotation steps in the [FAQ](../FAQ.md).
- An unreachable node during a change on a live cluster.

## Deliberately left out

- Starting Colima at boot: that is host tooling.
