#!/usr/bin/env bash
# deploy.sh: put kv on microlambda through its API, as a script or CI would.
#
# It creates the function the first time, makes sure it has a WRITE_KEY
# secret, then uploads this folder and deploys it, waiting for the build.
#
#   MICROLAMBDA_TOKEN  an API token for all your functions (or put it in
#                      ~/.config/microlambda/token); needed to create one
#   CONSOLE            the console (default https://console.lite.fern91.com)
#   FUNCTION           the function's name (default kv)
#   WRITE_KEY          the write key to set; default: one made for you the
#                      first time and kept in .write-key, next to this script
set -euo pipefail
cd "$(dirname "$0")"
CONSOLE="${CONSOLE:-https://console.lite.fern91.com}"
NAME="${FUNCTION:-kv}" # not $NAME: WSL sets that to the machine's name
API="$CONSOLE/api/v1/functions"
token_file="$HOME/.config/microlambda/token"
TOKEN="${MICROLAMBDA_TOKEN:-}"
if [[ -z "$TOKEN" && -f "$token_file" ]]; then TOKEN="$(tr -d '[:space:]' < "$token_file")"; fi
[[ "$TOKEN" == mlt_* ]] || { echo "no API token: set MICROLAMBDA_TOKEN or put one in $token_file" >&2; exit 1; }

api() { curl -sS -H "Authorization: Bearer $TOKEN" "$@"; }

# 1. the function, unless it's there already
code="$(api -o /dev/null -w '%{http_code}' "$API/$NAME")"
case "$code" in
  200) echo "== $NAME exists" ;;
  404) api --fail-with-body -X POST -H 'Content-Type: application/json' \
         -d "{\"name\": \"$NAME\"}" "$API" > /dev/null
       echo "== created $NAME" ;;
  *)   echo "GET $API/$NAME answered $code" >&2; exit 1 ;;
esac

# 2. its WRITE_KEY secret, set before the deploy so the first start has it
if [[ -n "${WRITE_KEY:-}" ]]; then
  key="$WRITE_KEY"
elif [[ -f .write-key ]]; then
  key="$(cat .write-key)"
else
  key="$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')"
  (umask 077 && printf '%s\n' "$key" > .write-key)
  echo "== made a write key: it's in $(pwd)/.write-key"
fi
have="$(api --fail-with-body "$API/$NAME/secrets")"
if [[ -n "${WRITE_KEY:-}" || "$have" != *'"WRITE_KEY"'* ]]; then
  api --fail-with-body -X PUT -H 'Content-Type: application/json' \
    -d "{\"value\": \"$key\"}" "$API/$NAME/secrets/WRITE_KEY"
  echo "== set the WRITE_KEY secret"
fi

# 3. upload the project and deploy it, waiting up to 50s for the build
echo "== uploading and deploying"
out="$(tar -czf - main.go go.mod go.sum fn.conf |
  api -X PUT -H 'Content-Type: application/gzip' --data-binary @- -w '\n%{http_code}' \
    "$API/$NAME/source?deploy=true&wait=50")"
code="${out##*$'\n'}"
body="${out%$'\n'*}"
result="$(sed -n 's/.*"result": *"\([a-z_]*\)".*/\1/p' <<< "$body" | head -1)"
message="$(sed -n 's/.*"message": *"\([^"]*\)".*/\1/p' <<< "$body" | head -1)"
case "$code" in
  200) url="$(sed -n 's/.*"url": *"\([^"]*\)".*/\1/p' <<< "$body" | head -1)"
       echo "== deployed: ${url:-$NAME is live}" ;;
  202) echo "== $result: $message" ;;
  *)   echo "== not deployed ($code, ${result:-error}): ${message:-$body}" >&2; exit 1 ;;
esac
