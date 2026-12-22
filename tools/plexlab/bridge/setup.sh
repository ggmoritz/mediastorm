#!/bin/sh
# Prepares the test instance: libraries of the lab, bridges on. Local only.
# Usage (Git Bash, in plexlab/): sh bridge/setup.sh
set -e
lab=${COMPOSE_PROJECT_NAME:-plexlab}
api=http://127.0.0.1:32703
token=lab-$(date +%s)-$$
db() { docker exec $lab-bridge-db-1 psql -qAt -U mediastorm -c "$1"; }
db "insert into sessions(token,account_id,is_master,expires_at,user_agent) values ('$token','master',true,now()+interval '10 minutes','plexlab')"
call() { curl -sf -X "$1" -H "Cookie: ${COOKIE:-strmr_admin_session}=$token" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' ${3:+-d "$3"} "$api$2"; }
have=$(call GET /admin/api/library/libraries)
for l in movies:movie:Movies shows:show:"TV Shows"; do
  dir=${l%%:*}; rest=${l#*:}; type=${rest%%:*}; name=${rest#*:}
  case "$have" in *"/data/$dir"*) continue;; esac
  call POST /admin/api/library/libraries "{\"name\":\"$name\",\"type\":\"$type\",\"rootPath\":\"/data/$dir\",\"rootPaths\":[\"/data/$dir\"]}" >/dev/null
done
for id in $(call GET /admin/api/library/libraries | grep -o '"id":"[^"]*"' | cut -d'"' -f4); do call POST "/admin/api/library/libraries/$id/scan" '{}' >/dev/null; done
# The lab signs in by address: no plex.tv account is involved.
profile=$(db "select id from users order by created_at limit 1")
call PUT /admin/api/plex-bridge "{\"enabled\":true,\"serverName\":\"mediastorm lab\",\"localNetworks\":[\"0.0.0.0/0\"],\"localProfileId\":\"$profile\"}"
echo
sleep 8
call GET /admin/api/library/libraries | tr ',' '\n' | grep -E 'name"|lastScan(Status|Discovered|Matched|Error)'
docker exec -i $lab-bridge-1 python3 - http://127.0.0.1:7777 $token < bridge/livetv.py # needs "plexlab tuner"
db "delete from sessions where token='$token'"
export PLEXLAB_TOKEN=$(docker exec $lab-pms-1 sh -c 'sed -n "s/.*PlexOnlineToken=\"\([^\"]*\)\".*/\1/p" "/config/Library/Application Support/Plex Media Server/Preferences.xml"')
# Titles and pictures come from the reference server (seed.py says why).
docker exec -i -e PLEXLAB_TOKEN $lab-bridge-1 python3 - <bridge/seed.py | docker exec -i $lab-bridge-db-1 psql -qAt -U mediastorm
