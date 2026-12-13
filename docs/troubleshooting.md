# Troubleshooting

**[← Documentation](README.md)**

## Clients

**`AuthorizationHeaderMalformed ... unexpected scope`**
The client signed for another region. The message names the one expected. For
the AWS CLI, pass `--region us-east-1`: a saved profile may say otherwise.

**`certificate verify failed`, or `unable to get local issuer certificate`**
The client doesn't trust your authority. See [HTTPS](https.md).

**Certificate doesn't match the host name**
You connected by a name the certificate lacks. Run
`garage-tui tls enable --cluster lab --name THAT_NAME`.

**`AccessDenied`**
The key has no permission on that bucket (**Manage**, KEYS, `g`). An unfinished
`add-node` also withholds write permission until it finishes or is rolled back.

**Uploads fail but downloads work**
On two nodes, one is down. Writes need both.

**Nothing works after a reboot (macOS)**
Colima doesn't start at boot. Run `colima start` as the service user.

## Installing

Each failed check prints its fix. Common ones:

| Check | Cause and fix |
|---|---|
| Platform | SSH as the service user doesn't work. `ssh garage@NODE` must log in with a key. |
| Service user | The user has admin rights. Use a dedicated unprivileged user. |
| Docker daemon | The user isn't in the `docker` group (Linux), or has no running Colima (macOS). |
| Docker Compose | Install the Compose plugin. |
| Existing container | Something named `garage` is already there. The installer won't touch it. |
| Ports | 3900 to 3903 must be free. |
| Disk space | Lower `--capacity` or free space. |
| Workdir | It exists and isn't empty. Choose another or remove a leftover. |

An interrupted install resumes when you run the same command again.

## A change stopped part-way

`upgrade` and `add-node` keep a checkpoint. Run the same command to resume, or
with `--rollback`. Until then other changes to that cluster are refused.

## Looking closer

On a node, as the service user:

```bash
docker exec garage /garage status
```

```bash
docker logs --tail 100 garage
```

With HTTPS, the proxy's log:

```bash
docker logs --tail 100 garage-tls
```

On a Mac, if `docker` isn't found over SSH, use `/usr/local/bin/docker` or
`/opt/homebrew/bin/docker`.

Still stuck: [open an issue](https://github.com/miha42-github/garage-installer/issues).
Remove host names, addresses and secrets first.
