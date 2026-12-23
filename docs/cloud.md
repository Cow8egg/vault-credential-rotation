# Running the rotation experiment on managed Kubernetes

Use the local drill first. The GKE and AKS modes are optional operator paths for a dedicated non-production cluster. Neither has a recorded cloud run. They create real Kubernetes resources and require registry access. Infrastructure, storage and image transfer can incur costs.

## Scope and permissions

The [Job](../deploy/job.yaml) runs PostgreSQL and Vault alongside the Java service in one Pod. Its contents are disposable. No external database, production Vault or cloud database password is used. On Kubernetes, the Java container presents a projected token with audience `rotation`. Vault uses a separate projection for the API server's TokenReview check. Never expose the Pod over an Ingress.

Choose a Linux cluster supporting [native sidecars](https://kubernetes.io/docs/concepts/workloads/pods/sidecar-containers/) and projected service-account tokens. Use Kubernetes 1.33 or later for stable sidecar support. Match the build machine's container architecture to the nodes. An existing registry and a working cloud-specific kubectl login are prerequisites.

The operator needs permission to create and remove a temporary namespace, ServiceAccount, Job, ClusterRole and ClusterRoleBinding, plus read Job status and Pod logs. Creating the role and binding also requires authority to delegate the specified `tokenreviews.create` permission. This cluster-level permission is significant. Run only on an approved test cluster. The application does not need registry write privileges or cluster administration.

## Publish two images to a private registry

With the local dependencies from the [README](../README.md), run `bash lab build`. Scan both images and their build inputs before upload. Select one destination. Use existing credential helpers with short-lived credentials and a repository-scoped writer.

- **Google Cloud.** For Artifact Registry, set `REGISTRY_PATH` to a Docker repository such as `europe-west3-docker.pkg.dev/PROJECT/REPOSITORY`, replacing the uppercase fields. Set `MODE=gke`. The GKE node identity needs repository read access. See [authentication](https://docs.cloud.google.com/artifact-registry/docs/docker/authentication) and [push and pull guidance](https://docs.cloud.google.com/artifact-registry/docs/docker/pushing-and-pulling).
- **Microsoft Azure.** Set `REGISTRY_PATH` to the approved ACR login server plus a project prefix, for example `REGISTRY.azurecr.io/rotation`, with the actual lowercase server name. Set `MODE=aks`. Authorize the kubelet identity for pull access. Check the registry permission mode before choosing classic AcrPull or [repository-scoped ABAC roles](https://learn.microsoft.com/en-us/azure/container-registry/container-registry-rbac-abac-repository-permissions).

The following commands upload both images. Use a fresh tag for each build. Resolve immutable digests from the reviewed push results and confirm them in the registry.

```bash
set -eu
: "${REGISTRY_PATH:?set the private registry prefix}"
tag="lab-$(git rev-parse --short HEAD)-$(openssl rand -hex 4)"
for component in controller service; do
  remote="$REGISTRY_PATH/rotation-$component:$tag"
  docker tag "rotation-$component:lab" "$remote"
  docker push "$remote"
done
```

## Run one job and verify cleanup

Use a dedicated kubeconfig file containing only the approved context. Compare the cluster name and API endpoint against an independent platform inventory. Do not derive approval from the current kubectl context. Set `KUBECONFIG`, `APPROVED_CONTEXT` and `APPROVED_SERVER` as exported variables. Assign `CONTROLLER_SHA` and `SERVICE_SHA` the 64 hexadecimal digits printed for each registry digest, without the prefix.

```bash
: "${KUBECONFIG:?}" "${APPROVED_CONTEXT:?}" "${APPROVED_SERVER:?}"
: "${CONTROLLER_SHA:?}" "${SERVICE_SHA:?}" "${MODE:?}" "${REGISTRY_PATH:?}"
kubectl --kubeconfig "$KUBECONFIG" --context "$APPROVED_CONTEXT" cluster-info
bash deploy/kube.sh "$MODE" "$APPROVED_CONTEXT" \
  "$REGISTRY_PATH/rotation-controller@sha256:$CONTROLLER_SHA" \
  "$REGISTRY_PATH/rotation-service@sha256:$SERVICE_SHA"
```

Record the random lab name. Require a zero exit, Kubernetes authentication and the final pass marker. Check that the named namespace, ClusterRoleBinding and ClusterRole are gone. After an interruption inspect their names, creation times, binding subject and owning context before deleting only the lab resources, binding first. Remove the two disposable registry tags under the registry's retention policy. The script never deletes a managed cluster or registry.

For image pull failures, check registry permissions, digest and architecture. For authentication failures, check the service account's namespace, projected audience, mounted CA, DNS and API connectivity. Avoid printing service-account tokens or dumping Pod environments.

## When native identity is simpler

| Option | Who authorizes a fresh login | Operational question |
|---|---|---|
| Vault database engine | Vault creates a short-lived PostgreSQL role under a narrowly delegated issuer | Can the service replace its pool before expiry, and how long can old sessions continue? |
| [Cloud SQL automatic IAM database authentication](https://docs.cloud.google.com/sql/docs/postgres/iam-authentication) | A Cloud SQL connector obtains and refreshes access tokens for the mapped principal | Does a fresh connection succeed after refresh and stop succeeding after IAM removal? |
| [Azure Database for PostgreSQL with managed identity](https://learn.microsoft.com/en-us/azure/postgresql/flexible-server/how-to-connect-with-managed-identity) | Entra issues an access token for a principal mapped to a database role | When does a changed assignment affect new connections versus already established sessions? |

For one managed database, native authentication can remove the need to operate a separate credential issuer. Vault can be useful when the same lease and audit policy must span heterogeneous databases. A fair comparison holds the traffic and pool limits constant and records fresh connections, existing sessions and in-flight work separately. These comparisons are proposed experiments. Deploying this Job to GKE or AKS still exercises Vault and the bundled PostgreSQL instance.
