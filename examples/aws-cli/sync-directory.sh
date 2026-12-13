#!/bin/bash
# Back up and restore folders with `aws s3 sync`. Settings: see common.sh.
#
#   ./sync-directory.sh backup DIR [NAME]     a new dated copy of DIR
#   ./sync-directory.sh update DIR [NAME]     add new and changed files to one copy
#   ./sync-directory.sh list                  what is there
#   ./sync-directory.sh restore PREFIX DIR    copy one back into DIR
set -euo pipefail

usage() { sed -n '2,7p' "$0" | sed 's/^# \{0,1\}//'; exit 1; }
[ $# -ge 1 ] || usage
command=$1
source "$(dirname "$0")/common.sh"

exclude=(--exclude ".git/*" --exclude "node_modules/*" --exclude "*.tmp")
folder() { [ -d "$1" ] || { echo "not a folder: $1" >&2; exit 1; }; }

case $command in
  backup)
    [ $# -ge 2 ] || usage; folder "$2"
    to="${3:-$(basename "$2")}-$(date +%Y%m%d-%H%M%S)"
    s3 sync "$2" "s3://$GARAGE_BUCKET/backups/$to/" "${exclude[@]}"
    echo "backed up to backups/$to" ;;
  update)
    [ $# -ge 2 ] || usage; folder "$2"
    s3 sync "$2" "s3://$GARAGE_BUCKET/backups/${3:-$(basename "$2")}/" "${exclude[@]}" ;;
  list)
    s3 ls "s3://$GARAGE_BUCKET/backups/" ;;
  restore)
    [ $# -eq 3 ] || usage
    mkdir -p "$3"
    s3 sync "s3://$GARAGE_BUCKET/backups/$2/" "$3" ;;
  *)
    usage ;;
esac
