#!/bin/sh
# Rebuilds the test instance from the worktree and waits until it answers.
lab=${COMPOSE_PROJECT_NAME:-plexlab}
docker compose --profile bridge restart bridge >/dev/null 2>&1
for i in $(seq 1 100); do
  curl -s -o /dev/null -m 2 http://127.0.0.1:32702/identity && echo ready && exit 0
  [ "$(docker inspect -f '{{.State.Running}}' $lab-bridge-1)" = true ] || break
  sleep 2
done
docker logs --tail 15 $lab-bridge-1 2>&1; exit 1
