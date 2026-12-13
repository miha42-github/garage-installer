#!/bin/bash
#
# Browse a garage-tui cluster with Garage UI (https://github.com/Noooste/garage-ui),
# a third-party React web interface. It runs on this computer only, at
# http://localhost:8080, and uses HTTPS to the cluster if `tls enable` was run.
#
# Usage: ./run.sh CLUSTER_NAME      (Ctrl+C stops it)
# Needs: Docker and Python 3.

set -euo pipefail

cluster=${1:?usage: $0 CLUSTER_NAME}
base="$HOME/.garage-installer"
file="$base/clusters/$cluster.json"
image=${GARAGE_UI_IMAGE:-noooste/garage-ui:v0.15.0}
[ -f "$file" ] || { echo "no cluster file: $file" >&2; exit 1; }

# One field per line: first node, HTTPS port (or empty), region, admin token.
{ read -r host; read -r tls_port; read -r region; read -r token; } < <(python3 -I -c '
import json, sys
c = json.load(open(sys.argv[1]))
print(c["nodes"][0]["host"])
print((c.get("tls") or {}).get("port", ""))
print(c["cluster"].get("s3Region") or "garage")
print(c["cluster"]["adminToken"])
' "$file")

# Exported and named below, so the token isn't in the process's arguments.
export GARAGE_UI_GARAGE_ADMIN_TOKEN="$token"

args=(--rm --name garage-ui -p 127.0.0.1:8080:8080
  -e GARAGE_UI_GARAGE_ADMIN_TOKEN
  -e "GARAGE_UI_GARAGE_ADMIN_ENDPOINT=http://$host:3903"
  -e "GARAGE_UI_GARAGE_REGION=$region")

if [ -n "$tls_port" ]; then
  args+=(-e "GARAGE_UI_GARAGE_ENDPOINT=$host:$tls_port"
    -e GARAGE_UI_GARAGE_USE_SSL=true
    -v "$base/tls/$cluster/ca.crt:/ca.crt:ro" -e SSL_CERT_FILE=/ca.crt)
  echo "S3: https://$host:$tls_port"
else
  args+=(-e "GARAGE_UI_GARAGE_ENDPOINT=$host:3900" -e GARAGE_UI_GARAGE_USE_SSL=false)
  echo "S3: http://$host:3900 (no HTTPS on this cluster)"
fi

echo "Open http://localhost:8080 and log in with the cluster's admin token"
echo "(cluster.adminToken in $file)."
exec ${DOCKER:-docker} run "${args[@]}" "$image"
