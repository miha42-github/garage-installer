# Clients

**[← Documentation](README.md)**

Every S3 client needs four things:

| Setting | Value |
|---|---|
| Endpoint | `http://NODE:3900`, or `https://NODE:3443` with [HTTPS](https.md) |
| Region | The cluster's: `us-east-1` unless chosen otherwise; `garage` on wizard clusters |
| Addressing | **Path-style** |
| Access key | From **Manage** in garage-tui |

Any node will do. Clients don't switch nodes by themselves: put a load balancer
or a retry over the node list in front if you need that.

A key from **Manage** can read and write its bucket but can't create buckets, so
make buckets there first.

## AWS CLI

Environment variables leave your saved profiles alone:

```bash
export AWS_ACCESS_KEY_ID=YOUR_KEY_ID AWS_SECRET_ACCESS_KEY=YOUR_SECRET AWS_DEFAULT_REGION=us-east-1
```

```bash
aws --endpoint-url http://NODE:3900 s3 ls
```

For a permanent setup, use a named profile, in `~/.aws/config`:

```ini
[profile garage]
region = us-east-1
endpoint_url = http://NODE:3900
s3 =
    addressing_style = path
```

```bash
aws configure --profile garage
```

## Node.js (AWS SDK v3)

```js
import { S3Client } from '@aws-sdk/client-s3';

const s3 = new S3Client({
  endpoint: process.env.GARAGE_ENDPOINT,
  region: process.env.GARAGE_REGION || 'us-east-1',
  forcePathStyle: true,
  credentials: {
    accessKeyId: process.env.GARAGE_ACCESS_KEY,
    secretAccessKey: process.env.GARAGE_SECRET_KEY,
  },
});
```

Runnable programs, including uploads through Express and multipart uploads, are
in [`examples/nodejs/`](../examples/nodejs/README.md). Keep access keys on the
server; give browsers presigned URLs instead.

## Java and other SDKs

Set the four values above; for the trust store see [HTTPS](https.md). With
Hadoop's S3A, set `fs.s3a.path.style.access=true`.

## Web UI

[`examples/web-ui/`](../examples/web-ui/README.md) runs a third-party browser
interface. Garage 2.6 also has a console on the admin port,
`http://NODE:3903/ui/`, which takes the admin token.

## Static websites

See [`examples/aws-cli/website-hosting.sh`](../examples/aws-cli/website-hosting.sh).
garage-tui has no website setting; allowing it takes a command on a node.
