#!/bin/sh
# Links two people's own accounts of the lab's stand-in for plex.tv, each with
# a profile of its own mediastorm account, next to the main server: turns the
# feature on as the admin, then does what a user does in the web client
# (start linking, approve the PIN) and waits until both servers are listed,
# present and have their certificate. Run it again to check, or to link again
# after "plexlab plextv" was restarted. Needs "plexlab plextv", bridge/link.sh.
# Usage (Git Bash, in plexlab/): sh bridge/own.sh
set -e
lab=${COMPOSE_PROJECT_NAME:-plexlab}
api=http://127.0.0.1:32703
fake=${PLEXLAB_PLEXTV:-http://127.0.0.1:32700}
token=lab-$(date +%s)-$$
db() { docker exec $lab-bridge-db-1 psql -qAt -U mediastorm -c "$1"; }
session() { db "insert into sessions(token,account_id,is_master,expires_at,user_agent) values ('$1','$2',$3,now()+interval '10 minutes','plexlab')"; }
trap 'db "delete from sessions where token like '"'"'$token%'"'"'" >/dev/null' EXIT
call() { curl -sf -X "$1" -H "Cookie: ${COOKIE:-strmr_admin_session}=$2" -H "Authorization: Bearer $2" -H 'Content-Type: application/json' ${4:+-d "$4"} "$api$3"; }
session "$token" master true
state() { call GET "$token" /admin/api/plex-bridge; }
settings=$(state | sed 's/^{"settings":\({.*}\),"status":.*/\1/; s/,"ownAccounts":[a-z]*//; s/,"ownAccountPorts":"[^"]*"//')
call PUT "$token" /admin/api/plex-bridge "${settings%\}},\"ownAccounts\":true,\"ownAccountPorts\":\"32420-32422\"}" >/dev/null
known=$(curl -sf "$fake/_lab/state")
for who in mum loner; do
  [ -n "$(db "select 1 from accounts where username='lab$who'")" ] ||
    call POST "$token" /admin/api/accounts "{\"username\":\"lab$who\",\"password\":\"$(od -An -N12 -tx1 /dev/urandom | tr -d ' \n')\"}" >/dev/null
  account=$(db "select id from accounts where username='lab$who'")
  profile=$(db "select id from users where account_id='$account' order by created_at limit 1")
  mine=$token-$who
  session "$mine" "$account" false
  link=/api/users/$profile/plex-account
  # The stand-in forgets everything when it stops.
  case "$known" in *"\"owner\":\"lab$who\""*) ;; *) call DELETE "$mine" "$link" >/dev/null 2>&1 || true;; esac
  if call GET "$mine" "$link" | grep -q '"linked":true'; then echo "lab$who: already linked"; continue; fi
  code=$(call POST "$mine" "$link/link" | sed -n 's/.*code=\([0-9A-Za-z]*\).*/\1/p')
  [ -n "$code" ] || { echo "lab$who: no PIN"; exit 1; }
  curl -sf -X POST "$fake/_lab/approve" -d "{\"User\":\"lab$who\",\"Code\":\"$code\"}"
done
for i in $(seq 1 60); do
  own=$(state | sed 's/.*"own":\[/[/')
  [ "$(printf '%s' "$own" | tr '}' '\n' | grep '"state":"linked"' | grep '"listed":true' | grep '"present":true' | grep -c '"certificate":')" = 2 ] && { echo linked; exit 0; }
  sleep 2
done
echo "not linked in time:"; printf '%s\n' "$own" | tr ',' '\n' | grep -E 'state|listed|present|certificate|error'; exit 1
