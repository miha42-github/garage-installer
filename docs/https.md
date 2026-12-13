# HTTPS

**[← Documentation](README.md)**

Garage doesn't serve HTTPS. garage-tui puts a small
[Caddy](https://caddyserver.com/) proxy on every node, on port **3443**, in
front of the S3 API. Garage isn't restarted or changed, and port 3900 stays open
without encryption.

## Turn it on

```bash
garage-tui tls enable --cluster lab
```

Or add `--tls` to `install --silent`, or use the TUI: the HTTPS setting at
install, or **Maintain** later.

| Flag | Meaning |
|---|---|
| `--port` | Another port than 3443 |
| `--name` | Another DNS name or address clients use; repeatable |

It ends by writing and reading an object on each node over HTTPS, then prints
the client settings.

## Certificates

A private certificate authority is created on your computer in
`~/.garage-installer/tls/lab/`. Its key never leaves it; keep it safe. Each node
gets a certificate for its host name, its address, `localhost` and any
`--name`. Certificates last 825 days.

**Renew**, or pick up a new name or node, by running `tls enable` again. The
authority stays the same, so clients need no change.

To look at what a node is serving:

```bash
openssl s_client -connect NODE:3443 -servername NODE -CAfile ~/.garage-installer/tls/lab/ca.crt </dev/null 2>/dev/null | openssl x509 -noout -serial -dates
```

## Make clients trust it

Give each client `ca.crt`. Never give it `ca.key`.

**AWS CLI** (name the region: your profile's default may be for something else):

```bash
aws --region us-east-1 --endpoint-url https://NODE:3443 --ca-bundle ~/.garage-installer/tls/lab/ca.crt s3 ls
```

`export AWS_CA_BUNDLE=/path/to/ca.crt` does the same for a whole shell.

**Node.js** reads this when it starts:

```bash
export NODE_EXTRA_CA_CERTS=/path/to/ca.crt
```

**Java** uses its own trust store. Copy it, add the authority to the copy:

```bash
cp "$JAVA_HOME/lib/security/cacerts" garage-truststore
```

```bash
keytool -importcert -noprompt -alias garage-lab -file ca.crt -keystore garage-truststore -storepass changeit
```

Then start the JVM with
`-Djavax.net.ssl.trustStore=/path/to/garage-truststore -Djavax.net.ssl.trustStorePassword=changeit`.
This has not been tried with a Java client.

## Turn it off

```bash
garage-tui tls disable --cluster lab
```

Removes the proxies; the authority stays on your computer. `uninstall` removes
them too.
