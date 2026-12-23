# What remained accessible

Single local runs on an arm64 Linux Docker VM with Vault 2.2.3, PostgreSQL 17 and HikariCP 7.1.0. No managed cluster or external database was involved.

| Event | Docker | kind |
|---|---:|---:|
| Successful query and commit after disabling login, lower bound | 1,209 ms | 1,204 ms |
| Emergency disconnection observed, including verification | 211 ms | 209 ms |
| Password-only failures / measured requests | 1 / 1 | 1 / 1 |
| Verified swap failures / measured requests | 0 / 3 | 0 / 3 |
| Admission refusal to first observed recovery | 387 ms | 306 ms |
| Disabled roles removed / remaining | 7 / 0 | 7 / 0 |

## Docker timeline

Run `time bash lab verify`. One command took 27.342 seconds on a warm build machine, including the 14.363 second controller run below. The first build also pays dependency download and image extraction costs. The elapsed clock starts inside the controller. No secret values enter the trace.

```text
+001489ms root=revoked cross_role_read=denied operator_select=denied
+002445ms authenticated kubernetes=false
+002478ms revoked emergency=false select=allowed update=denied fresh=denied
+003681ms idle=allowed transaction=committed aborted_work=0 exposure_lower_bound_ms=1209
+003704ms revoked emergency=true select=allowed update=denied fresh=denied
+003913ms idle=terminated transaction=aborted aborted_work=1 containment_observed_ms=211 other_role=healthy
+004660ms password-only requests=1 failed=1 repair=swap
+004885ms swap requests=3 failed=0 overlap=true transaction=committed
+004896ms renewed=true vault=paused
+013918ms renewal=failed admission=refused
+014305ms vault=resumed automatic_recovery=true
+014363ms disabled_roles_retired=7 orphaned_roles=0
+014363ms PASS
```

**Reading the trace.** The controller asks Vault to revoke a single probe lease synchronously. A fresh connection must then fail with PostgreSQL SQLSTATE 28000. A bad password or transport outage fails the test. The idle session and transaction began before revocation. They query the protected table again after a deliberate 1.2 second observation interval. Exposure can last longer. The emergency timer includes the denied fresh login, backend termination and verification of a separate role.

The baseline forces a reconnect after replacing only the password. Rebuilding the pool repairs it automatically within the script. The second rotation measures three reads, one transaction spanning preparation, one read at handoff and one read afterward. The sample sizes differ. These counts establish behavior for specific requests, with no estimate of production availability or throughput.

The outage timer starts after a confirmed renewal. A process pause interrupts subsequent renewals. A 503 at expiry is a local admission decision. No database rejection is inferred from it. The controller resumes Vault immediately after observing refusal. Recovery observations include the polling delay.

## Kubernetes timeline

Run `bash lab kind` after building. One real local Job produced the following trace using Vault Kubernetes authentication.

```text
+001314ms root=revoked cross_role_read=denied operator_select=denied
+002445ms authenticated kubernetes=true
+002473ms revoked emergency=false select=allowed update=denied fresh=denied
+003676ms idle=allowed transaction=committed aborted_work=0 exposure_lower_bound_ms=1204
+003696ms revoked emergency=true select=allowed update=denied fresh=denied
+003903ms idle=terminated transaction=aborted aborted_work=1 containment_observed_ms=209 other_role=healthy
+004758ms password-only requests=1 failed=1 repair=swap
+005019ms swap requests=3 failed=0 overlap=true transaction=committed
+005042ms renewed=true vault=paused
+014054ms renewal=failed admission=refused
+014360ms vault=resumed automatic_recovery=true
+014372ms disabled_roles_retired=7 orphaned_roles=0
+014372ms PASS
```

Both local runners removed their temporary resources. A separate interrupted Docker run exited 130 and left zero containers with its label. The image tags and build cache remain available for repeat runs.

## Checks that failed on purpose

Each change was applied separately to a disposable source copy and the affected image rebuilt. The unchanged controller assertions rejected all six experiments with exit 1. The original source then passed the full Docker run.

| Deliberate change | Last reported phase |
|---|---|
| Give readers UPDATE permission | issue and verify read-only grants |
| Leave LOGIN enabled after revocation | revoke and verify fresh login |
| Skip backend termination | emergency role isolation |
| Skip the swap when a transaction is open | swap |
| Admit queries beyond expiry | outage |
| Leave retired roles in the catalog | retire disabled roles |

The two cloud modes also have [offline command tests](../ci/cloud-test.sh) for an approved invocation, conflicting role binding, changed configuration and incorrect endpoint. The stub does no authentication or network I/O.
