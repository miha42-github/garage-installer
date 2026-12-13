#!/bin/bash
# Upload, list, download, copy, presign and delete with the AWS CLI.
# It only touches keys under "example/" in the bucket, and removes them.
# Settings: see common.sh.
set -euo pipefail
source "$(dirname "$0")/common.sh"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
dest="s3://$GARAGE_BUCKET/example"

echo "Hello from Garage" > "$work/hello.txt"
echo '{"message": "JSON data"}' > "$work/data.json"

echo "== upload"
s3 cp "$work/hello.txt" "$dest/hello.txt"
s3 cp "$work/data.json" "$dest/data/data.json" --content-type application/json --metadata author=example

echo "== list"
s3 ls "$dest/" --recursive

echo "== download and compare"
s3 cp "$dest/hello.txt" "$work/back.txt"
cmp "$work/hello.txt" "$work/back.txt" && echo "identical"

echo "== copy inside the bucket, and read metadata"
s3 cp "$dest/hello.txt" "$dest/copy/hello.txt"
s3api head-object --bucket "$GARAGE_BUCKET" --key example/data/data.json

echo "== presigned URL (valid 5 minutes)"
url=$(aws --endpoint-url "$GARAGE_ENDPOINT" s3 presign "$dest/hello.txt" --expires-in 300)
curl -fsS ${GARAGE_CA:+--cacert "$GARAGE_CA"} "$url"

echo "== remove what this script made"
s3 rm "$dest/" --recursive
