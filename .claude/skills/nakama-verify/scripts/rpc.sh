#!/usr/bin/env bash
# Authenticate a device against the local Nakama server and call an RPC.
# Usage: rpc.sh <rpc_id> [json_payload] [device_id]
#   json_payload  the RPC payload as JSON text, e.g. '{"slot":1}'; '' for none
#   device_id     reuse to act as the same player; default is a new random device
set -euo pipefail

rpc_id="${1:?usage: rpc.sh <rpc_id> [json_payload] [device_id]}"
payload="${2:-}"
device_id="${3:-$(uuidgen)}"
host="${NAKAMA_HOST:-127.0.0.1:7350}"
server_key="${NAKAMA_SERVER_KEY:-defaultkey}"

auth=$(curl -sS --fail-with-body "http://${host}/v2/account/authenticate/device?create=true" \
  --user "${server_key}:" \
  -H 'Content-Type: application/json' \
  --data "$(jq -nc --arg id "$device_id" '{id: $id}')")
token=$(jq -r '.token' <<<"$auth")
if [[ -z "$token" || "$token" == "null" ]]; then
  echo "authentication failed: $auth" >&2
  exit 1
fi

# The HTTP RPC body is the payload encoded as a JSON string.
body=$(jq -nc --arg p "$payload" '$p')
echo "device_id=${device_id}" >&2
curl -sS -w '\nHTTP %{http_code}\n' "http://${host}/v2/rpc/${rpc_id}" \
  -H "Authorization: Bearer ${token}" \
  -H 'Content-Type: application/json' \
  --data "$body"
