# FAQ

**[← Documentation](README.md)**

## What secrets does a cluster have, and where are they?

| Secret | What it protects | Where |
|---|---|---|
| `rpc_secret` | Node-to-node traffic. With it and access to port 3901, a machine can join the cluster. | `garage.toml` on every node, identical |
| `admin_token` | The admin API on 3903: full control of buckets, keys and layout. | `garage.toml`, under `[admin]` |
| `metrics_token` | Reading `/metrics`. | `garage.toml`, under `[admin]` |
| Access key secrets | S3 access to buckets. | Inside Garage; shown once at creation |
| HTTPS authority key | Signing certificates your clients trust. | `~/.garage-installer/tls/NAME/ca.key`, your computer only |

garage-tui keeps the first three in `~/.garage-installer/clusters/NAME.json`
(mode 0600). The wizard used `~/.garage-installer/config.json`. Never commit
either, copy them into test fixtures or paste them into an issue.

## How do I rotate the RPC secret and admin token?

Rotate both whenever either may have been exposed. Data, buckets and access keys
are unaffected. **Expect a short outage:** all nodes must restart together.

garage-tui has no command for this, and **these steps have not been run as
written** against a garage-tui cluster. Try them on a throwaway cluster first.
They assume Linux nodes (GNU `sed`; on macOS use `sed -i ''`) and the default
work directory `~/garage`. Replace `node-a node-b` with your nodes.

Generate new values in shell variables, without printing them. Keep the
terminal open until the end:

```bash
NEW_RPC=$(openssl rand -hex 32); NEW_ADMIN=$(openssl rand -hex 32)
```

Write them into `garage.toml` on every node, over SSH standard input so they
stay out of process lists. Each node should print `2`:

```bash
for node in node-a node-b; do
  printf '%s\n%s\n' "$NEW_RPC" "$NEW_ADMIN" | ssh "garage@$node" '
    read -r RPC; read -r ADM
    cd ~/garage || exit 1
    cp -p garage.toml garage.toml.pre-rotation
    sed -i -e "s/^rpc_secret = .*/rpc_secret = \"$RPC\"/" \
           -e "s/^admin_token = .*/admin_token = \"$ADM\"/" garage.toml
    grep -c -e "^rpc_secret = \"$RPC\"" -e "^admin_token = \"$ADM\"" garage.toml'
done
```

Restart all nodes together:

```bash
for node in node-a node-b; do ssh "garage@$node" 'cd ~/garage && docker compose restart' & done; wait
```

Put the same values in your cluster file (`lab` here):

```bash
NEW_RPC="$NEW_RPC" NEW_ADMIN="$NEW_ADMIN" python3 -c '
import json, os
p = os.path.expanduser("~/.garage-installer/clusters/lab.json")
c = json.load(open(p))
c["cluster"]["rpcSecret"] = os.environ["NEW_RPC"]
c["cluster"]["adminToken"] = os.environ["NEW_ADMIN"]
json.dump(c, open(p, "w"), indent=2)'
```

Check that `garage-tui -cluster lab` shows it healthy, then
`unset NEW_RPC NEW_ADMIN` and delete `garage.toml.pre-rotation` on each node: it
holds the old secrets.

## A secret was committed to git. What now?

1. **Rotate first.** Once pushed to a public repository, assume it was copied.
2. **Remove it from history:** rewrite the commits, force-push, and have every
   clone reset to the rewritten branches.
3. **Ask GitHub Support** to purge cached copies; old commits stay reachable by
   SHA until then.
4. **Prevent it:** fake values in test fixtures, real config only in
   `~/.garage-installer/`, and keep the `.gitignore` entries.
