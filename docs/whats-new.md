# What's new in cub sveltos

`cub sveltos` onboards a fleet you already run with Sveltos into ConfigHub:
one variant per cluster, every change reviewed and released stage by stage,
and Sveltos still delivering. Version 0.5 changes what ConfigHub holds.
Version 0.6 tells ConfigHub what Sveltos delivered, and proposes each cluster
that joins for a person to approve. Version 0.7 checks every change against
your policies before it ships. Version 0.8 previews what a change, or a new
policy, would do to each cluster. Version 0.9 keeps the policies themselves in
ConfigHub, with known cases, and checks each change by the same policies it was
previewed against. Version 0.10 watches each cluster's health after every
release too, can deliver the management cluster's record from ConfigHub, and
stores each cluster's facts on its Target. Version 0.12 works with `cub`
v0.7.0's Targets, and asks ConfigHub through its SDK. Version 0.13 checks that
prod runs what staging ran. Version 0.14 records live status on the Release,
where ConfigHub v0.8.2 and newer read it, and 0.14.1 works with October's
`cub`: Helm renders the charts, and the kubectl context is `--kube-context`.
Version 0.15 has Sveltos pull as a service account, as ConfigHub removes
workers. Version 0.18 keeps the values of the Secrets a chart renders out of
ConfigHub.

- **Before 0.5,** it held each Sveltos ClusterProfile, so a chart's settings
  were a Helm values string.
- **From 0.5,** it holds the Kubernetes objects each cluster runs: every chart
  rendered with its values, and every policy as the object it is. A reviewer
  now sees fields, and Sveltos delivers plain objects.

The [onboarding guide](user/onboard-your-sveltos-fleet.md) is the full
walkthrough.

## 0.18.0, 2026-12-09

**ConfigHub holds no Secret value** (#90). A chart that renders a Secret no
longer puts it in its unit. The unit holds the rest of the chart, and the
Secrets go into one Secret per profile and chart on the management cluster,
`projectsveltos/confighub-<profile>-<release>`, of the type whose content
Sveltos deploys. Each delivery profile names it after the release, so a
cluster that joins or is rebuilt still gets them. The plan names each Secret
with its keys, never its values. `apply` writes them to `secrets/`, readable
by you alone and kept out of git, and `apply.sh` writes them on the
management cluster. `handover.sh` compares them with what Helm installed,
naming a key that differs without its value. A change to them reaches every
cluster at once, not stage by stage. A new command, `cub sveltos
without-secrets`, drops them from a chart upgrade's rendering. A policy
ConfigMap that holds a Secret is now a problem in the plan. See [the
onboarding guide](user/onboard-your-sveltos-fleet.md#secrets-a-chart-renders).
On kind with Sveltos v1.18.0, oauth2-proxy 7.12.0 onboarded with no Secret in
ConfigHub, and the handover left each cluster's Secret with its uid and data
([the log](../examples/onboard/chart-secrets-2026-12-09.log)).

- `compare --fields` no longer names a field that is absent before and after
  the handover as one it would change. A chart that renders an unset value
  as null, as oauth2-proxy does for its probe delays, stopped the handover
  for nothing.

**What Sveltos v1.17.0 added, used where it helps** (#148). Measured with
Sveltos v1.18.0 on kind ([the log](../examples/onboard/sveltos-v1.17-features-2026-12-09.log)).
- **Drift put back.** `cub sveltos status` names what Sveltos last put back on
  a cluster, and when, for a delivery profile with `syncMode:
  ContinuousWithDriftDetection`. Sveltos reads that from each feature's
  `driftHistory`. A Deployment scaled by hand was back within 10 seconds, and
  the reading named it. See [the
  guide](user/onboard-your-sveltos-fleet.md#live-status-in-confighub).
- **A health check on the profile's clusters alone.** For a profile that names
  its clusters by `clusterRefs`, `apply` also writes its ClusterHealthCheck
  with `clusterRefs`, `management/<profile>-health-refs.yaml`. `apply.sh` and
  `handover.sh` use it when the management cluster runs Sveltos v1.17.0 or
  later, and the selector form, which checks every cluster, before that. On
  v1.18.0 it matched the profile's two clusters and reported both healthy.
- **`healthMonitoring` is not used.** Turned on for a delivery profile, Sveltos
  made its own HealthCheck and ClusterHealthCheck, named `hm-<hash>` and
  labelled with the ClusterSummary's uid. They check the objects the profile
  delivered and report only unhealthy ones; on a healthy cluster the
  condition read True and the report listed nothing. The check `apply`
  writes does the same job on every Sveltos release, and `cub sveltos
  status` already reads it, so `apply` keeps writing it. The agent memory
  the option costs was not measured.

## 0.17.0, 2026-12-09

**`cub sveltos watch` has Sveltos deliver again to a cluster rebuilt under
the same name** (#148). Sveltos delivers nothing to a cluster deleted,
created again and registered again before it marks the cluster down. The
watcher now reads each cluster's `kube-system` UID at every look, keeps it on
the cluster's variant Spaces (`sveltos.confighub.com/cluster-uid`), and when
it changes, marks the cluster's delivery profiles with
`profile.projectsveltos.io/redeploy`. A new flag, `--kubeconfigs`, reaches
clusters whose Sveltos kubeconfig names an address only the management
cluster reaches, as for `cub sveltos facts`. See [the onboarding
guide](user/onboard-your-sveltos-fleet.md#a-cluster-rebuilt-under-the-same-name).
On kind with Sveltos v1.18.0, a cluster rebuilt and registered again 49
seconds after it was deleted had everything back 10 seconds later
([the log](../examples/onboard/rebuilt-cluster-2026-12-09.log)).

- The onboarding, GPU and Meridian examples install Sveltos v1.18.0, the
  latest release. Onboarding ran end to end on it against ConfigHub
  v0.11.33: `apply.sh`, `handover.sh`, both delivery profiles `Provisioned`
  20 seconds later, and `cub sveltos status` reading Synced and Healthy. The
  GPU and Meridian examples have not been run again on it.
- The demo stays on Sveltos v1.16.1. From v1.17.0, Sveltos delivers again to
  a rebuilt cluster it saw go down first, so on v1.18.0 outage 3 would depend
  on how long the repave takes: a cluster left down until Sveltos marked it
  so, after 170 seconds, got everything back; one rebuilt within a minute got
  nothing, as on v1.16.1. See
  [known behaviours](user/known-behaviours.md) and the
  [log](../demo/proof/repave-v1.18.0-2026-12-08.log).
- Sveltos v1.17.0 adds `clusterRefs` to ClusterHealthCheck; `cub sveltos`
  does not use it yet (#148, with v1.17.0's other additions). v1.18.0 runs Lua in a sandbox, without `io` and most
  of `os`; the health scripts `cub sveltos` writes use neither.
- `withAddonController`, which the fleet scripts use to install a patch
  release of the addon controller alone, takes the manifest's own addon
  controller too, and leaves the manifest as it is.

## 0.16.1, 2026-12-08

**Works with ConfigHub and `cub` v0.11.33.** Two changes there stopped
onboarding, both found recording the handover against ConfigHub (#88), and
Kyverno checks now go through a function bot on a Channel, as workers are
gone.

- `cub unit create` no longer takes `--target`: a unit takes its Space's
  release Target. `apply.sh` stopped at step 4, making the management
  record. The management Space now gets its release Target as soon as it
  is made, in every mode, and no unit is made with `--target`.
- A Space given a release Target now gets a first release at once, with no
  units in it. `apply.sh` took that for the variant's first release and
  released nothing, so the delivery profiles would have delivered nothing;
  `handover.sh` with `ACCEPT_DIFFERENCES=yes` still stepped the live
  profiles aside for them, which left the objects in place but managed by
  no profile. `apply.sh`, `handover.sh`, `cub sveltos watch` and
  `cub sveltos status` now count a release only if it holds units, and
  `handover.sh` stops for a variant without one, whatever
  `ACCEPT_DIFFERENCES` says.
- The note on a gateway Secret that held a worker's credential says to
  delete the old worker only with a `cub` that still has workers.
- `cub sveltos check` takes `--channel <space>/<channel>` for a function
  ConfigHub does not have built in, such as `vet-kyverno-server`: ConfigHub
  removed workers in v0.10.0, and a function bot that claims a Channel runs
  such a function now. `--worker` says so and stops. The [policy checks
  guide](user/policy-checks.md) sets the check up with the bot from
  ConfigHub's admission-webhook example, and gives what ConfigHub documents
  for a trigger whose bot is away: it holds the change, where a worker's
  trigger let it through (that is not measured here yet).
- Recorded against ConfigHub: `handover.sh` named a cpu request set by
  `kubectl edit`, with its manager, and stopped; with
  `ACCEPT_DIFFERENCES=yes` the delivery profile put it back within a minute
  ([the log](../examples/onboard/handover-fields-2026-12-08.log), #88).

## 0.16.0, 2026-12-08

**A way back from the handover, and the name behind each difference.**
`handover.sh` keeps a record of what it changes and `rollback.sh` hands back
from it; `compare --fields` names who set each field the handover would
change; and on Sveltos v1.16 `apply.sh` has a new release fetched within
seconds.

- `apply.sh` marks each delivery profile with its variant's newest
  release (`profile.projectsveltos.io/redeploy: release-<n>`). On Sveltos
  v1.16.0 and later a new mark makes Sveltos fetch within seconds, so a
  release the script, or `cub sveltos watch`, publishes reaches its
  cluster in seconds rather than at the next fetch, within a minute. The
  mark only speeds delivery up: if it cannot be set, the script says so
  and goes on (#77).
- **A way back from the handover** (#89). `handover.sh` saves each live
  profile, and each ConfigMap of policies it reads, in `handover-state/`
  before changing it, and logs each step in `handover-state/handover.log`.
  The new `rollback.sh` sets each delivery profile to `LeavePolicies`,
  deletes it, dependents first, and applies the saved live profiles,
  which take up what is there. A live profile still there is overwritten
  with its copy only if it is the very profile saved, changed by nothing
  but the handover. On kind, through a handover and a rollback done twice, no pod was
  replaced and Helm's release stayed at its revision. With
  `--management-release` it stops: the root profile would apply the
  delivery profiles again.
- Both scripts now wait until Sveltos has taken up `LeavePolicies` on each
  of a profile's clusters, in that cluster's own ClusterSummary, before
  deleting it, where `handover.sh` waited a fixed 20 seconds. They stop
  rather than delete if it has not in two minutes, naming the clusters
  still waited on, or if the profile or its summaries cannot be read.
- Both scripts tell an object that is not there from one they cannot
  read. A read that fails, with the API server out of reach, now stops
  them; before, `handover.sh` took it for a live profile already gone,
  skipped deleting it, and applied the delivery profiles beside it.
- `cub sveltos compare --fields` dry-runs each released object on the
  cluster as a server-side apply under its own field manager, and names
  each field the handover would take from someone else, with its value
  now and after, and who set it: a `kubectl scale`, a `kubectl edit`, an
  operator, an autoscaler. Helm's record cannot show those. A value
  written another way but equal, such as a cpu request of `0.1` held as
  `100m`, is not named. A Secret is compared key by key, and its values,
  like env values, are never shown. It also names each object the cluster
  refuses even in a dry run. `handover.sh` runs it, and stops on what it
  names unless `ACCEPT_DIFFERENCES=yes` (#88).
- `apply.sh` notes when the management cluster runs an addon controller older
  than Sveltos v1.16.1, which fixes a namespaced Profile reading other
  namespaces (GHSA-p45x-hwmp-fvrj). It goes on: the ClusterProfiles it writes
  are not affected.
- The demo and the examples install Sveltos v1.16.1: v1.16.0's manifest with
  the addon controller at v1.16.1, as Sveltos's Helm chart installs it. The
  sveltos repository has no v1.16.1 manifest.
- Decided (#77): delivery profiles keep `continueOnError: true`, though
  Sveltos v1.16 applies CRDs first, and set no `maxConsecutiveFailures`,
  so a failure that passes on its own does not leave a cluster failed
  until the next release. See known behaviours.

## 0.15.0, 2026-10-26

**Sveltos pulls as a service account, not a worker.** ConfigHub is removing
workers (confighubai/confighub#5980), and `cub` marks them deprecated.
`apply.sh` no longer makes the server-hosted worker `server-worker`.

- It makes a service account, `<prefix>-delivery`, with no role in the
  organization, and grants it View and ViewChildren on each Target. It can
  pull those Targets' releases and write nothing.
- The gateway Secret holds the word `token` as username and a token of that
  account as password. A token issued this way does not expire, unless the
  server's policy sets an expiry.
  - The Secret records the token's id. A re-run keeps the token while
    ConfigHub says it is live, and replaces one that was revoked or has
    expired.
  - `ROTATE_TOKEN=1 bash apply.sh` rotates it without a gap: a new token
    goes in the Secret, and the script names the old one to revoke once the
    new one is in use.
  - A token issued for a Secret that then could not be written is revoked.
  - The Secret is written with `kubectl create`, or `kubectl replace` when it
    exists, never `kubectl apply`, which keeps a copy of what it applied,
    token included, in the Secret's `last-applied-configuration`
    annotation. A run also drops the copy an earlier `apply.sh` left
    there, whether it keeps the token or replaces it.
  - If ConfigHub cannot be asked whether the held token is live, the Secret
    keeps it.
  - Both shapes of `cub serviceaccount token list` are read: cub v0.9.0 and
    later wrap each token in `UserToken`, earlier ones do not.
- A fleet onboarded before 0.15 keeps working until workers go. Running the
  new `apply.sh` replaces its Secret's worker credential with a token, and
  names the old worker to delete afterwards.
- `apply.sh` now needs `cub` v0.8.13 or later, the first that issues
  service-account tokens with no expiry. The gateway taking them as username
  `token` was measured on ConfigHub v0.9.5.
- Measured on 2026-10-26, with Sveltos v1.15.0 and ConfigHub v0.9.5:
  - one token served Targets in two Spaces;
  - an account with no grant was refused (403);
  - a revoked token was refused at the next fetch (401), within a minute,
    and what was delivered stayed.
- The same day, the demo's fleet on Sveltos v1.16.0: an editor-role service
  account ran `apply.sh`, made the delivery account and issued its token, and
  Sveltos pulled nine delivery profiles' releases with that one token.

**Running `apply.sh` again after a baseline release works.** Once a variant
has its first release at head, the onboarding baseline
(confighubai/confighub#5794), the change order made before it marks none of
its units, and ConfigHub refuses to publish the order there ("the tag marks
no revision of a unit that has been released"). `apply.sh` stopped on that,
though it says to run it again after the baseline. It now counts a variant
as released when it has a release and the order lists it among the Spaces it
has released, which is ConfigHub's own record that the order has nothing for
it. That also covers a released variant that a later order leaves unchanged.
It stops as before for any other cause.

## 0.14.1, 2026-10-26

**Works with today's `cub` and ConfigHub again.** Three things stopped working
in October, and #119 left a few loose ends.

- **`--kube-context` replaces `--context`** on `status`, `watch`, `facts` and
  `compare`. Since `cub` v0.8.17, `--context` anywhere on a command line is
  cub's own: it names a cub context, and a plugin never sees it. So
  `cub sveltos status --context kind-mgmt` failed with "context not found"
  (seen on `cub` v0.9.0 on 2026-10-26). `apply.sh` and `handover.sh` pass
  `--kube-context` now. Without the flag, the current context of
  `KUBECONFIG` is used, as before.
- **Charts are rendered with Helm.** `cub helm` v0.1.2 (7 October) changed
  `cub helm template` to preview units through the server instead of
  printing YAML, so `plan` could render no chart. The plugin now runs
  `helm template` (Helm on the PATH; tested with v4.1.4), as `helm install`
  renders the chart for a default cluster: CRDs included, hooks left out
  unless `--include-hooks`, and a Namespace for the release namespace in
  front when the chart has none. The `cub helm` plugin is no longer needed.
  - `apply.sh` notes the exact command above each chart. For the onboarding
    example's ingress-nginx and Kyverno, that command reproduces the stored
    rendering byte for byte with the same Helm. The example scripts render
    their upgrades from that command.
  - A chart onboarded before 0.14.1 was rendered by `cub helm template`,
    whose layout differs. Its first upgrade shows a large text diff, so
    review it with `cub unit diff ... -o mutations`, which lists only the
    fields that changed.
- **A variant's first release, when ConfigHub refuses it through the change
  order.** On recent ConfigHub servers, a change order over freshly cloned
  variants counts them as released, so their first governed release is
  refused (confighubai/confighub#5794: v0.8.10 and v0.8.11 passed, v0.8.17
  failed; still open).
  - `apply.sh` stops in that state only: a publish through the order refused
    with HTTP 422, an order that says Released, and a variant with no
    release. It then says so, with the reason
    ConfigHub gave and the command to publish the variant's first release at
    head as the onboarding baseline: what its base holds, which the handover
    compared with what the cluster runs.
  - That release skips the workflow's release gates, so it is your call.
    `FIRST_RELEASE=baseline bash apply.sh` publishes it, annotated
    `sveltos.confighub.com/first-release=baseline`, for every such variant.
    Every change after it goes through the workflow.
  - With `PROPOSE_ONLY=1`, as `cub sveltos watch` runs it for a cluster that
    joins, it never publishes one: it says what to run. Once you have
    published the baseline, run `PROPOSE_ONLY=1 bash apply.sh` again, so the
    variant's delivery profile is applied; `watch` does not do that for a
    variant released by hand.
- **The registry Sveltos fetches from** (#119's follow-ups):
  - asking ConfigHub for its registry gives up after 20 seconds;
  - a broken login, a `CUB_CONTEXT` that does not exist, or another
    server's context that is not signed in, stops the plan instead of
    falling back to the hosted registry;
  - `--gateway` lowercases the host, drops a scheme's default port, wants an
    IPv6 address in brackets, and refuses an empty port and a loopback or
    unspecified address, as the advertised registry already was. Profiles
    written with or without a default port are both recognised.

## 0.14.0, 2026-10-09

**Live status goes on the Release, where ConfigHub now reads it.** ConfigHub
v0.8.2 moved live status from the Space annotation `confighub.com/live-status`
onto each Release. Its `Healthy` gate, its change orders and its UI read only
the Release since then, so what `cub sveltos status` 0.13 writes reaches
nothing: a stage that requires `Healthy` never opens, and says "has no live
status for release N yet".

`status` now records each reading on the variant's newest published release,
the one Sveltos fetches and the gate reads. Measured on 2026-10-09 on two
kind clusters against ConfigHub v0.8.10: with 0.13 reporting Synced and
Healthy, promotion into prod was refused; once 0.14 had recorded the same
reading on the release, it passed
([the run](../examples/onboard/live-status-2026-10-09.log)).

- A release just published holds no reading until `status` next runs, and
  none that passes until Sveltos is seen to have applied it. The gate no
  longer passes on what was true of the release before.
- The newest release is not called applied until it is older than the
  delivery profile's fetch interval and 30 seconds. Sveltos stamps when it
  finished applying, so a release published while it was applying the one
  before would otherwise be taken as applied.
- Only releases published for the Target the Space releases to now are
  counted, as ConfigHub itself counts them.
- The table shows the release each reading is recorded on, in place of a
  digest, and `cub release list --space <variant>` shows it in ConfigHub.
- The annotation an earlier version left on a Space is removed when the first
  new reading is recorded. That takes `Edit` on the Space; without it `status`
  says so once and carries on.
- A reading another reporter wrote on the release is left alone while it is
  fresh or says the same.
- A Space that cannot be read or written no longer stops the others being
  reported. It is named in the error, with the others' readings shown.
- Recording takes `EditChildren` on the variant Space or on its Target; `Edit`
  on the Space is not enough. Your own user has it. The demo's
  `grant-agents.sh` now gives it to the reporter.

Needs ConfigHub v0.8.2 or newer for live status. Built on the ConfigHub SDK
v0.8.10. See
[live status](user/onboard-your-sveltos-fleet.md#live-status-in-confighub).

## 0.13.0, 2026-10-03

**A parity check: prod runs what staging ran.** `cub sveltos check --parity-with
staging` compares each variant of a stage with what the earlier stage runs under
the same change order, field by field. A difference passes only where a guard
`departure=<why>` declares it, and the check names any other, with both values.
It records the verdict as a ParityCheck attestation, so prod's release can
require it. A Secret's values are never shown. See
[policy checks](user/policy-checks.md#prod-as-staging-ran-it-a-parity-check).

**Named approvers.** `plan` and `apply` take `--approver <user ID>`, repeatable.
Only the named users' approvals count, and never the author's.

**A first policy can be previewed.** `impact --candidate` works with no policies
in force yet.

**The demo.** [`demo/`](../demo/README.md) runs "AI chaos in production"
yourself:
- AI agents with their own ConfigHub identities cause three outages on a kind
  fleet, fix them through ConfigHub, and add what prevents them.
- You or a reviewing agent approve every release.
- It has the prompts, the scripts, each proof point, and teardown.

## 0.12.1, 2026-10-03

**`impact` and `check` never take a real cluster as their sandbox.** Their
sandbox's admission policies are replaced, and others removed. Until now, run
with neither `--sandbox-kubeconfig` nor `--sandbox-context`, they took the
current kubectl context as the sandbox. From a shell whose context was a
management cluster, a preview put its policy there, and Sveltos was refused its
own writes of ClusterProfiles until a release replaced the policy. Now a sandbox
has to be named. A cluster that runs a Deployment, StatefulSet or DaemonSet
outside `kube-system` and `local-path-storage` is refused before anything is
applied, with what it runs in the message. A kind cluster made for the purpose
passes as it is.

## 0.12.0, 2026-10-02

Needs `cub` v0.7.0 or newer.

**Targets without a worker.** Since `cub` v0.7.0 a Target has no worker,
provider or parameters: the identity that pulls its releases is granted View
and ViewChildren on it. `apply.sh` now creates each cluster's Target that way,
and grants the bot user of the server-hosted worker Sveltos reads with. A
Target from an earlier run gets the same grant. With `cub` v0.7.0, the
`apply.sh` of `cub sveltos` 0.11.0 and earlier stops at step 1
("unknown flag: --provider"). With a `cub` whose `target create` still takes
`--provider`, the new script stops before it changes anything and says to
upgrade.

**ConfigHub is asked through the SDK.** `check`, `status`, `impact`, `watch`,
`compare` and `facts` read Spaces, units, revisions, releases, change orders
and Targets, and write live status and attestations, through the ConfigHub SDK
(v0.8.0) in the plugin's own process. For those questions they no longer run
`cub` and read what it prints, so they do not break when its output changes.
They use the login `cub` passes a plugin, or the active context. `status
--watch` and `watch` read the login saved for that context again before each
reading, so `cub auth login` in another terminal reaches a watcher that is
running; a change of context in another terminal does not move it.

`cub` is still run where a `cub` command is the thing wanted: the validating
function a `check` names (`cub function vet`), a cluster's facts (`cub k8s
collect`), and a chart's rendering (`cub helm template`). The scripts `apply`
writes still call `cub`, for you to read and run; `watch` runs `apply.sh` for a
cluster that joins.

## 0.11.0, 2026-09-30

Explore a fleet before adding a ConfigHub server. `plan --format json` exports a
versioned preview of supplied input and proposed ConfigHub structure; ASCII
remains the default. Planning problems remain in JSON with a nonzero exit.

The optional shared ConfigHub UI is installed separately:

```sh
cub sveltos ui install --version plugin-ui-v0.1.0
cub sveltos ui
```

Installation verifies a pinned release archive and its file manifest before
selecting it. Failed upgrades preserve the previous UI. GitHub CLI access to
`confighub/ui` is needed to download its release. Offline archive installation
and `--assets-dir` remain available. No UI download is required for CLI use.
The source-tree `scripts/install-plugin.sh --with-ui plugin-ui-v0.1.0` offers
both in a single opt-in installation flow.

See [the preview guide](../examples/ui-preview/README.md) for scope, safety,
local installation, and error behavior. The UI never executes a preview or
uploads it automatically.

## 0.10.0, 2026-09-30

**The management cluster's record, delivered from ConfigHub** (#81), with
`--management-release`. The management Space publishes releases, and one root
profile on the management cluster fetches them, as Argo CD's app of apps does:
after `apply.sh` applies it once, a change to the delivery profiles reaches the
management cluster by publishing, not `kubectl`. A variant's delivery profile
joins the record only once that variant has a release, so a joining cluster
still waits for its approval. Measured on the Meridian slice:
the root took over the six delivery profiles 17 seconds after it was applied,
a change made only in ConfigHub arrived 44 seconds after publishing, and a
check deleted by hand was back in 16. See [the management cluster's
record](user/onboard-your-sveltos-fleet.md#the-management-clusters-record-delivered-from-confighub).

**Health, watched after every release too** (#71). Sveltos runs a delivery
profile's `validateHealths` only when it deploys. `cub sveltos apply` now also
writes, beside each profile's delivery profiles, a HealthCheck that judges the
workloads the profile delivers and a ClusterHealthCheck that runs it on the
profile's clusters all the time. `cub sveltos status` reads each cluster's
condition: a workload that goes down after its release was applied turns the
cluster Degraded, naming it, and Healthy again when it recovers. A rollout
in progress reads Progressing. Measured on the Meridian slice: a stopped
controller was reported in 37 seconds and its recovery in 46, while Sveltos
still said `Provisioned`
([health-2026-09-30.log](../examples/meridian-slice/health-2026-09-30.log)).
The check needs Sveltos's ClusterHealthCheck installed; without it, `apply.sh`
says so and goes on. See [live status](user/onboard-your-sveltos-fleet.md#live-status-in-confighub).

**Each cluster's facts on its Target: `cub sveltos facts`** (part of #39). For
every cluster Sveltos manages, it runs `cub k8s collect` through the
kubeconfig Sveltos reaches the cluster with, and stores the facts on the
cluster's Target: its Kubernetes version, CRDs, and storage and ingress
classes. `apply.sh` runs it after making the Targets, and goes on if a cluster
cannot be reached. Measured on the Meridian slice: all seven Targets.

## 0.9.0, 2026-09-30

**Policies held in ConfigHub, known cases, and one judge for preview and gate.**
- `--policy` and `--candidate` read policies held in ConfigHub as well as
  files, each at a revision: `<space>/<unit>`, `@<n>`, `@Tag:<tag>`, or a whole
  Space such as `mer-policies@Tag:in-force`. A policy change is a new revision,
  previewed before a person moves the tag. Each denied or unknown result
  names the policy revision behind it.
- `--tests` adds known cases: objects annotated with the stage they meet and
  the verdict they expect. A case the policies in force get wrong is reported,
  and so is a known-bad case a candidate would admit.
- `cub sveltos check` can judge with the same sandbox and policies instead of
  a worker function. The PolicyCheck it records names the policy revisions, so
  a change is released under exactly the policies it was previewed against.

**Live status says how it knows which release a cluster runs.** Sveltos does
not report which release it fetched, so `cub sveltos status` works it out from
release and apply times. The onboarding guide now says so, and why it matters:
ConfigHub moves a change order on when the reported revision equals a
release's digest. A waiting release's message now says when it was created,
which is the time `status` reads.

## 0.8.0, 2026-09-28

**Preview a change's impact before anything ships: `cub sveltos impact`.** It
evaluates each cluster's configuration under the policies in force and under a
candidate, in a disposable API server, by server-side dry run. Each object
comes out newly denied, newly allowed, unchanged, or unknown.
- `--candidate` previews a proposed policy against every configuration running.
- `--next` previews what each cluster's next promotion brings against its own
  policies.
- `--corpus` adds the revisions ConfigHub recorded as failing, so a weaker
  policy shows what it would newly allow.

Recorded on the Meridian slice ([impact-2026-09-28.log](../examples/meridian-slice/impact-2026-09-28.log)).
See [Before anything ships](user/policy-checks.md#before-anything-ships-preview-a-changes-impact).

## 0.7.0, 2026-09-28

**Check every change against your policies.** Three additions, all measured
on the Meridian kind fleet with a Kyverno checker. See [Check every change
against your policies](user/policy-checks.md).
- **`--policy <space>/<filter>`** gives every base, class base and variant a
  trigger Filter, such as a Kyverno check. It also adds `Validated` to each
  stage that has a stage ahead. A change that fails is not promoted past its
  stage, and not released.
- **`--require <type>`** makes each stage's release wait for a Pass of that
  attestation type, as well as the approval. This uses ConfigHub's
  attestation requirements, and it never lets an unchecked change through.
- **`cub sveltos check`** runs a validating function, such as
  `vet-kyverno-server`, on exactly the revisions a change order marks in a
  stage. It records a Pass, or a rejection that holds the release.

`apply.sh` adds these gates to a workflow made before them, and keeps gates
and stage settings made in ConfigHub since. A release refused for
ValidationErrors is asked for again twice, because a check may still be
running; then the script stops.

**Measured, and worth knowing:** with the checker's worker stopped, ConfigHub
still showed it `Ready` 25 minutes later, and never started its six-hour
fail-open clock. A change made in that window was never checked and was
released. Both gates read a missing result as a pass. A required check is the
gate to rely on. Reported to ConfigHub as confighubai/confighub#5530.

## 0.6.0, 2026-09-28

**Live status from Sveltos: `cub sveltos status`** (#33). It tells ConfigHub
what Sveltos delivered to each cluster. For each delivery profile, it reads the
ClusterSummary Sveltos keeps and the variant's published releases, and writes
the variant's `confighub.com/live-status`:
- Synced and Healthy, with the digest of the release the cluster runs, worked
  out from release and apply times
  ([why](user/onboard-your-sveltos-fleet.md#live-status-in-confighub));
- OutOfSync while a newer release waits;
- Degraded when Sveltos reports a failure.

Run it once, or with `--watch`.

**Delivery profiles carry health checks.** Each one lists `validateHealths`
for the Deployments, StatefulSets and DaemonSets its charts deliver, named one
by one. Sveltos then reports the profile `Provisioned` only once they are
available.
- A source profile's own checks are kept.
- A check it ran after its Helm charts now runs after the delivered
  Resources.

Sveltos runs these checks when it applies a release, not continuously, like
Helm's post-install hooks. Its ClusterHealthCheck watches continuously;
reading it is #71.

**Measured on kind:**
- with a `Healthy` prerequisite in the workflow, ConfigHub refused to promote
  into uat while test's new release was not applied yet;
- the promotion went through once `status` reported test Synced and Healthy.

**A cluster that joins is proposed, and ships once approved: `cub sveltos
watch`** (#41). Each minute it plans the saved profiles against the
SveltosClusters. For a cluster a profile newly selects, it runs `apply.sh` with
`PROPOSE_ONLY=1`, which makes the cluster's variants and approves nothing. The
release order waits in the new cluster's own stage, since a stage with nothing
new needs no approval. Once a person approves, the next look publishes the
release and applies the delivery profile. It records why it proposed each
variant, on its Space and in the order's description. A cluster no profile
selects gets nothing, and is named. See [When a cluster
joins](user/onboard-your-sveltos-fleet.md#when-a-cluster-joins).

Recorded on the Meridian kind fleet: a prod cluster registered at 13:06 was
proposed at 13:10 and waited. After the approval at 13:16 it was delivered, and
reported `Provisioned` at 13:20.

**`apply.sh` decides what to release from the published releases.** A re-run
skips a profile once every variant has a published release, before it makes a
change order. The order's own stage cannot say this: ConfigHub resolves an
order that carries no change for a freshly cloned variant, while that variant
still waits for its first release.

**`PROPOSE_ONLY=1 bash apply.sh`** is the same by hand. A release that needs
approval waits instead of failing. The stages after it wait too, and a
delivery profile waits for its variant's first release.

**Each delivery profile is labelled with its variant**:
`sveltos.confighub.com/variant: <variant Space>`. So one cluster's profile can
be applied alone (`kubectl apply -f management/<profile>.yaml -l …`) or listed.

**Starting something new** is documented. Write the ClusterProfile you would
have given Sveltos, and plan from it. It was measured with cert-manager on the
Meridian slice's two prod clusters.

## 0.5.1, 2026-09-28

**The handover compares what ConfigHub releases with what Helm installed.**
Before `handover.sh` changes anything, it runs `cub sveltos compare` for each
live chart on each cluster. The comparison is between:
- what ConfigHub last released for that cluster's variant;
- the manifest Helm recorded when Sveltos installed the chart there.

It reads Helm's record through the cluster's kubeconfig Secret on the
management cluster, the way Sveltos reaches the cluster.

- **They match** when the chart rendered the same for ConfigHub as it did on
  the cluster. The handover goes ahead.
- **They differ** when a chart branches on the cluster's Kubernetes version or
  APIs (`.Capabilities`), reads the cluster with `lookup`, or when the values
  moved on. The handover stops and names each difference, for example
  `Deployment kyverno/kyverno-admission-controller: spec.replicas is 3 on the
  cluster, 1 stored`. `ACCEPT_DIFFERENCES=yes bash handover.sh` hands over
  anyway.
- **A cluster the script cannot reach stops it too.** Sveltos often reaches a
  cluster at an address only the management cluster resolves, as with kind
  and many Cluster API setups. Set `CLUSTER_KUBECONFIGS` to a directory of
  `<cluster>.kubeconfig` files that reach them from where you run the script.
- **A cluster in pull mode** cannot be read from the management cluster. It
  is named as not compared.

**The chart rules are a package,**
[`chartrender`](../chartrender/README.md), for anything else that flattens
Helm charts into ConfigHub, such as a Flux HelmRelease or an Argo CD chart
source. It holds:
- an exact chart version;
- a rendering that repeats byte for byte;
- the hooks it left out, named;
- no stray line;
- the command to record beside the rendering;
- the comparison with a Helm release record.

**Rehearsed end to end on the release,** with the [Meridian
slice](../examples/meridian-slice/README.md):
- the three live profiles passed the export checks;
- each of the four clusters matched Helm's record object for object;
- the handover reinstalled nothing.

## 0.5.0, 2026-09-27

**The base holds what your charts render to.**
- Each chart in a profile is rendered with its values by `cub helm template`,
  ConfigHub's own Helm renderer, into one unit. It is stored in the order the
  command prints it.
- `apply.sh` records the command above each chart's unit, and `apply` writes
  the chart's values beside it, so the next version is rendered the same way.
- Each ConfigMap a profile names in `policyRefs` becomes a unit of the
  objects in it.

**One delivery profile per variant.** On the management cluster, each
variant gets one ClusterProfile, named `<profile>-<cluster>`:
- `clusterRefs` names its one cluster;
- one `policyRefs` entry reads the variant's latest approved release from
  ConfigHub's OCI gateway, every minute.

It keeps your profile's other settings: `syncMode`, `tier`, Secret
references, `kustomizationRefs`, `patches`. `dependsOn` is renamed to the
delivery profiles. See the [annotated delivery
profile](images/sveltos/sveltos-delivery-profile.svg).

**Classes differ in real fields and objects.** With `--class-label`:
- a class base holds what its class's values render differently, such as
  fields (each one protected) or whole objects (a PodDisruptionBudget Kyverno
  adds above one replica);
- the root is the class whose objects every other class also has.

**The handover leaves first, then delivers.** `handover.sh` was called
`takeover.sh` before 0.5.
1. It sets each live profile to `stopMatchingBehavior: LeavePolicies` and
   deletes it. A profile another depends on goes after its dependents,
   because Sveltos holds its deletion until they are gone.
2. Then it applies the delivery profiles, which adopt what is there. No object
   ever has two profiles managing it.

Measured: every long-running pod kept its identity, and Helm stayed at the
revision it had.

**Checks before the handover changes anything.** `handover.sh` stops, and
asks for a fresh export, if since the export:
- a live profile changed (its uid or generation);
- it reaches other clusters;
- a ConfigMap of policies changed.

**The plan refuses what cannot be held as the running chart:**
- a chart at a version range (`1.2.x`, `^1.2.0`);
- a chart read from a Flux source (`gitrepository://`, `ocirepository://`,
  `bucket://`);
- a chart that renders differently each time.

**The plan also names profiles that would come back after the handover:**
- a profile another object owns, such as a ClusterPromotion's, is skipped;
- a live profile Flux, Argo CD or Helm applies is named, with the order to
  hand it over in its source. `handover.sh` stops while it is still there.

**Helm hooks follow Sveltos's lead.**
- A chart whose hooks run at install is a problem in the plan until
  `--include-hooks <release>`. Its delivery profiles then mark the hooks
  `projectsveltos.io/driftDetectionIgnore`, as Sveltos treats hooks under
  Helm.
- Measured: a self-deleting hook Job ran once, and once more with the next
  release. Without the mark, it was recreated ten times in ninety seconds.
- Hooks for upgrade, delete or test are left out, and named.

**Delivery profiles always set `continueOnError: true`.** A chart that lists
a custom resource before its CRD, such as NVIDIA's GPU operator, otherwise
stops a fresh cluster at the first object, on every retry.

**Promotions use `--squash`.** Without it, a promotion replays the functions
a change was made with. A function run at the root then reaches a class's
clusters, even though the class base protected the field (reported as
confighubai/confighub#5529).

**Also in 0.5.0:**
- **The worker:** `apply.sh` creates the Targets' server worker with
  `cub worker create --is-server-worker`, and `worker.json` is gone.
- **A stray line from `cub helm template`** (`$comment$head$: ""`, 26 in
  Kyverno 3.8.1) is dropped at render, because ConfigHub keeps it when a unit
  is updated.
- **Each base unit is checked** to hold every object of its file.
- **Review a chart upgrade object by object:**
  `cub unit diff --space <base> <unit> --from=-1 -o mutations`.

## Upgrading from 0.4

**A fleet onboarded with 0.4 is not converted, and moving one has not been
rehearsed.** Its bases hold ClusterProfiles with values strings, and Sveltos
installs those charts with Helm. The outline:

1. Plan again from the profiles 0.4 saved (`onboard/profiles.yaml`), into new
   Spaces, and write the steps:

   ```bash
   cub sveltos apply onboard/profiles.yaml clusters.yaml --prefix <new-prefix> <your options> --out onboard-0.5
   ```

2. Before you run the new `apply.sh`, step the 0.4 delivery profiles aside:
   set `stopMatchingBehavior: LeavePolicies` on each, then delete it. The
   plan leaves profiles that come from ConfigHub alone, so it does not do
   this for you.
3. Run the new `apply.sh`. Its delivery profiles adopt what is there.
4. Remove Helm's release records, which leaves the objects:
   `kubectl -n <namespace> delete secret -l owner=helm,name=<release>` on
   each cluster.

**You now need the cub helm plugin at v0.1.1 or newer:**

```bash
cub plugin install confighub/cub-helm
```

v0.1.0 created empty units against today's server while reporting success.

**Sveltos must still be v1.14.0 or newer on the management cluster.** Earlier
releases cannot read the gzipped layers ConfigHub's gateway serves.

## Recorded on kind, stock Sveltos v1.15.0

| Example | What it shows |
| --- | --- |
| [Onboarding example](../examples/onboard/README.md) | Three live label-selector profiles (Kyverno, its policies, ingress-nginx) handed over with nothing reinstalled. Kyverno 3.8.2 and 4 replicas in one change order, staging before prod. A joining cluster gets both. |
| [The GPU operator](../examples/gpu-operator/README.md) | NVIDIA's operator on exactly the clusters approved for it; a mislabel ships nothing. The driver upgrade reaches staging first, and review lists the ClusterPolicy's `spec.driver.version` and what the chart changed besides. |
| [A slice of Meridian](../examples/meridian-slice/README.md) | Three profiles, one per class, become a root base, three class bases and four deployments. One root change reaches every class, and uat and prod keep their replicas. Recorded on 0.5.1, with the handover's checks. A cluster that joins is proposed by `cub sveltos watch` and ships once approved, recorded on 0.6.0. |

## 0.4.0, 2026-09-27

**Class bases: `--class-label <label>`.** A middle level between each base and
its clusters: one class base per value of a cluster label (Meridian's test,
uat and prod), each a variant of the root base, and each cluster's variant
cloned from its class base.
- Profiles that each pin one class and otherwise install the same charts become
  one component. Each class base departs in exactly what its profile differs in.
- The rollout workflow gains a first stage, `bases`, which carries a change into
  the class bases without releasing it.
- Spaces carry the labels `Component`, `Role` (base or deployment) and
  `Cluster`.

Recorded on kind with a slice of Meridian: Kyverno 3.8.1 to 3.8.2 went root,
class bases, then test, uat and prod in order, and each class kept its
replicas. In this version a base still held each Sveltos ClusterProfile, with a
chart's settings as a Helm values string; 0.5 replaced that.

## 0.3.0, 2026-09-27

**The GPU operator, on exactly the clusters approved for it**
([the example](../examples/gpu-operator/README.md)).
- Labelling a new cluster ships nothing by itself: planning again proposes its
  variant, and it ships once released.
- A mislabelled cluster gets nothing.
- An operator and driver upgrade reached staging first; prod was refused until
  then.
- kind has no GPUs, so no driver runs there.

**Fix:** a cluster joining a stage the workflow did not have could not be
promoted. `apply.sh` now adds only the missing stages, and keeps approval
settings made in ConfigHub since.

## 0.2.0, 2026-09-27

**Kyverno policies come into ConfigHub with their profile.**
- Each ConfigMap a profile's `policyRefs` names becomes a unit beside the
  profile, and each variant gets its own copy.
- A ConfigMap missing from the input is named, with the `kubectl` command to
  export it.
- `takeover.sh` (`handover.sh` from 0.5) names the original ConfigMap as no
  longer read.

Recorded on kind: a policy change from Audit to Enforce reached staging first.
A `:latest` pod was refused on staging and admitted on prod, until prod's own
approval and release.

## 0.1.0, 2026-09-27

**The first release as a `cub` plugin:** `cub plugin install
confighub/sveltos-confighub`.
- **`cub sveltos plan`** reads your ClusterProfiles and clusters, and shows
  what ConfigHub would hold. It changes nothing.
- **`cub sveltos apply`** writes the files and a script, `apply.sh`, to read and
  then run, and `takeover.sh` for live profiles.
- Each profile became a base with a variant per cluster, each bound to a Target
  and released stage by stage, and Sveltos delivered each variant's release.

Tested live: a `podinfo` profile went through plan, apply, `apply.sh` and
`takeover.sh`, and its Helm release stayed at revision 1 with the same pod.
