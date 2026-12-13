# Examples

| Folder | What |
|---|---|
| [`aws-cli/`](aws-cli/) | `basic-usage.sh`, `sync-directory.sh`, `website-hosting.sh` |
| [`nodejs/`](nodejs/README.md) | AWS SDK v3: simple and multipart uploads, an Express upload API |
| [`web-ui/`](web-ui/README.md) | A browser interface for a cluster |

You need a cluster, and from garage-tui's **Manage** a bucket with a key that
can read and write it. Connection settings are in
[`docs/clients.md`](../docs/clients.md).

## AWS CLI

```bash
export GARAGE_ENDPOINT=http://NODE:3900 GARAGE_BUCKET=my-bucket GARAGE_ACCESS_KEY=YOUR_KEY_ID GARAGE_SECRET_KEY=YOUR_SECRET
```

```bash
./aws-cli/basic-usage.sh
```

For HTTPS use `https://NODE:3443` and also:

```bash
export GARAGE_CA=$HOME/.garage-installer/tls/CLUSTER_NAME/ca.crt
```

The scripts pass everything in the environment and don't change your saved AWS
profiles.
