# Node.js examples

AWS SDK for JavaScript v3 against a Garage cluster. Needs Node.js 22 or newer,
and a bucket and key made in garage-tui's **Manage**.

```bash
npm ci
```

```bash
export GARAGE_ENDPOINT=http://NODE:3900 GARAGE_BUCKET=my-bucket GARAGE_ACCESS_KEY=YOUR_KEY_ID GARAGE_SECRET_KEY=YOUR_SECRET
```

Set `GARAGE_REGION` if the cluster doesn't use `us-east-1`. For an
`https://NODE:3443` endpoint, also:

```bash
export NODE_EXTRA_CA_CERTS=$HOME/.garage-installer/tls/CLUSTER_NAME/ca.crt
```

| File | Does | Run |
|---|---|---|
| `simple-upload.js` | Upload, list, download, delete | `node simple-upload.js` |
| `multipart-upload.js` | A large file in parts, with progress | `node multipart-upload.js FILE` |
| `express-middleware.js` | An upload API (no authentication; local only) | `node express-middleware.js` |
| `config.js` | The client settings the others share | |
