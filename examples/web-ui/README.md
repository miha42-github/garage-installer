# Web UI

[Garage UI](https://github.com/Noooste/garage-ui) is a third-party, MIT-licensed
React interface for Garage: buckets, keys, cluster health, and uploading and
downloading objects. It isn't part of this project or of Garage.

```bash
./run.sh CLUSTER_NAME
```

Open `http://localhost:8080` and paste the cluster's admin token. On macOS this
copies it:

```bash
plutil -extract cluster.adminToken raw ~/.garage-installer/clusters/CLUSTER_NAME.json | tr -d '\n' | pbcopy
```

To browse a bucket, create it and give a key access to it first, here or in
garage-tui's **Manage**.

- With HTTPS on, the UI's server talks S3 to the cluster over TLS, trusting only
  your cluster's authority. The page in your browser is plain HTTP on this
  computer.
- **The admin token gives full control of the cluster**, and the admin API is not
  encrypted. Use this with development clusters on a network you trust.
- The image is pinned. Set `GARAGE_UI_IMAGE` to try a newer one.

**Tried:** against a two-node cluster with HTTPS on macOS, the script started the
UI and it answered; the dashboard loaded from the same `docker run` command.
Uploads through the UI and clusters without HTTPS have not been tried.
