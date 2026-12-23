# Vault credential rotation

Revoking a password doesn’t tell an operator what an already-open connection can still do. This lab rotates real Vault credentials and checks fresh logins, existing sessions and in-flight work separately.

On PostgreSQL 17, an old transaction **still committed 1.209 seconds after revocation**. This is a lower bound. The probe stopped there. A second trial terminated exactly two sessions and aborted one transaction.

| Policy after Vault revokes one lease | New login | Old idle session | Open transaction |
|---|---|---|---|
| Disable login | Denied | Query succeeded | Committed |
| Also terminate that role’s sessions | Denied | Disconnected | Aborted |

[Measured Docker and Kubernetes traces](docs/evidence.md) · [Cloud deployment](docs/cloud.md) · [Security boundaries](docs/security.md)

## Run the experiment

Use Bash on Linux or macOS with JDK 21, Go 1.27.5, Docker with BuildKit for Linux arm64 or amd64, curl, OpenSSL and shasum. Allow 2 GiB for the running containers plus build space. The build downloads locked libraries, base images and Alpine security updates. No cloud account, development Vault server or existing database is required.

```bash
bash lab verify
```

This compiles both programs, runs checks and starts a disposable lab. Look for these lines near the end. The first failure is intentional.

```text
password-only requests=1 failed=1 repair=swap
swap requests=3 failed=0 overlap=true transaction=committed
renewal=failed admission=refused
vault=resumed automatic_recovery=true
disabled_roles_retired=7 orphaned_roles=0
PASS
```

The runner removes its containers and volumes automatically. A repeated run with cached dependencies took 27.3 seconds including compilation and cleanup. After building, `bash lab docker` runs offline with no published ports. Use `bash lab build` for compilation, checks and image creation only. Reserve the local tags `rotation-controller:lab` and `rotation-service:lab` for this checkout. Finish building before starting concurrent experiments.

## What changes at rotation

```text
Go controller ── loopback HTTP ──► Java 21 service ── HikariCP ─┐
     │                                  │                     │
     ├───────────── TLS ────────────────►Vault                 │
     │                                   │ creates roles      │
     └───────────── pgx ────────────────►PostgreSQL ◄──────────┘
```

1. The [bootstrap](controller/bootstrap.go) configures the PostgreSQL secrets engine, revokes its root token and proves the probe cannot obtain application credentials. The [controller](controller/main.go) checks database permissions with real queries.
2. Vault runs a custom `NOLOGIN` revocation statement. The [emergency function](controller/schema.sql) will only terminate sessions of a disabled, generated reader. Termination costs the open transaction. The experiment checks that a different role can still read.
3. Updating only a pool password leaves the original login name in place. After eviction the mismatched pair fails. The [Java service](service/src/drill/Service.java) recovers by building and querying a replacement pool. A second swap deliberately holds a transaction open. Go observes both identities in PostgreSQL before releasing the borrower, then checks that only the new one remains.
4. Go pauses the Vault process during renewal. At the nine-second lease deadline the service refuses new reads with HTTP 503. It retries issuance after expiry and resumes reads when Vault returns. No permanent password is available to the service.

These are deliberately chosen revocation semantics. A different plugin configuration, a proxy or different database permissions can change the outcome.

## Kubernetes and CI

After building, `bash lab kind` repeats the experiment in a new disposable cluster. Install kind 0.33.0 and kubectl 1.38.0. Allow space for the pinned Kubernetes 1.37 node image and both loaded images. The script uses a private temporary kubeconfig. Look for `authenticated kubernetes=true`, then `PASS` and cluster deletion. Docker uses a short-lived application token. The Kubernetes variant authenticates with a projected service-account token.

GitHub Actions and GitLab CI invoke `bash lab verify`. GitLab requires a dedicated ephemeral Linux x86_64 shell runner tagged `rotation-isolated` with these tools plus Python 3, Git, tar and sha256sum. Give it a disposable Docker daemon and no deployment credentials. The [guard](ci/guard.sh) checks full history, index and generated files. The [audit](ci/audit.sh) checks dependencies, Dockerfile and Kubernetes configuration. Hosted CI and cloud results are separate from the local measurements.

## Troubleshooting and removal

- **Authentication failed** — check local CPU pressure, system clock and image architecture. For Kubernetes check TokenReview permission, DNS and the projected audience. Leave token contents and raw server logs private.
- **Failed at swap or outage** — confirm sufficient CPU and memory. The test uses bounded waits. Repeat with `bash lab docker` on an idle engine. Failure means the experiment did not establish the guarantee.
- **Interruption** — a normal interrupt requests cleanup. After a hard kill inspect only containers with label `lab.rotation=<printed-name>`. Remove those verified containers with `docker rm -fv`. For an abandoned kind cluster confirm the exact printed name before using `kind delete cluster --name` with a separate temporary kubeconfig.
- **Build products** — delete the local `.build/` directory and remove the two reserved image tags with `docker image rm rotation-service:lab rotation-controller:lab` when no runs are active. Shared base images and tool caches are left alone.

`bash lab help` lists modes. Success returns 0. Invalid mode returns 2. A failed gate returns nonzero. SIGINT during a Docker drill returns 130.
