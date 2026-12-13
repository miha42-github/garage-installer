# Shared setup for the AWS CLI examples; sourced, not run.
#
#   GARAGE_ENDPOINT    http://NODE:3900, or https://NODE:3443 with HTTPS
#   GARAGE_ACCESS_KEY  and GARAGE_SECRET_KEY, from garage-tui's Manage
#   GARAGE_BUCKET      a bucket that key can read and write
#   GARAGE_REGION      the cluster's region (default us-east-1; "garage" on wizard clusters)
#   GARAGE_CA          path to ca.crt, for HTTPS
#
# Everything is passed in the environment: your saved AWS profiles are not changed.

command -v aws >/dev/null || { echo "The AWS CLI isn't installed." >&2; exit 1; }
: "${GARAGE_ENDPOINT:?set it, e.g. http://NODE:3900}"
: "${GARAGE_ACCESS_KEY:?set it to an access key ID}"
: "${GARAGE_SECRET_KEY:?set it to the secret of that key}"
: "${GARAGE_BUCKET:?set it to a bucket the key can read and write}"

export AWS_ACCESS_KEY_ID="$GARAGE_ACCESS_KEY"
export AWS_SECRET_ACCESS_KEY="$GARAGE_SECRET_KEY"
export AWS_DEFAULT_REGION="${GARAGE_REGION:-us-east-1}"
export AWS_REGION="$AWS_DEFAULT_REGION"
unset AWS_SESSION_TOKEN AWS_PROFILE
[ -z "${GARAGE_CA:-}" ] || export AWS_CA_BUNDLE="$GARAGE_CA"

s3() { aws --endpoint-url "$GARAGE_ENDPOINT" s3 "$@"; }
s3api() { aws --endpoint-url "$GARAGE_ENDPOINT" s3api "$@"; }
