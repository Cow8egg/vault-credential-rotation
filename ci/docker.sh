#!/usr/bin/env bash
# Usage: bash ci/docker.sh (with both lab images built)
set -euo pipefail
name=rotation-$(openssl rand -hex 6)
cleanup(){
 local ids
 ids=$(docker ps -aq --filter "label=lab.rotation=$name")
 if [[ -n $ids ]]; then
   while read -r id; do docker rm -fv "$id" >/dev/null; done <<< "$ids"
 fi
 ids=$(docker ps -aq --filter "label=lab.rotation=$name")
 test -z "$ids"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
echo "Docker lab $name"
options=(--pull=never --label "lab.rotation=$name" --cap-drop ALL --security-opt no-new-privileges --read-only --tmpfs /tmp:rw,size=256m --memory 768m --pids-limit 256 --ulimit core=0)
docker run -d --name "$name" --network none "${options[@]}" rotation-controller:lab >/dev/null
docker run -d --name "$name-service" --network "container:$name" "${options[@]}" rotation-service:lab >/dev/null
docker logs -f "$name"
test "$(docker wait "$name")" = 0
