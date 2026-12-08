# Phase 4 Plan — Monitoring v2 (Prometheus + host stats, htop/macmon-style)

**Status:** M1–M6 done (2026-12-07 to 2026-12-08); notes in §10–§15.

Phase 1 gave `garage-tui` a status dashboard built on the admin API: node
up/down, health, partitions, buckets and keys. That answers *"is it up?"*.
Phase 4 answers *"what is it doing, and is it about to get into trouble?"*:
throughput, latency, errors, replication backlog, disk, and the host
underneath Garage. It does this as a live screen with history, in the
style of **htop 3.5** and **macmon 0.8/0.9**.

---

## 1. What we learned

### 1.1 Garage's `/metrics` on linux-node (v2.6.0, scraped 2026-12-07)

`GET http://127.0.0.1:3903/metrics` with `Authorization: Bearer <metrics_token>`
returned 35 metric families and about 1,000 series. All metrics in the
table below were present.

| Group | Metrics | Labels | Use |
|---|---|---|---|
| Cluster | `cluster_healthy`, `cluster_available`, `cluster_connected_nodes`, `cluster_known_nodes`, `cluster_storage_nodes(_ok)`, `cluster_partitions`, `cluster_partitions_quorum`, `cluster_partitions_all_ok` | none | Health header (we already get most of this from the admin API) |
| Per layout node | `cluster_layout_node_connected`, `cluster_layout_node_disconnected_time` | `id`, `role_zone`, `role_capacity`, `role_gateway` | "legacy-node-2 has been disconnected for 4m12s" |
| S3 API | `api_s3_request_counter` (counter), `api_s3_request_duration` (histogram) | `api_endpoint` (GetObject, PutObject, …) | Requests per second and p50/p95 latency for each endpoint |
| Disk | `garage_local_disk_avail`, `garage_local_disk_total` | `volume` = data / metadata | Free space on each volume |
| Blocks | `block_resync_queue_length`, `block_resync_errored_blocks`, `block_rc_size`, `block_ram_buffer_free_kb`, `block_compression_level` | none | Replication backlog and errors: the early warning for a 2-node cluster |
| RPC | `rpc_request_counter`, `rpc_duration` (histogram) | `from`, `to`, `rpc_endpoint` | Latency between nodes; network trouble between peers |
| Tables | `table_size`, `table_get/put_request_counter`, `table_get/put_request_duration`, `table_insert_queue_length`, `table_gc_todo_queue_length`, `table_merkle_tree_size`, `table_merkle_updater_todo_queue_length`, `table_internal_update_counter` | `table_name` (object, version, block_ref, bucket_v2, key, …) | Object and version counts across the cluster; background work queues |
| Build | `garage_build_info`, `garage_replication_factor`, `target_info` | `version`, `rustversion` | Version shown in the header |

**Findings that shape the design:**

- **Series appear only once they're used.** Only GetObject, PutObject and
  DeleteObject existed, the endpoints the smoke test used. `api_s3_error_counter`
  and the `block_bytes_*` metrics were **absent**: no errors had happened yet,
  and the byte counters are created on first use (confirmed in M1, §10).
  The UI must treat "no series" as **"– (no data yet)"**, never as 0.
- **There is no host data.** Garage doesn't export CPU, memory, network or
  disk I/O. To get the htop half of the screen we must collect host stats
  ourselves (§3.2).
- **There is nothing per bucket.** Bucket size and object count come from
  the admin API (`GetBucketInfo`), which we already call.
- **Counters and histograms are totals since startup.** Rates and
  percentiles are worked out from the change between two scrapes. A counter
  that goes down means Garage restarted: show a "restarted" event and reset
  the history for that node.
- **Token:** clusters installed by garage-tui have `metrics_token` in their
  cluster file. The legacy legacy-node-1/legacy-node-2 cluster has none, and its
  `/metrics` is open without one (§10). We only ever *read* `config.json`.

### 1.2 Design ideas taken from htop 3.5 and macmon

| From | Idea | How we use it |
|---|---|---|
| htop | Meters in configurable columns at the top; styles bar / text / graph | Meter strip with one row per node (§4.1). `v` switches the style |
| htop | Sortable table under the meters, F-key footer, `/` search, `\` filter | Tables for S3 endpoints, RPC peers, Garage tables and buckets (§4.3) |
| htop 3.5 | Disk I/O as a two-part meter (rate + time busy); line editor for search/filter; `NO_COLOR`; `--no-meters` | Two-part disk meter; filter with a proper line editor; honour `NO_COLOR`; a compact mode for small windows |
| macmon | Metric tiles with history that switch between gauge and sparkline, showing avg and max | S3, latency, disk and network tiles (§4.2) |
| macmon | `d` detail toggle, `r` ratio mode, `?` help, interval set by `-i` | Same keys. We add `+`/`-` to change the interval while running (macmon lacks this) |
| macmon | Filter grammar: `,` OR, space AND, `!` NOT, `key:>value` | `/` filter on every table, e.g. `endpoint:Get p95:>50ms` |
| macmon | `Space` pauses: rows keep their order while values update | Stops the rows jumping around while you read them |
| macmon | `null` instead of 0 when a value can't be read; estimates are labelled | Show "–" for missing values; mark estimates with `~` |
| macmon | `pipe` (JSON lines) and `serve` (Prometheus) from the same data | `garage-tui monitor --json` headless mode (§5). No `serve` mode, because Garage already serves `/metrics` |

Sources: [macmon README](https://github.com/vladkens/macmon),
[macmon 0.8.2 docs](https://docs.rs/crate/macmon/0.8.2/source/readme.md),
[htop 3.5 release](https://linuxiac.com/htop-3-5-system-monitor-released-with-backtrace-screen-new-meters/),
[htop.dev](https://htop.dev/).

---

## 2. Non-goals

- Storing history: it's kept in memory only (a ring buffer). For long-term
  data, point a real Prometheus at `/metrics`.
- Alert delivery (email, Slack, etc.). Alerts are events in the event log
  and highlighted meters only.
- Per-process tables like htop's. Garage is a single process, so we show the
  container instead (§3.2).
- Running macmon on the Macs. It's a possible extra source for Stage B
  (§9), not part of the plan.

---

## 3. Data collection

### 3.1 Garage metrics (every node)

- Scrape each node through the **existing SSH connection**: `client.Dial` to
  `127.0.0.1:3903`, as the smoke test already does, then a plain Go HTTP GET.
  Nothing on the node changes and no port is opened. The token never leaves
  this Mac and is never logged.
- Parse the text format with a small parser of our own in
  `internal/metrics/` (about 150 lines, no Prometheus client dependency).
  Its golden test uses the linux-node scrape, with node IDs replaced by
  placeholders.
- Model: `Sample{At, Families}`, and `Delta(prev, cur)` → rates and
  histogram percentiles.

### 3.2 Host and container stats (every node, one SSH command per poll)

| Platform | Command | Gives |
|---|---|---|
| Linux | `cat /proc/stat /proc/meminfo /proc/loadavg /proc/net/dev /proc/diskstats /proc/uptime` (one exec) | CPU %, memory and swap, load, network rx/tx, disk read/write rate and % busy, uptime |
| macOS (Colima) | `sysctl -n vm.loadavg hw.memsize`, `vm_stat`, `netstat -ib`, `iostat -d -c 2` | Mac host figures. The VM's own figures come from `docker stats` |
| Both | `docker stats --no-stream --format '{{json .}}' garage` | CPU % and memory of the Garage container, its network and block I/O |

The pure parsers go in `internal/hoststats/` and are tested against captured
real output from each platform, as `internal/install/testdata` does today.

### 3.3 Poll cadence

| Data | Default | Why |
|---|---|---|
| Metrics + host stats | 2 s | Smooth sparklines; costs 2 SSH execs per node per poll |
| Admin API status/health | 5 s (as today) | Changes slowly |
| Buckets / keys / bucket info | 15 s | Each call is costly |

`+`/`-` change the fast interval within 1–10 s. `-interval` on the command
line still sets the starting value.

### 3.4 History

A ring buffer per series holds 15 minutes at the current interval. `w`
switches the window shown between 1m, 5m and 15m. Sparklines and avg/max
are computed over that window.

---

## 4. Screens

Monitor becomes three tabs: **1 OVERVIEW · 2 NODES · 3 ACTIVITY**. The
existing Overview and Nodes tabs are extended; Activity is new.

### 4.1 Meter strip (top of every Monitor tab; htop's header)

One row per node. Bars use the Mediumroast colours: green when fine,
yellow over 70 %, red over 90 %.

```
 legacy-node-1  CPU [|||||||      23%]  MEM [||||||||   4.1/16G]  DATA [|   2.1/465G]  NET ↓1.2M ↑340K  up 41d
 legacy-node-2      ✖ unreachable 4m12s (SSH: i/o timeout) · Garage: connected
 ────────────────────────────────────────────────────────────────────────────────────────────────────────
 HEALTH ● healthy   PARTITIONS 256/256 quorum   RESYNC queue 0 · errors 0   GARAGE v2.1.0 · rf 2
```

`v` switches between bar, text and graph styles. `--no-meters` and a
height under 30 rows hide the strip.

### 4.2 OVERVIEW: tiles (macmon)

A 2×3 grid. Each tile shows a sparkline of the chosen window plus
`now · avg · max`.

| Tile | Value | Turns yellow / red when |
|---|---|---|
| S3 requests | req/s, all endpoints | – |
| S3 latency | p95 across endpoints (`d` shows p50/p95/p99) | p95 > 250 ms / > 1 s |
| S3 errors | errors/s ("–" until the first error exists) | > 0 / > 1 % of requests |
| Disk I/O | host read/write MB/s + % busy (two-part, like htop 3.5) | busy > 70 % / > 90 % |
| Network | host rx/tx | – |
| Replication | resync queue length (+ errored blocks) | queue growing for 1 min / errored > 0 |

### 4.3 ACTIVITY: sortable tables (htop's process table)

`[` and `]` switch between tables. `s` cycles the sort column, `/` filters,
`Space` pauses the row order.

| Table | Columns |
|---|---|
| **S3 endpoints** | endpoint · req/s · total · p50 · p95 · errors/s |
| **RPC peers** | from → to · endpoint · req/s · p95 · timeouts |
| **Garage tables** | table · items · get/s · put/s · insert queue · GC queue · Merkle queue |
| **Buckets** | bucket · objects · size · (Δ since start) |

### 4.4 NODES

The existing node cards gain the host meters from §3.2, the container's CPU
and memory, data and metadata disk usage, and how long a disconnected
node has been disconnected.

### 4.5 Events (existing log, more sources)

Events are generated, not just polled: node disconnected/reconnected,
Garage restarted (a counter went down), resync queue growing, errored
blocks > 0, disk under 10 % free, first S3 error, scrape failed (e.g.
"401: metrics token missing").

### 4.6 Keys

| Key | Action |
|---|---|
| `1`–`3`, `tab` | Switch Monitor tabs |
| `v` | Meter/tile style: bar ↔ graph ↔ text |
| `d` | Detail (more percentiles, per-volume split) |
| `w` | History window 1m / 5m / 15m |
| `+` / `-` | Poll interval |
| `[` / `]` | Switch ACTIVITY table |
| `s` / `S` | Sort column / reverse |
| `/` | Filter (line editor; `,` OR, space AND, `!` NOT, `key:>value`) |
| `f` | Turn the filter on/off without losing its text |
| `Space` | Pause the row order |
| `?` | Help overlay |
| `esc` | Back to the menu |

`NO_COLOR=1` switches to plain text, with ▲▼ and labels in place of colour.

---

## 5. Headless mode

```
garage-tui monitor --json [-cluster NAME] [-i 2s] [-n 10]
```

Prints one JSON object per poll, with the same model the TUI uses.
Missing values are `null`. `-n 0` runs until interrupted. Useful for
scripts and for checking the TUI's numbers. No secrets are ever printed.

---

## 6. Code layout

```
garage-tui/internal/
  metrics/      parse.go (text format), delta.go (rates, histogram quantiles), testdata/
  hoststats/    linux.go, darwin.go, docker.go (pure parsers), testdata/
  history/      ring.go (fixed-size series, avg/max/sparkline points)
  poller/       + scrape step (metrics + host) on the fast interval
  tui/
    meters/     bar / graph / text renderers, sparkline
    screens/    activity.go (tables, sort, filter, pause)
    filter/     query grammar + line editor
```

---

## 7. Milestones

| # | Deliverable | Done when |
|---|---|---|
| **M1** | `internal/metrics` parser + delta, using the linux-node scrape as golden data. Find out whether the `block_bytes_*` and error counters only appear after use. Check the legacy cluster's metrics access (token / open) without writing anything | Tests pass; findings recorded in §10 |
| **M2** | Scrape over the SSH tunnel inside the poller; `monitor --json` | `garage-tui monitor --json -cluster linux-node -n 3` prints rates |
| **M3** | `internal/hoststats` for Linux + `docker stats`; meter strip | linux-node's meters match `htop` on the box within a few % |
| **M4** | History ring buffer, OVERVIEW tiles, sparklines, `v`/`w`/`+`/`-` | Tiles react to an S3 load (§8) within 2 polls |
| **M5** | ACTIVITY tables, sort, filter grammar, pause; event generation | Filter `endpoint:Put p95:>10ms` works; events fire for a stopped container |
| **M6** | macOS/Colima host stats (Stage B, mac-node-1) | NODES shows the Mac and VM figures, each labelled |

---

## 8. Testing

- Golden tests for each parser use captured real output (Linux, macOS,
  Garage `/metrics`), with identifiers scrubbed. No mocks of SSH or Docker
  (CLAUDE.md).
- **Load check**, like macmon's `stress`: a `garage-tui monitor --load`
  (or a small `go test -run TestLiveLoad`, gated like `TestLivePreflight`)
  writes and reads N objects in a throwaway bucket, then deletes them.
  We confirm the tiles move and the numbers match the load.
- A live test against linux-node only. Nothing is run against
  legacy-node-1/legacy-node-2 beyond read-only scrapes.

---

## 9. Risks and open questions

- **Polling load.** Two SSH execs per node every 2 s. They reuse the single
  connection, which should be fine, but M3 measures it.
- **Lazily created series.** Tiles must say "no data yet", not show 0. If the
  `block_bytes_*` metrics don't exist in v2, disk throughput comes from the
  host (`/proc/diskstats`) only.
- **Histogram resolution.** Percentiles come from the buckets Garage
  defines, so they're estimates and shown with `~`.
- **Legacy cluster.** legacy-node-1 runs v2.1.0, so its metric names may
  differ; M1 compares them. legacy-node-2 is unreachable over SSH right now, so
  its scrapes would come from a tunnel through legacy-node-1 or not at all. We
  show that honestly as "– (via legacy-node-1)" or "unreachable".
- **macOS.** Host figures differ between the Mac and the Colima VM. Should
  NODES show both? (Proposed: yes, labelled "host" and "VM".) Should we use
  macmon's `serve /metrics` for power and temperature on Apple Silicon when
  it's installed? (Proposed: later, optional.)

---

## 10. M1 findings (2026-12-07)

**Built.** `garage-tui/internal/metrics`:
- `Parse`: text format, histograms folded into their family, label escapes, `+Inf`.
- `Sample.Value`, `Sum`, `Has`, `LabelValues`, `Histogram`.
- `Histogram.Sub` and `Quantile` (Prometheus `histogram_quantile` interpolation), `Mean`.
- `Rate`, which handles restarts and series created between scrapes.
- `Fetch` over the SSH tunnel.

Golden tests use two real scrapes with node IDs scrubbed:
`testdata/garage-v2.6.0-single.txt` (linux-node) and
`testdata/garage-v2.1.0-dual.txt` (legacy-node-1).

`install.WithScratchBucket` was split out of the install smoke test so the
load check can reuse it. `TestLiveMetricsLoad`
(`GARAGE_TUI_LIVE_CLUSTER=linux-node`) writes, reads and deletes 3×2 MiB
random objects plus one request for a missing object, then reports the
metrics.

**Findings.**

1. **Series are created on first use, confirmed.** Before the load,
   linux-node had no `api_s3_error_counter`, `block_bytes_read`,
   `block_bytes_written`, `block_read_duration` or `block_write_duration`.
   All five appeared after it. Garage's source (v2.6.0
   `src/block/metrics.rs`, `src/api/common/generic_server.rs`,
   `src/rpc/metrics.rs`) also defines `block_resync_counter`,
   `block_resync_error_counter`, `block_resync_duration`,
   `block_resync_send/recv_counter`, `block_read_semaphore_timeouts`,
   `block_delete_counter`, `block_corruption_counter`,
   `rpc_timeout_counter`, `rpc_netapp_error_counter` and
   `rpc_garage_error_counter`. All of them only appear once they happen.
   The UI keeps one list of known names, so it can say "none yet" instead
   of "unknown metric".
2. **The install smoke test writes no blocks.** Its object is small, so
   Garage stores it inline in metadata, and the block counters stay absent
   after a fresh install. That is normal.
3. **Identical blocks are deduplicated.** Writing the same 4 MiB five times
   added only 4 MiB to `block_bytes_written`. The disk tile must say "disk
   writes", not "data uploaded". S3 upload volume isn't exported, so we
   don't claim it.
4. **v2.1.0 and v2.6.0 use the same names.** legacy-node-1 (v2.1.0) has 46
   families and linux-node (v2.6.0) has 42. Every difference comes from
   usage, not from renames: legacy-node-1 has multipart, resync, sync and
   delete activity. The one exception is `target_info`, which is new in
   v2.6. One parser serves both.
5. **The legacy cluster's `/metrics` is open.** legacy-node-1's `garage.toml`
   has no `metrics_token`, and `/metrics` returns 200 without a token.
   Metrics hold no secrets, but this is worth closing during the
   legacy1/legacy2 upgrade: add `metrics_token`, then put the token in
   `config.json`. Until then the monitor scrapes it without a token.
   v2.1.0 also counts its own `/metrics` hits as an admin API endpoint;
   v2.6.0 doesn't.
6. **Garage's view of a node is separate from our SSH view.**
   `cluster_layout_node_connected{id=…}` and `rpc_duration{from,to}` from
   legacy-node-1 show legacy-node-2 connected, with RPC latency to it, while SSH from
   this Mac to legacy-node-2 times out. The NODES card for legacy-node-2 can show both:
   "SSH ✖ · Garage ● connected, RPC p95 ~3 ms via legacy-node-1".
7. **Uploads through the SSH tunnel are slow.** PutObject of 2 MiB took
   about 2.5–4.7 s over Tailscale, roughly 0.5–1 MB/s. That is the tunnel,
   not Garage. Load checks should use small objects, and the UI must not
   present tunnel speed as cluster speed.
8. **Histogram buckets** run from 1 ms to 100 s (34 bounds) on both
   versions, so a percentile is accurate to its bucket, e.g. "p95 ~5 ms".
   It's shown with `~` as planned.

**Consequences for M2+:**
- `Fetch` takes an optional token: the cluster file's `metricsToken`, else none.
- A 401 is reported as "metrics token missing or wrong".
- NODES gets a "Garage view" line built from finding 6.

## 11. M2 notes (2026-12-07)

**Built.**
- `metrics.Derive` / `NodeStats`: the digested model, with `null` for "nothing to report".
- `metrics.Scraper`: remembers the previous scrape, so rates span poll intervals.
- `poller.Node.Metrics`: scraped alongside the admin API. A failed scrape is
  reported in `MetricsErr` and never marks the node unreachable.
- `internal/clusterconn`: shared by the shell and `monitor`.
- `garage-tui monitor --json [-cluster|-config] [-i 2s] [-n N]`.

Verified against linux-node (token) and the legacy cluster (no
token): legacy-node-1 reports Garage's view of both zones while legacy-node-2 is
unreachable over SSH.

**Findings for M3+.**
1. **A poll takes 3–5 s on linux-node over Tailscale**, about 2 s on
   the LAN. The metrics scrape is fast; most of the time goes on the four
   admin API calls, each a `docker exec` over SSH. So the cadence split in
   §3.3 is needed before tiles can update every 2 s: metrics on the fast
   tick, status/health every 5 s, buckets/keys every 15 s. Planned for M4.
2. **The first poll has no rates** (all `null`). The TUI should show "–"
   for one interval, or take a silent first reading when it connects.
3. **RPC peers are Garage node IDs.** Mapping them to host names uses
   `GetClusterStatus` (it has each node's ID and hostname). Needed before
   ACTIVITY's RPC table is readable. M3/M5.

## 12. M3 notes (2026-12-07)

**Built.**
- `internal/hoststats`. One SSH exec per poll reads `/proc` (stat, meminfo,
  loadavg, uptime, net/dev, diskstats) and the Garage container's cgroup v2
  files. It needs no sudo and writes nothing.
  - Network counts only the default-route interfaces (from
    `/proc/net/route`), so Docker bridges, veths and Tailscale aren't
    counted twice.
  - Disk I/O is for the block device holding Garage's data dir, found with
    `df` + `readlink`.
  - The container's full ID is looked up once with `docker inspect`, and
    again if the container is recreated.
  - Golden tests use real captures from linux-node and legacy-node-1.
- `internal/tui/meters`: htop-style `Bar` (green / yellow ≥70 % / red ≥90 %,
  "–" when unknown) and compact formats.
- `screens.MeterStrip`, shown on Monitor's OVERVIEW and NODES tabs on
  terminals of 30 rows or more:
  - one row per node: CPU, MEM, DATA, ↓↑ network, uptime;
  - unreachable nodes show the root cause and Garage's own view
    ("legacy-node-2 ✖ SSH unreachable (i/o timeout) · Garage: ● connected (via legacy-node-1)");
  - a summary line: health, quorum, resync, version and replication factor.
- `monitor --json` gains `host` / `hostError` per node.

**Checks.**
- **Memory matches htop.** On legacy-node-1, htop's Mem bar showed 4.73G and
  we report 4.75 GiB. htop's formula is total − free − buffers − (cached +
  SReclaimable − Shmem), which is *not* procps 4's `free` "used" (total −
  available: 9.0 GiB there).
- **Load matches htop exactly.**
- **CPU agrees with `top`** to within 0.2 points, on idle hosts.
- htop isn't installed on linux-node; it was checked against `top`/`free`.

**Findings for M4+.**
1. **Node IDs:** `/metrics` uses the first 16 hex digits of the node ID; the
   admin API uses all 64. Match by prefix (done in the strip; needed again
   for the RPC table).
2. **legacy-node-2's SSH error changes** between "i/o timeout" and "no route to
   host", which suggests a network problem at the time, not sshd.
3. **One more exec per node per poll.** Combined with finding 1 of §11,
   the M4 cadence split is the next priority.
4. **The Overview body now repeats** the health line from the strip. M4
   replaces it with the tiles.
5. Only Linux hosts are read. macOS nodes report "host stats aren't
   supported on Darwin yet" until M6 (done, §15).

## 13. M4 notes (2026-12-07)

**Built.**
- **Poll timing split.** `poller.Options` and `Cadence` (§3.3): metrics +
  host stats on every tick, status/health every 5 s, buckets/keys every
  15 s, and everything straight after a bucket/key change.
  `mergeSnapshot` carries over whatever a poll didn't fetch, including
  each node's admin-API reachability, and the event log only gets a line
  on status polls. The shell's default interval is now 2 s; `+`/`-` set
  1–10 s. `monitor --json` uses the same timing, with `statusFetched` /
  `listsFetched` and `null` admin fields in between.
- **`internal/history`.** 15 minutes per series in memory, gaps kept as
  gaps; `Summarize` (last/avg/max) and a 2-row block `Sparkline` (the
  highest value per column; empty columns stay blank).
- **OVERVIEW tiles** (`screens.Tiles`), 2×3 grid, or 3×2 when narrow:
  - S3 requests;
  - S3 latency p95 (worst node; yellow > 250 ms, red > 1 s);
  - S3 errors (yellow > 0, red > 1 % of requests);
  - disk I/O (r/w, busy % colour);
  - network;
  - resync (yellow only when the queue has been above zero and not
    falling for a minute; red on failed blocks).
  - `v` switches graph / bar ("% of peak") / text; `w` switches
    1m / 5m / 15m.
  - The old Overview panel became a one-line footer: nodes, buckets/keys,
    and the stale-data banner.

**Acceptance.** I ran `TestLiveMetricsLoad` against linux-node while
the shell was on OVERVIEW. Requests, latency, errors (the deliberate
404), disk, network and resync all moved within one or two polls.

**Findings.**
1. **A metrics-only poll takes ~2 s** against linux-node over
   Tailscale; a status poll ~3 s; the first full poll ~6 s. On the LAN
   it's faster. The 2 s default is about the floor over Tailscale.
2. **S3 p95 is Garage's server-side time**, which includes receiving the
   body. Over the slow SSH tunnel a 2 MiB PUT showed ~1.9–2.9 s. It's
   honest, but don't read it as disk latency.
3. **The resync queue rises briefly after deletes**, even on a 1-node
   cluster (up to 6 here, then drains). The trend rule avoids flagging
   that.
4. **legacy-node-1 has steady S3 traffic** (~0.7 req/s average, the vault
   buckets), so its tiles are live even when idle-looking.

## 14. M5 notes (2026-12-07)

**Built.**
- **ACTIVITY tab** (key `3`, between NODES and BUCKETS), with four tables
  you switch with `[` / `]`:
  - **S3**: per endpoint, summed over nodes. Shows req/s, total, p50/p95
    and errors.
  - **RPC**: Garage's node-to-node RPCs. From/to are host names, mapped
    via the admin API's full node IDs.
  - **TABLES**: Garage's metadata tables.
  - **BUCKETS**: objects, size, Δ since the view opened, and unfinished
    uploads. It uses `GetBucketInfo`, refreshed with the bucket/key lists
    every 15 s, for at most 50 buckets.
- **Sort.** `s` moves to the next column (text ascending, numbers
  descending); `S` reverses. Unknown values (`–`) always sort last.
- **Filter** (`internal/tui/filter`). `/` opens a line editor (cursor
  keys, ctrl+a/e/u/k/w, alt word moves); `f` turns the filter on or off.
  The grammar is macmon's:
  - `,` means OR and a space means AND; `!` negates a term.
  - `col:word` matches text containing the word; `col:=exact` matches
    exactly.
  - `col:>10ms` compares numbers, with units for durations, sizes and
    counts. A bare number means ≥.
  - Bad keys or units are reported on the filter line, along with the
    column names.
- **Pause** (Space) freezes every table's row order. Values keep
  updating; new rows wait, and the waiting count is shown next to
  ⏸ paused. Changing the sort while paused freezes the new order.
- **Generated events** (`internal/tui/events.go`). The log only gets a
  line when something changes, and each line is coloured by severity
  (✖ / ▲ / ●). Events cover:
  - a node becoming unreachable or reachable again, and the admin API
    going down or coming back;
  - health status changes;
  - metrics or host-stats scrapes failing and recovering;
  - Garage restarting (its counters dropped);
  - Garage losing or regaining its connection to another node;
  - resync failures appearing or clearing;
  - a volume with less than 10 % free;
  - the start of S3 errors on an endpoint;
  - the resync queue growing for a minute.
- The table area is a fixed height (rows padded), so the panel doesn't
  jump while you filter.

**Acceptance.**
- The filter `endpoint:Put p95:>10ms` is unit-tested and also worked
  live against the legacy cluster (`endpoint:Get` → 1 of 7).
- "Events fire for a stopped container" is **unit-tested only**:
  `TestEventsContainerStoppedAndStarted` covers the scrape failure, the admin API
  failure and the restart. A live check means stopping `garage` on
  linux-node, which hasn't been done.

**Findings.**
1. **pyte, the emulator behind the scripted pty captures, ignores
   `CSI n S` / `CSI n T`** (scroll up/down). Bubble Tea v2's renderer
   uses them inside a scroll region when rows move up. The result was
   "stale rows" in the captures that a real terminal never shows. The
   capture harness now implements both. Re-check this before blaming
   the renderer for leftover lines.
2. **legacy1's S3 traffic is almost all HeadBucket** (~0.9 req/s,
   129k since start); the vault client polls for its bucket.
   legacy-node-1→legacy-node-2 RPC p95 is ~46 ms.
3. **The legacy buckets:** vault-data (2379 objects, 144M), vault-backup
   (255, 91.4M), vault-metadata (6, 185K), and one bucket with no alias
   and nothing in it.
4. **The first frame of every rate is 0 / `–`**: a rate needs two
   scrapes, so with a 2 s tick the tables fill in after about 4 s.

## 15. M6 notes (2026-12-08)

**Built.**
- **`hoststats/darwin.go`.** For a node with `platform: darwin`, one SSH command reads the Mac. Everything runs as an unprivileged user, and the script avoids globs because the login shell is zsh.
  - **CPU:** `top -l 2 -n 0 -s 1` (the second sample).
  - **Memory:** `vm_stat`, counted the way Activity Monitor and macmon count "used".
  - **Load, uptime, swap:** `sysctl`.
  - **Network:** `netstat -ibn` on the default-route interface.
  - **Disk I/O:** `ioreg` IOBlockStorageDriver statistics for the physical disk under the data dir. The disk is found once with `diskutil` (APFS physical store) and cached.
- **The Colima VM.** At the same time, `colima ssh -- sh -c '<the Linux script>'` reads the VM, including the Garage container's cgroup.
  - `Stats` gains `platform`, `vm` and `vmError`.
  - On a Mac the container's figures are lifted into `container`, so the tiles, meter strip and `monitor --json` keep their shape.
  - If the VM read fails, the Mac's figures are still returned.
- **The Linux script falls back to the data mount's major:minor** (`mountpoint -d`). Colima mounts `/` from `/dev/root`, which matches no `/proc/diskstats` row.
- **NODES cards show labelled host lines:** `host:` (Linux), or `Mac:` and `VM:` (Colima), then `container:`. Each line has CPU of N cores, memory, load, network and disk r/w (busy % where there is one). The lines are cut to the card's width.

**Acceptance.** NODES on mac-node-1 shows the Mac line (16 cores, 26.8/128G, disk0) and the VM line (2 cores, 0.2/1.9G, vda1), each labelled, plus the container. The live test passes on mac-node-1 (darwin) and linux-node (Linux, unchanged). Golden tests use two scrubbed mac-node-1 captures.

**Findings.**
1. **No CPU ticks without root on macOS.** `ps -A -o %cpu` summed to 3 % while `top` read 11 %, because ps misses kernel time. So CPU comes from top's 1 s sample. A macOS host poll therefore takes about 1.2–1.5 s (the VM read runs alongside it). That's fine at the 2 s tick.
2. **Mac "used" memory matches macmon:** 27.3–27.4 GiB of 128 by both. `top`'s PhysMem "used" (78G) includes file cache.
3. **macOS has no disk busy %** (no io-ticks counter without root), so it's shown as none rather than 0, and the busy tile takes the worst Linux node.
4. **DATA in the meter strip is the Mac's whole volume** (569/926G). The data dir shares the Mac's data volume, and Garage reports the filesystem, not the 10 GiB layout capacity.
5. **Garage reported the container ID as its hostname** on both installs (mac-node-1 `786cae…`, linux-node `757845…`), so NODES never matched Garage's view to the node ("ssh ok, no garage status yet").
   - New installs now set `hostname:` in docker-compose.yml to the node's name (valid DNS names only, never an IP).
   - For existing single-node clusters, NODES pairs the one node with the one status entry.
   - The two existing containers keep their IDs until their compose file gets a `hostname:` line and the container is recreated. That's an operator decision: it restarts Garage.
6. **macmon 0.11** (`macmon pipe -s 1`, about 0.8 s) is installed on mac-node-1. It adds power, temperature and E/P-core figures. Not used: optional, and later.
