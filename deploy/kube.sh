#!/usr/bin/env bash
# Usage: bash deploy/kube.sh kind | {gke|aks} CONTEXT CONTROLLER_DIGEST SERVICE_DIGEST
set -euo pipefail
name=rotation-$(openssl rand -hex 6)
mode=${1:-}
tmp=$(mktemp -d)
job="$tmp/job.yaml"
cluster=false
namespace=false
role=false
binding=false
k(){
 if [[ $mode != kind ]]; then
   [[ $(shasum -a 256 < "$KUBECONFIG") == "$fingerprint" ]] || return 2
   [[ $(kubectl --kubeconfig "$KUBECONFIG" --context "$context" config view --minify -o 'jsonpath={.clusters[0].cluster.server}') == "$APPROVED_SERVER" ]] || return 2
 fi
 kubectl --kubeconfig "$KUBECONFIG" --context "$context" --request-timeout=30s "$@"
}
cleanup(){
 local result=$?
 if [[ $cluster == true ]]; then
   kind delete cluster --name "$name" || result=1
 elif [[ $namespace == true ]]; then
   if [[ $binding == true ]]; then k delete clusterrolebinding "$name" --ignore-not-found || result=1; fi
   if [[ $role == true ]]; then k delete clusterrole "$name" --ignore-not-found || result=1; fi
   k delete namespace "$name" --timeout=90s --ignore-not-found || result=1
 fi
 rm -f "$job" "$tmp/config"
 rmdir "$tmp"
 exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
echo "Kubernetes lab $name"
case "$mode" in
 kind)
 export KUBECONFIG="$tmp/config"
 context="kind-$name"
 controller=rotation-controller:lab
 service=rotation-service:lab
 [[ $# == 1 ]] || exit 2
 clusters=$(kind get clusters)
 if grep -Fxq "$name" <<< "$clusters"; then exit 2; fi
 cluster=true
 kind create cluster --name "$name" --image kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5 --wait 120s
 kind load docker-image --name "$name" "$service" "$controller"
 ;;
 gke|aks)
 [[ $# == 4 && ${APPROVED_CONTEXT:-} == "$2" && -n "$2" && -f ${KUBECONFIG:-} ]] || exit 2
 [[ ${APPROVED_SERVER:-} == https://* ]] || exit 2
 fingerprint=$(shasum -a 256 < "$KUBECONFIG")
 context=$2
 controller=$3
 service=$4
 registry='[a-z0-9-]+-docker\.pkg\.dev'
 if [[ $mode == aks ]]; then registry='[a-z0-9-]+\.azurecr\.io'; fi
 for image in "$controller" "$service"; do
   [[ $image =~ ^${registry}/[a-z0-9_./-]+@sha256:[a-f0-9]{64}$ ]] || exit 2
 done
 k auth can-i create namespaces
 k auth can-i create clusterrolebindings
 ;;
 *) echo "See docs/cloud.md for explicit cluster options."; exit 2 ;;
esac
sed -e "s|LAB_NAME|$name|g" -e "s|SERVICE_IMAGE|$service|g" -e "s|CONTROLLER_IMAGE|$controller|g" deploy/job.yaml > "$job"
k create namespace "$name"
namespace=true
create_doc(){
 awk -v target="$1" '/^---$/{n++;next} n+1 == target {print}' "$job" | k create -f -
}
create_doc 1
create_doc 2
role=true
create_doc 3
binding=true
create_doc 4
for i in {1..100}; do
 outcome=$(k -n "$name" get job drill -o 'jsonpath={.status.succeeded}/{.status.failed}')
 [[ $outcome == 1/* || $outcome == */1 ]] && break
 sleep 2
done
trace=$(k -n "$name" logs job/drill -c controller)
printf '%s\n' "$trace"
[[ $outcome == 1/* && $trace == *"authenticated kubernetes=true"* && $trace == *" PASS" ]]
