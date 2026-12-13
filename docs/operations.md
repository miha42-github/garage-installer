# Operations

**[← Documentation](README.md)**

Commands below use a cluster called `lab`. Every change to an installed cluster
shows its plan and waits for you to type the cluster name; `--confirm lab`
answers that in scripts. The same actions are under **Install**, **Maintain**
and **Uninstall** in the TUI.

## Prepare a node

Once per node, by an administrator. garage-tui logs in as an unprivileged
service user with an SSH key, and never uses sudo or passwords.

```bash
garage-tui node-setup --os ubuntu --host NODE
```

This prints the steps and changes nothing. Use `--os macos` for a Mac. The
install checks the node first and says how to fix whatever fails.

On macOS, Garage runs in the service user's own Colima, which nothing starts at
boot. After a reboot, run `colima start` as that user.

## Install

```bash
garage-tui install --silent --host NODE1 --host NODE2 --cluster lab --capacity 10
```

| Flag | Meaning |
|---|---|
| `--host` | Once for one node, twice for two |
| `--capacity` | GiB of storage each node offers (default 100) |
| `--version` | A Garage release; default is the newest |
| `--region` | S3 region clients sign with (default `us-east-1`) |
| `--workdir` | Where it goes on the node (default `~/garage`) |
| `--tls` | [HTTPS](https.md) once installed |

Run the same command again to resume an interrupted install.

## Buckets and keys

```bash
garage-tui -cluster lab
```

Under **Manage**: create a bucket, then press `u` to make a key that can read
and write it. The secret is shown once. These keys can't create buckets.

## Watch

```bash
garage-tui -cluster lab
```

**Monitor** shows health, metrics, host figures and S3 activity. For scripts:

```bash
garage-tui monitor --json -cluster lab -n 1
```

## Upgrade Garage

```bash
garage-tui upgrade --cluster lab
```

Moves to a newer release of the **same major version**, one node at a time,
checking each before going on.

- On two nodes, reads continue and writes fail while a node restarts.
- `--one-node` stops after one node; run the command again for the rest.
- Garage 2.5 and later can't be downgraded in place. `--rollback` restores the
  metadata copies, only while the upgrade is unfinished.

## Add a node

```bash
garage-tui add-node --cluster lab --host NEW_NODE
```

One node to two, or two to three, with a copy of the data on every node.

- **The service is down while it runs**, and writes are refused throughout.
- It raises the number of copies, which Garage doesn't officially support on an
  existing cluster. **Back up first.**
- Run it again to resume, or with `--rollback` while unfinished.
- If the cluster has HTTPS, run `tls enable` again afterwards.

## Back up

garage-tui has no backup command. Copy objects out with any S3 tool, for each
bucket, using a key that can read it:

```bash
aws --region us-east-1 --endpoint-url http://NODE:3900 s3 sync s3://BUCKET ./backup/BUCKET
```

More copies in a cluster protect against losing a node, not against deleting an
object.

## Restart

On a node, as the service user:

```bash
cd ~/garage && docker compose restart
```

## Uninstall

```bash
garage-tui uninstall --silent --cluster lab
```

Containers and image are removed and the data is **kept**. To delete the data
too, which cannot be undone:

```bash
garage-tui uninstall --silent --cluster lab --delete-data --confirm lab
```

## Adopt a Deno wizard cluster

```bash
garage-tui adopt --name lab --user SERVICE_USER
```

Writes a cluster file from what the nodes report; nothing on them changes.
`upgrade`, `add-node` and `tls` then work on it.

`uninstall` refuses an adopted cluster. To remove one, run this on each node, in
the wizard's work directory (`cluster.workdir` in the cluster file):

```bash
docker compose down
```

Its data stays on disk until you delete it. If HTTPS was turned on, also run
`docker compose down` in the `tls` folder inside the work directory.
