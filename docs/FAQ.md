# FAQ

**[← Back to Documentation](README.md)**

- [What secrets does a Garage cluster have, and where do they live?](#what-secrets-does-a-garage-cluster-have-and-where-do-they-live)
- [How do I rotate the RPC secret and admin token?](#how-do-i-rotate-the-rpc-secret-and-admin-token)
- [A secret was committed to git. What now?](#a-secret-was-committed-to-git-what-now)

---

## What secrets does a Garage cluster have, and where do they live?

| Secret | What it protects | Where it lives |
|---|---|---|
| `rpc_secret` | Node-to-node traffic. Anyone with it who can reach a node's RPC port (3901) can join the cluster. | `garage.toml` on **every** node (it must be identical on all nodes). |
| `admin_token` | The admin API on port 3903: full control of buckets, keys and layout. | `garage.toml` on every node, under `[admin]`. |
| `metrics_token` (if set) | Read access to `/metrics` on port 3903. | `garage.toml`, under `[admin]`. |
| Access key secrets | S3 access to buckets. | Stored inside Garage; shown once when the key is created. |

On the operator's machine, the installers keep a copy of `rpc_secret` and `admin_token` so they can manage the cluster afterwards:

- Deno wizard: `~/.garage-installer/config.json`.
- garage-tui (Phase 3 onwards): `~/.garage-installer/clusters/<cluster>.json`.

These files should be mode `0600` (`chmod 600 <file>`) and must **never** be committed to git, copied into test fixtures, or pasted into issues. The repo's `.gitignore` excludes the known file names. That stops accidents, not copies made by hand.

---

## How do I rotate the RPC secret and admin token?

Rotate both whenever either may have been exposed, for example after a commit to a public repo. Rotation doesn't touch your data, buckets, keys or layout. Node identity is a separate key stored in each node's metadata directory, not the RPC secret.

**Expect a short outage.** Nodes with the new `rpc_secret` can't talk to nodes still on the old one, so restart all nodes together. On a 2-node cluster, writes stop as soon as one node restarts anyway.

The steps below are for clusters installed by the Deno wizard. Those use Docker Compose, with `garage.toml` and `docker-compose.yml` in the workdir. The default workdir is `~/storage/garage`; check `cluster.workdir` in your config file. Run everything from the operator machine. Replace `node-a node-b` with your SSH host aliases.

### 1. Back up the local config file

```bash
cp -p ~/.garage-installer/config.json ~/.garage-installer/config.json.pre-rotation-$(date +%F)
```

```bash
chmod 600 ~/.garage-installer/config.json ~/.garage-installer/config.json.pre-rotation-*
```

### 2. Generate new secrets (kept in shell variables, never echoed)

```bash
NEW_RPC=$(openssl rand -hex 32); NEW_ADMIN=$(openssl rand -hex 32)
```

Keep this terminal open until step 6. If you close it, the new values exist only in the edited `garage.toml` files.

### 3. Write them into `garage.toml` on every node

The secrets go over SSH **on stdin**, so they don't appear in the remote process list or in shell history. A dated backup of each `garage.toml` is kept next to it.

```bash
for node in node-a node-b; do
  printf '%s\n%s\n' "$NEW_RPC" "$NEW_ADMIN" | ssh "$node" '
    read -r RPC; read -r ADM
    cd ~/storage/garage || exit 1
    cp -p garage.toml "garage.toml.pre-rotation-$(date +%F)"
    sed -i -e "s/^rpc_secret = .*/rpc_secret = \"$RPC\"/" \
           -e "s/^admin_token = .*/admin_token = \"$ADM\"/" garage.toml
    chmod 600 garage.toml "garage.toml.pre-rotation-$(date +%F)"
    grep -c -e "^rpc_secret = \"$RPC\"" -e "^admin_token = \"$ADM\"" garage.toml'
done
```

Each node should print `2`, meaning both lines were replaced. If a node prints anything else, stop and look at that node's `garage.toml` before restarting anything.

`sed -i` as written is GNU sed (Linux nodes). If `garage.toml` also has a `metrics_token`, rotate it the same way with a third value.

### 4. Restart all nodes together

```bash
for node in node-a node-b; do ssh "$node" 'cd ~/storage/garage && docker compose restart garage' & done; wait
```

### 5. Check the cluster came back with the new secrets

```bash
ssh node-a 'docker exec garage /garage status'
```

All nodes should be listed as connected. Then check that the new admin token works and the old one doesn't:

```bash
printf '%s' "$NEW_ADMIN" | ssh node-a 'read -r T; curl -s -o /dev/null -w "%{http_code}\n" -H "Authorization: Bearer $T" http://localhost:3903/v2/GetClusterHealth'
```

This should print `200`. The same command with the old token should print `403`.

### 6. Update the local config file

```bash
NEW_RPC="$NEW_RPC" NEW_ADMIN="$NEW_ADMIN" python3 -c '
import json, os
p = os.path.expanduser("~/.garage-installer/config.json")
c = json.load(open(p))
c["cluster"]["rpcSecret"] = os.environ["NEW_RPC"]
c["cluster"]["adminToken"] = os.environ["NEW_ADMIN"]
json.dump(c, open(p, "w"), indent=2)
os.chmod(p, 0o600)'
```

Then open garage-tui (`garage-tui`, no flags) and check the cluster shows healthy.

### 7. Clean up

```bash
unset NEW_RPC NEW_ADMIN
```

Once you're satisfied, delete the `garage.toml.pre-rotation-*` backups on each node and the `config.json.pre-rotation-*` backup locally. They contain the **old** secrets, which you're rotating because they're compromised.

---

## A secret was committed to git. What now?

1. **Rotate first.** Use the steps above. Once a secret has been pushed to a public repo, assume it has been copied. Removing it from git doesn't make it secret again.
2. **Remove it from the repo history.** Rewrite the affected commits so the values are no longer in any branch, then force-push. Everyone with a clone must then reset their branches to the rewritten ones (`git fetch && git reset --hard origin/<branch>`), or the old commits can be pushed back by accident.
3. **Ask GitHub to purge cached copies.** After a force-push, GitHub can still serve the old commits by SHA, including through pull-request refs, until it garbage-collects them. GitHub Support can remove them on request (see GitHub's guide to removing sensitive data from a repository).
4. **Stop it happening again.** Use fake values in test fixtures (for example `0000…0001`), keep real config files in `~/.garage-installer/` and out of the repo, and keep the `.gitignore` entries.

This happened in this repo on 2026-12-07. The legacy-node-1/legacy-node-2 cluster's `rpc_secret` and `admin_token` had been committed in a migrated config file and copied into a garage-tui test fixture. Both were removed from history that day. Those two values are due to be rotated, using the steps above, as part of the planned legacy-node-1/legacy-node-2 upgrade.
