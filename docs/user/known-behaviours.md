# Known behaviours of ConfigHub and Sveltos

Things we measured while building `cub sveltos` that a user, or anyone building on ConfigHub or Sveltos, will meet. Each entry says what happens, what to do about it, and when and where it was measured. When ConfigHub or Sveltos changes one, its entry is updated or removed.

Measured on ConfigHub (v0.6.5 where a log records the version) and on kind with stock Sveltos v1.15.0, in September 2026.

## ConfigHub

**A release with nothing new is refused.**
- **What happens:** `cub release publish` fails with HTTP 400, "no changes were made since :latest bundle".
- **What to do:** treat that message as success. `apply.sh`, `handover.sh` and the management record's publish do.
- **Measured:** 28 and 30 September ([policy-2026-09-28.log](../../examples/meridian-slice/policy-2026-09-28.log)).

**After `cub variant demote`, the same change proposed again does not reach the demoted unit.**
- **What happens:** the demote restores the unit's data, but the unit stays counted as upgraded to the revision it was demoted from. A later promotion of the same value is then no change to it, and reports "Upgraded" with no new revision.
- **What to do:** check a promotion's result before relying on it, or make the change in the downstream Space directly, then open a new change order.
- **Issue:** confighubai/confighub#5559.
- **Measured:** 29 September ([demo-2026-09-29.log](../../examples/meridian-slice/demo-2026-09-29.log), step 4b).

**Without `--squash`, a promotion replays the root's function past a class's protection.**
- **What happens:** a function run at the root reaches a class's clusters even though the class base protects the field.
- **What to do:** promote with `--squash`, as `apply.sh` and the docs do.
- **Issue:** confighubai/confighub#5529.

**A trigger could let changes through while its worker was gone (before ConfigHub v0.10).**
- **What happened:** a stopped worker stayed `Ready`, with its last-seen time frozen, and a change made in that window was released unchecked, well before the six-hour fail-open.
- **Since:** ConfigHub v0.10.0 removed workers. A trigger now runs a function ConfigHub does not have built in through a function bot on a Channel, and ConfigHub documents that such a trigger fails closed: the change waits until the bot has checked it. That has not been measured here.
- **What to do:** gate releases on a required check (`--require PolicyCheck`) as well, which never passes without a recorded verdict.
- **Issue:** confighubai/confighub#5530.
- **Measured:** 28 September, with a worker ([policy-checks.md](policy-checks.md#when-the-checker-is-away)).

**The Healthy gate reads the newest published release.**
- **What happens:** from ConfigHub v0.8.2, a stage's `Healthy` prerequisite reads the live status recorded on the newest published release of each Space in the stage ahead. It no longer reads the Space annotation `cub sveltos` wrote up to 0.13, so with 0.13 the gate never opens: "has no live status for release N yet".
- **What to do:** use `cub sveltos` 0.14 or newer, and keep `cub sveltos status --watch` running.
- **Measured:** 9 October, against ConfigHub v0.8.10.
- **See:** [live status](onboard-your-sveltos-fleet.md#live-status-in-confighub).

**The release a cluster runs is worked out, not reported.**
- **What happens:** Sveltos does not report which release it fetched, so `cub sveltos status` takes the latest release created before Sveltos last applied the profile.
- **What to do:** read `Synced` as "Sveltos applied the latest release", not as proof of the exact artifact.

**`latest: not found` before a Space's first release.**
- **What happens:** the OCI gateway has nothing at `/space/<slug>:latest` until the Space publishes a release. A Sveltos profile pointed at it goes `Failed` ("not found") and retries.
- **What to do:** deliver a variant only once it has a release. `apply.sh` and `--management-release` do.
- **Measured:** 30 September ([management-release-2026-09-30.log](../../examples/meridian-slice/management-release-2026-09-30.log)).

**Change orders keep what they were made with.**
- **What happens:** an order carries only changes made before it was created, and copies its workflow at creation. A stage with nothing new needs no approval.
- **What to do:** make the change, then open the order. To change the workflow for an order already open, abort it and open a new one.

**Refusals are specific, and worth reading.**
- **What happens:** a release waiting on a check is refused with, for example, "requires policycheck: 1 PolicyCheck attestation(s) from eligible attesters; kyverno revision 9 has 0 of 1".
- **What to do:** `cub attestation create --dry-run -o json` lists exactly which revisions an attestation would cover.

**Small things that cost time:**
- `cub changeorder update --aborted-reason` rejects an apostrophe.
- Our organization's quota was 100 Spaces, and each variant is a Space. `cub sveltos plan` prints the count; ask for more before onboarding a large fleet.

**The UI:**
- Before ConfigHub v0.8.2 it did not recognise live status from Sveltos: its cards read "Not reported yet" (confighubai/confighub#5049). From v0.8.2 live status is a field of each release, whoever reports it, and `cub release list` shows it; we have not looked at the cards again.

## Sveltos

**`validateHealths` runs only when Sveltos deploys.**
- **What happens:** a profile is `Provisioned` once its health checks pass, and they are not run again. A workload that goes down later still shows `Provisioned`. The Sveltos maintainers confirm it: these checks work like Helm's post-install hooks.
- **What to do:** use a ClusterHealthCheck for health after the release. `cub sveltos apply` writes one for each profile that delivers Deployments, StatefulSets or DaemonSets.
- **Measured:** 30 September ([health-2026-09-30.log](../../examples/meridian-slice/health-2026-09-30.log)).

**A ClusterHealthCheck's `Addons` check follows deployment, not running workloads.**
- **What happens:** it stayed passing while a workload was down. The Sveltos maintainers confirm this is intended: `Addons` reports the profile's own status, `Provisioned` or `Failed`.
- **What to do:** use the `HealthCheck` liveness type with a script that names the workloads. `cub sveltos apply` writes one.
- **Measured:** 30 September ([health-2026-09-30.log](../../examples/meridian-slice/health-2026-09-30.log)).

**A HealthCheck's script must return each resource's health under `status`.**
- **What happens:** the field's description says `healthStatus`, but the agent reads `status`. With `healthStatus`, every report is rejected: `spec.resourceStatuses[0].healthStatus: Unsupported value: ""`.
- **Measured:** 30 September.

**A ClusterHealthCheck chooses clusters by label only, before Sveltos v1.17.0.**
- **What happens:** it has no `clusterRefs` before v1.17.0, while a delivery profile names its one cluster.
- **What to do:** `cub sveltos` selects by the profile's own labels, with every class of a component. For a profile that uses `clusterRefs`, `apply` also writes the check naming the profile's clusters by `clusterRefs` (`management/<profile>-health-refs.yaml`), and the scripts use that one when the management cluster runs Sveltos v1.17.0 or later. They read the version from the addon controller's image tag; a tag that is not a version, such as `latest`, gets the selector form. On an earlier release the check selects every cluster Sveltos manages, and names its workloads, so other clusters pass.

**A custom resource listed before its CRD stops a fresh cluster.**
- **What happens:** without `continueOnError`, Sveltos stops at the first object that fails, on every retry. NVIDIA's GPU operator chart does this.
- **What to do:** delivery profiles set `continueOnError: true`. From v1.16.0, OCI delivery applies CRDs first: on v1.16.1, a release listing a custom resource before its CRD reached `Provisioned` without `continueOnError` (8 December 2026, kind). The delivery profiles keep it all the same: it also stops one bad object from holding back the rest, and the profiles ConfigHub's own `cub variant create` writes set it too ([#77](https://github.com/confighub/sveltos-confighub/issues/77)).

**A new release reaches a cluster within the fetch interval, unless `apply.sh` published it.**
- **What happens:** delivery profiles fetch every minute. `apply.sh` (and so `cub sveltos watch`) marks each delivery profile with its variant's newest release, `profile.projectsveltos.io/redeploy: release-<n>`; on Sveltos v1.16.0 and later a new mark makes Sveltos fetch within seconds: in a test on kind with v1.16.1, the cluster was re-applied 11 seconds after the script's mark, and the other variants' profiles were left alone. A release published some other way waits for the next fetch. With `--management-release`, the delivery profiles come from the management record, and are not marked ([#77](https://github.com/confighub/sveltos-confighub/issues/77)).

**A cluster rebuilt under the same name can get nothing back.**
- **What happens:** Sveltos keeps its record that every profile was delivered to the cluster, so a cluster deleted, created again empty and registered again at the same address gets nothing, while its ClusterSummary reads `Provisioned`. Since v1.17.0, Sveltos delivers everything again to a cluster it saw go down first: on v1.18.0, a cluster left down until Sveltos marked it so, after 170 seconds (three failed connection checks), had its deliveries back within 15 seconds of reading Healthy again; one registered again 47 seconds after the delete got nothing for five minutes. On v1.16.1 even a cluster Sveltos saw go down got nothing (8 December 2026, kind; [the log](../../demo/proof/repave-v1.18.0-2026-12-08.log)).
- **What to do:** run [`cub sveltos watch`](onboard-your-sveltos-fleet.md#a-cluster-rebuilt-under-the-same-name): it reads each cluster's `kube-system` UID at every look, and when it changes, marks the cluster's delivery profiles so Sveltos delivers again. By hand, after rebuilding a cluster, change the `profile.projectsveltos.io/redeploy` annotation on each profile that matches it: everything was there within five seconds. Or delete its SveltosCluster before registering it again, so that Sveltos takes it as a new cluster. Outage 3 of the [demo](../../demo/scenarios/03-repave.md) is this.

**A health check that never passes leaves the profile `Provisioning`.**
- **What happens:** the delivery profiles set no `maxConsecutiveFailures`, so Sveltos retries without end. From v1.16.0 that limit counts health checks too: on v1.16.1, with a limit of 3, a check that never passed ended `FailedNonRetriable` at the fourth failure, Sveltos stopped retrying, and a new release reset the count (8 December 2026, kind). The delivery profiles do not set one: a failure that passes on its own, such as a webhook down for a while or, perhaps, a cluster out of reach (not measured on v1.16; v1.17.0 skips such a cluster until it is back), would leave the cluster `FailedNonRetriable` until someone publishes a new release, and retrying is what lets delivery heal without anyone. A failure that does not pass is shown all the same, by `cub sveltos status` and the profile's `consecutiveFailures` ([#77](https://github.com/confighub/sveltos-confighub/issues/77)).

**Removing a profile withdraws what it deployed.**
- **What happens:** that is the default `stopMatchingBehavior`.
- **What to do:** `handover.sh` sets `LeavePolicies` before deleting a live profile. The root profile of `--management-release` has `LeavePolicies`, so removing it never takes every add-on off every cluster.

**A profile can deploy profiles to the management cluster.**
- **What happens:** Sveltos registers the management cluster as `mgmt/mgmt`. A ClusterProfile addressed to it can deliver other ClusterProfiles, and it takes over ones `kubectl` applied.
- **Measured:** 30 September.

**On kind, cluster tokens last 30 days.**
- **What to do:** `node examples/meridian-slice/kind-fleet.mjs --refresh` renews them.

## Kubernetes

**Deleting a ValidatingAdmissionPolicy can leave its successors' parameters stale.**
- **What happens:** on Kubernetes v1.35, after a policy is deleted, the parameters the policies after it read stay as they were until the API server restarts.
- **What to do:** `cub sveltos impact` applies policies in place, and says when it removed one. Restart the sandbox's API server if a result looks wrong.
- **Measured:** 28 September.

**An overloaded host makes kind clusters restart their own pods.**
- **What happens:** with sixteen kind clusters on one laptop, containers failed to start ("unable to apply cgroup configuration"). Kyverno's pods restarted on their own. The continuous health check reported it, where Sveltos's own status did not.
- **Measured:** 30 September ([health-2026-09-30.log](../../examples/meridian-slice/health-2026-09-30.log)).
