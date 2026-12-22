#!/bin/sh
# Links the test instance to the lab's stand-in for plex.tv the way an owner
# does: start linking on the admin page, approve the PIN, then wait until the
# server is listed and present. The plex.direct certificate comes with the
# first link; after linking again the bridge asks only a day after its last
# request, so the script does not wait for it. Skipped when the stand-in
# already knows the server. Also puts the lab's profile mapping and published
# address into the settings, which an older build may have dropped. Needs
# "plexlab plextv".
# Usage (Git Bash, in plexlab/): sh bridge/link.sh
set -e
lab=${COMPOSE_PROJECT_NAME:-plexlab}
api=http://127.0.0.1:32703
fake=${PLEXLAB_PLEXTV:-http://127.0.0.1:32700}
token=lab-$(date +%s)-$$
db() { docker exec $lab-bridge-db-1 psql -qAt -U mediastorm -c "$1"; }
db "insert into sessions(token,account_id,is_master,expires_at,user_agent) values ('$token','master',true,now()+interval '10 minutes','plexlab')"
trap 'db "delete from sessions where token='"'"'$token'"'"'" >/dev/null' EXIT
call() { curl -sf -X "$1" -H "Cookie: ${COOKIE:-strmr_admin_session}=$token" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' ${3:+-d "$3"} "$api$2"; }
machine=$(curl -sf http://127.0.0.1:32702/identity | sed -n 's/.*machineIdentifier="\([^"]*\)".*/\1/p')
profile=$(db "select id from users order by created_at limit 1")
# The owner and the managed child see the lab's profile; the friend has none
# and must be refused.
call PUT /admin/api/plex-bridge "{\"enabled\":true,\"serverName\":\"mediastorm lab\",\"localNetworks\":[\"0.0.0.0/0\"],\"localProfileId\":\"$profile\",\"profiles\":{\"1001\":\"$profile\",\"1002\":\"$profile\"},\"publishUrls\":[\"http://127.0.0.1:32702\"]}" >/dev/null
state() { call GET /admin/api/plex-bridge; }
if curl -sf "$fake/_lab/state" | grep -q "\"machineIdentifier\":\"$machine\"" && state | grep -q '"linked":true'; then
  echo "already linked"
else
  call POST /admin/api/plex-bridge/unlink >/dev/null 2>&1 || true
  url=$(call POST /admin/api/plex-bridge/link | sed -n 's/.*"url":"\([^"]*\)".*/\1/p')
  code=$(printf '%s' "$url" | sed -n 's/.*code=\([0-9A-Za-z]*\).*/\1/p')
  [ -n "$code" ] || { echo "no PIN in $url"; exit 1; }
  curl -sf -X POST "$fake/_lab/approve" -d "{\"User\":\"labowner\",\"Code\":\"$code\"}"
fi
for i in $(seq 1 60); do
  s=$(state)
  case "$s" in *'"linked":true'*'"listed":true'*'"present":true'*'"certificate":'*) echo linked; exit 0;; esac
  sleep 2
done
echo "not linked in time:"; printf '%s\n' "$s" | tr ',' '\n' | grep -E 'linked|listed|present|certificate|error'; exit 1
