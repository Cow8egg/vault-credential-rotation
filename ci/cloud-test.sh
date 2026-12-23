#!/usr/bin/env bash
# Usage: bash ci/cloud-test.sh. Exercises only the invocation contract with a fake kubectl.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -f "$tmp"/{kubectl,config,calls}; rmdir "$tmp"' EXIT
export KUBECONFIG="$tmp/config" CALLS="$tmp/calls" APPROVED_CONTEXT=fixture APPROVED_SERVER=https://fixture.invalid
cat > "$tmp/kubectl" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
[[ $1 == --kubeconfig && $2 == "$KUBECONFIG" && $3 == --context && $4 == fixture ]]
shift 4
if [[ $1 == config ]]; then echo https://fixture.invalid; exit 0; fi
shift
echo "$1 $2" >> "$CALLS"
if [[ $1 == create && $2 == -f ]]; then
 doc=$(cat)
 if [[ $doc == *"kind: ClusterRoleBinding"* && $FAULT == conflict ]]; then exit 1; fi
 if [[ $doc == *"kind: Job"* ]]; then
   [[ $doc == *"$REGISTRY/controller@sha256:"* && $doc == *"$REGISTRY/service@sha256:"* ]]
   if [[ $FAULT == changed ]]; then echo changed >> "$KUBECONFIG"; fi
 fi
elif [[ $1 == -n && $3 == get ]]; then echo '1/'
elif [[ $1 == -n && $3 == logs ]]; then echo 'authenticated kubernetes=true PASS'
fi
STUB
chmod 700 "$tmp/kubectl"
export PATH="$tmp:$PATH"
test "$(command -v kubectl)" = "$tmp/kubectl"
for mode in gke aks; do
 export REGISTRY=europe-west3-docker.pkg.dev/demo/lab
 if [[ $mode == aks ]]; then REGISTRY=fixture.azurecr.io/lab; fi
 for FAULT in none conflict changed endpoint; do
   export FAULT
   : > "$CALLS"
   : > "$KUBECONFIG"
   server=$APPROVED_SERVER
   if [[ $FAULT == endpoint ]]; then server=https://wrong.invalid; fi
   result=0
   APPROVED_SERVER=$server bash deploy/kube.sh "$mode" fixture "$REGISTRY/controller@sha256:$(printf '%064d' 1)" "$REGISTRY/service@sha256:$(printf '%064d' 2)" >/dev/null || result=$?
   if [[ $FAULT == none ]]; then
     test "$result" = 0
     test "$(grep -c ^delete "$CALLS")" = 3
   else
     test "$result" != 0
     case $FAULT in
       endpoint) test ! -s "$CALLS" ;;
       changed) test "$(grep -c ^delete "$CALLS")" = 0 ;;
       conflict) test "$(grep -c ^delete "$CALLS")" = 2; test "$(grep -c '^delete clusterrolebinding' "$CALLS")" = 0 ;;
     esac
   fi
 done
done
echo 'Cloud command contracts passed (stub only)'
