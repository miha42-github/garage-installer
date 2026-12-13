#!/bin/bash
# Put a static website in a bucket. Settings: see common.sh.
#
#   ./website-hosting.sh example     upload a two-page sample site
#   ./website-hosting.sh deploy DIR  upload DIR, removing files no longer in it
#
# Serving it needs one command on a node, which garage-tui has no setting for:
#   docker exec garage /garage bucket website --allow BUCKET
# Garage then serves it on port 3902 to requests for BUCKET.web.garage.
# Use a bucket made for the website: everything in it becomes public.
set -euo pipefail

usage() { sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'; exit 1; }
[ $# -ge 1 ] || usage
command=$1
source "$(dirname "$0")/common.sh"

deploy() {
  [ -f "$1/index.html" ] || { echo "no index.html in $1" >&2; exit 1; }
  s3 sync "$1" "s3://$GARAGE_BUCKET/" --delete
  node=${GARAGE_ENDPOINT#*://}; node=${node%%:*}
  echo
  echo "Once website access is allowed for the bucket (see the top of this script):"
  echo "  curl -H 'Host: $GARAGE_BUCKET.web.garage' http://$node:3902/"
}

case $command in
  example)
    site=$(mktemp -d)
    trap 'rm -rf "$site"' EXIT
    echo '<h1>Hello from Garage</h1><p><a href="about.html">About</a></p>' > "$site/index.html"
    echo '<p>A static page served by Garage. <a href="index.html">Home</a></p>' > "$site/about.html"
    deploy "$site" ;;
  deploy)
    [ $# -eq 2 ] || usage
    deploy "$2" ;;
  *)
    usage ;;
esac
