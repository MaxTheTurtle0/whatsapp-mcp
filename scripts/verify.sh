#!/usr/bin/env bash
set -euo pipefail
admin=${ADMIN_URL:-http://127.0.0.1:8780}
agent=${MCP_URL:-http://127.0.0.1:8781/mcp}
probe(){ curl --max-time 10 -fsS "$@"; }
probe "$admin/healthz" | python3 -c 'import json,sys;sys.exit(json.load(sys.stdin).get("ok") is not True)'
code=$(curl --max-time 10 -sS -o /dev/null -w '%{http_code}' -X POST "$agent" -d '{}')
[[ "$code" == 401 ]] || { echo "Expected 401 without agent key, got $code" >&2; exit 1; }
code=$(curl --max-time 10 -sS -o /dev/null -w '%{http_code}' "${agent%/mcp}/pair")
[[ "$code" == 404 ]] || { echo "Pairing must stay private. Expected 404, got $code" >&2; exit 1; }
if [[ -n ${AGENT_KEY_FILE:-} ]]; then
  key=$(<"$AGENT_KEY_FILE")
  [[ "$key" =~ ^[a-zA-Z0-9_-]+$ ]] || exit 1
  printf 'Authorization: Bearer %s\n' "$key" | probe -H @- -H 'Content-Type: application/json' "$agent" \
    -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' |
    python3 -c 'import json,sys; t={x["name"] for x in json.load(sys.stdin)["result"]["tools"]}; print(len(t),"tools");sys.exit("get_status" not in t)'
fi
if [[ ${1:-} != --unpaired ]]; then
  probe "$admin/readyz" | python3 -c 'import json,sys;sys.exit(json.load(sys.stdin).get("ready") is not True)'
fi
echo 'Checks passed'
