# Onboard your Sveltos fleet

You already describe your fleet in Sveltos's own terms: ClusterProfiles that
pick clusters by label and install Helm charts or policies, and the
SveltosClusters they pick from. This guide turns that into a fleet ConfigHub
governs, with three commands, and the first two change nothing.

What changes is where the truth lives. ConfigHub holds, for each cluster, the
Kubernetes objects that cluster runs: each chart rendered with its values,
each policy as the object it is. Every change is a reviewed change to those
objects, released stage by stage. Sveltos keeps doing what it does well: it
delivers each cluster's release to that cluster and repairs drift.
`cub sveltos` is how you get there; after onboarding, every change is made
with ConfigHub's own commands.

![Before and after the handover: one label-selector profile installing Kyverno on three clusters becomes a ConfigHub base with one variant per cluster, delivered by one Sveltos delivery profile per variant to the same clusters, with nothing reinstalled](../images/sveltos/sveltos-handover-before-after.svg)

A change is made once, on the base, and reaches each variant through the
stages. Each delivery profile names one cluster (`clusterRefs`) and reads one
variant's latest approved release from ConfigHub's OCI gateway. If your
profiles are live, the handover moves them over in the numbered order, with
nothing reinstalled.

You need the `cub` CLI, v0.8.13 or newer, logged in to your ConfigHub organization
(`cub auth login`), `kubectl` access to your management cluster, which must
run Sveltos v1.14.0 or newer, the plugin, and [Helm](https://helm.sh/docs/intro/install/) v3 or v4.
Sveltos v1.16.1 or newer is better: before it, a namespaced Profile can read
ConfigMaps and Secrets in other namespaces
([GHSA-p45x-hwmp-fvrj](https://github.com/projectsveltos/addon-controller/security/advisories/GHSA-p45x-hwmp-fvrj)).
`apply.sh` notes an older one and goes on, since the ClusterProfiles it writes
are not affected.

```bash
cub plugin install confighub/sveltos-confighub
```

If you installed it before, the same command brings it up to date with `cub`
v0.11.33; with an older `cub`, run `cub plugin upgrade sveltos-confighub`.

`cub sveltos` renders charts with Helm's own `helm template`, as `helm install`
renders them for a default cluster, so a chart onboarded here holds the objects
Helm would install, unless the chart reads the cluster's version or APIs (see
[what this version leaves alone](#what-this-version-leaves-alone)). (Before v0.14.1 it used `cub helm template`, which
from `cub helm` v0.1.2 previews units instead of printing them.)

In this guide:
- [The words you will meet](#the-words-you-will-meet)
- [The journey](#the-journey), in three steps:
  [export](#1-export-what-sveltos-knows), [plan](#2-see-the-plan),
  [apply](#3-write-the-steps-read-them-run-them)
- [If your profiles are live](#if-your-profiles-are-live): the handover, and its checks
- [Kyverno policies, and other `policyRefs`](#kyverno-policies-and-other-policyrefs)
- [Classes: a base per environment, or per accelerator](#classes-a-base-per-environment-or-per-accelerator)
- [Making a change afterwards](#making-a-change-afterwards): a field, a chart upgrade, the rollout
- [When a cluster joins](#when-a-cluster-joins)
- [What this version leaves alone](#what-this-version-leaves-alone)

## The words you will meet

- **Base**: what a profile's charts and policies render to, stored once. It
  reaches no cluster. A change for every cluster is made here.
- **Variant**: a copy of the base for one cluster, holding the objects that
  cluster runs. It takes every later change to the base.
- **Class base**: with `--class-label`, a level between the base and the
  clusters, one per class (test, uat, prod; or h100, rtx-pro-6000), holding
  what that class differs in.
- **Delivery profile**: one ClusterProfile per variant on your management
  cluster, addressed to that cluster alone, that fetches the variant's
  latest release from ConfigHub.
- **Space**: ConfigHub's folder for configuration. Each base, class base and
  variant gets one; your organization has a quota of them.
- **Component**: one base with its class bases and variants. There is one
  per profile, or one per set of class profiles.
- **Target**: a named destination, one per cluster. A variant's releases go
  to its cluster's Target.
- **Link**: what ties a unit to the one it takes changes from; also under a
  quota.
- **Change order**: one change moving through the stages, test to prod, with
  an approval recorded in each stage before its release. **Workflow**: the
  stages and what each waits for.

## The journey

```mermaid
flowchart LR
  ex["1. export<br/>kubectl get clusterprofiles,<br/>sveltosclusters"] --> plan["2. cub sveltos plan<br/>prints what ConfigHub<br/>would hold"]
  plan --> apply["3. cub sveltos apply<br/>writes the files<br/>and the scripts"]
  apply --> as["apply.sh<br/>ConfigHub, then your<br/>management cluster"]
  as --> ho["handover.sh<br/>only if your profiles<br/>are live"]
```

The first three steps change nothing anywhere: `plan` needs no cluster, and works
without an account, and `apply` only writes files. You read `apply.sh` before you run it.

## 1. Export what Sveltos knows

On your management cluster:

```bash
kubectl get clusterprofiles,sveltosclusters -A -o yaml > my-fleet.yaml
```

A file you wrote by hand works too; [my-fleet.yaml](../../examples/onboard/my-fleet.yaml)
is an example with three profiles and five clusters. If a profile names
ConfigMaps in `policyRefs`, the plan asks for them too.

**Starting something new.** You don't need a profile that already runs.
Write the ClusterProfile you would have given Sveltos, which selects clusters
by label and names a chart, and plan from it with a list of your clusters. You
never apply that profile to the management cluster; it is only the
description. `apply.sh` builds the base and a variant for each cluster it
selects, and puts one delivery profile per cluster in place:

```yaml
apiVersion: config.projectsveltos.io/v1beta1
kind: ClusterProfile
metadata:
  name: cert-manager
spec:
  clusterSelector:
    matchLabels:
      env: prod
  syncMode: ContinuousWithDriftDetection
  helmCharts:
    - repositoryURL: https://charts.jetstack.io
      repositoryName: jetstack
      chartName: jetstack/cert-manager
      chartVersion: v1.21.2
      releaseName: cert-manager
      releaseNamespace: cert-manager
      helmChartAction: Install
      values: |
        crds:
          enabled: true
        startupapicheck:
          enabled: false
```

```bash
kubectl get sveltosclusters -A -o yaml > clusters.yaml
cub sveltos plan cert-manager.yaml clusters.yaml --stage-label env --stages staging,prod
```

Measured on kind, with this profile selecting the two prod clusters of the
[Meridian slice](../../examples/meridian-slice/README.md): `apply.sh` made the
base (47 objects, 6 of them CRDs) and two variants, released them, and
Sveltos had cert-manager on both clusters about 75 seconds after `apply.sh`
started. It put nothing on the test and uat clusters. The startup check Job
is turned off in the values because it is a Helm hook that runs at install.
The plan would otherwise stop and ask for `--include-hooks cert-manager`.

## 2. See the plan

```bash
kubectl get configmap -n default kyverno-policies -o yaml > kyverno-policies.yaml
cub sveltos plan my-fleet.yaml kyverno-policies.yaml \
  --stage-label env --stages staging,prod --include-hooks ingress-nginx
```

The plan renders each chart, needs no cluster and works without an account,
and shows what ConfigHub would hold:

```text
kyverno  (selects env In [staging, prod])
  base     sveltos-kyverno-base  holds what its charts and policies render to, and delivers to no cluster:
    unit   kyverno  chart kyverno 3.8.1 from https://kyverno.github.io/kyverno: 71 objects (22 CRDs)
  stage staging
    staging-eu   variant sveltos-kyverno-staging-eu  ->  Target sveltos-targets/staging-eu
  stage prod
    prod-eu      variant sveltos-kyverno-prod-eu  ->  Target sveltos-targets/prod-eu
    prod-us      variant sveltos-kyverno-prod-us  ->  Target sveltos-targets/prod-us
```

```mermaid
flowchart LR
  hc["helmCharts entry<br/>kyverno 3.8.1 and its values"] -->|"helm template"| u1["unit kyverno<br/>71 objects, 22 of them CRDs"]
  pr["policyRefs ConfigMap<br/>default/kyverno-policies"] -->|"the objects it holds"| u2["unit kyverno-policies<br/>1 ClusterPolicy"]
```

Each chart becomes one unit holding the objects `helm template` renders,
in the order it prints them, with a Namespace for the release namespace in
front when the chart has none, as `helm install --create-namespace` makes it. Your labels chose the clusters, and
`--stage-label` turns them into the order a change rolls out in; leave it
out and every cluster is in one stage, `fleet`. The [full plan for the example](../../examples/onboard/plan.txt)
also lists what is left out and why, and how many Spaces and Links the fleet
needs: check your organization's quotas for both first.

**Helm hooks.** Only Helm runs hooks, so rendered objects leave them out,
as `helm template --no-hooks` does. A chart whose hooks run when it installs, such as
ingress-nginx's jobs that make its webhook certificate, is a problem in the
plan until you pass `--include-hooks <release>`. That keeps its hooks, exactly
as `helm template` prints them, and its delivery profiles
mark them the way Sveltos treats hooks when it runs Helm: annotated
`projectsveltos.io/driftDetectionIgnore`, so they are not watched for drift.
Measured on kind with a hook Job that deletes itself when it finishes, as
ingress-nginx's do: without the mark, Sveltos recreated it ten times in a
minute and a half; with it, the Job ran once, stayed gone, and ran once more
with the next release, as a Helm upgrade runs it. A chart with hooks for
delete or test cannot be kept this way, since they would run at install too;
the plan says so.

### Secrets a chart renders

ConfigHub holds no Secret value. A chart that renders a Secret, such as
oauth2-proxy's client secret from its values, gets a unit holding the rest
of its rendering. The Secrets it renders go into one Secret on the management
cluster per profile and chart, `projectsveltos/confighub-<profile>-<release>`,
of type `addons.projectsveltos.io/cluster-profile`, whose content Sveltos
deploys. Each delivery profile names it in `policyRefs`, after the release,
which holds their Namespace, so a cluster that joins or is rebuilt still gets
them once `apply.sh`, yours or the one `cub sveltos watch` runs, has written
it. Two profiles whose names come out the same, such as profile `a-b` with
chart `c` and profile `a` with chart `b-c`, are a problem in the plan. The
plan names each one with its keys, never its values:

```text
    unit   oauth2-proxy  chart oauth2-proxy 7.12.0 from https://oauth2-proxy.github.io/manifests: 5 objects
  secrets  projectsveltos/confighub-oauth2-proxy-oauth2-proxy  on the management cluster, not in ConfigHub: what chart oauth2-proxy renders, Secret oauth2-proxy/oauth2-proxy (keys client-id, client-secret, cookie-secret)
```

After onboarding, a Secret's values live where they lived before, in the
profile's chart values, which `apply` also keeps in `profiles.yaml` and the
chart's values file, as it always has, readable as your other files are. And
they live in three new places, none of them ConfigHub:

- `secrets/<profile>.yaml` in the `--out` directory, readable by you alone,
  with a `.gitignore` that keeps it out of git;
- the management cluster's Secret, which `apply.sh` writes from that file
  with a server-side apply, so no copy lands in an annotation, as
  `kubectl apply` would leave one;
- each cluster, as before, where Sveltos deploys them.

Two things follow. A change to these Secrets reaches every cluster the
profile delivers to at once, when the management cluster's Secret changes,
not stage by stage, and ConfigHub's history does not show it. And `compare`
reads them from the management cluster, so `handover.sh` checks them too.

Measured on kind with Sveltos v1.18.0, with a live profile installing
oauth2-proxy 7.12.0 on two clusters:
- no unit in ConfigHub held the client secret, raw or encoded, nor any Secret;
- `handover.sh` compared the Secret with the rest, 5 objects the same on each
  cluster, and handed over;
- each cluster's Secret kept its uid and its data, and gained Sveltos's
  labels and annotations;
- a Secret deleted on a cluster was back from the management cluster 5
  seconds after its delivery profile was marked for redeploy.

See [the log](../../examples/onboard/chart-secrets-2026-12-09.log).

A Secret that a policy ConfigMap holds would put its values in ConfigHub, so
the plan names it as a problem: move it to a Secret of type
`addons.projectsveltos.io/cluster-profile` named in `policyRefs`, which each
delivery profile keeps reading as it is.

## 3. Write the steps, read them, run them

```bash
cub sveltos apply my-fleet.yaml kyverno-policies.yaml \
  --stage-label env --stages staging,prod --include-hooks ingress-nginx --out onboard
MGMT_CONTEXT=<kubectl context of your management cluster> bash onboard/apply.sh
```

`apply` writes the files, the rendered objects among them, and one script,
and runs nothing. The script for the example is
[committed](../../examples/onboard/apply/apply.sh), so you can read exactly
what yours will do. It checks first that `cub` is logged in and is v0.8.13 or
newer, and that your management cluster runs Sveltos v1.14.0 or newer (earlier
releases cannot read the gzipped layers ConfigHub's gateway serves), then:

1. Creates one Target per cluster, named for it, and a service account,
   `<prefix>-delivery`, for Sveltos to read as. It has no role in the
   organization, and each Target grants it View and ViewChildren. It stores each cluster's facts on its Target with `cub sveltos facts`:
   its Kubernetes version, CRDs, and storage and ingress classes. It reaches
   each cluster through the kubeconfig Sveltos uses, from its Secret on the
   management cluster; a cluster only the management cluster reaches needs
   `CLUSTER_KUBECONFIGS=<dir>` holding `<cluster>.kubeconfig`, and without it
   the script goes on and says so.
2. Stores each base, and the workflow its changes follow. Above each chart
   it notes the `helm template` command the chart was rendered with,
   and `apply` writes the chart's values beside it, so the next version can
   be rendered the same way.
3. Creates each class base with what its class differs in, and each
   cluster's variant, bound to its Target. A variant is checked to hold every
   unit of its base.
4. Stores the management cluster's record: one delivery profile per variant.
5. Rolls out the first release stage by stage: promote, approve, publish.
   A variant missing a unit is never released: Sveltos would remove from its
   cluster whatever the release no longer holds.
   On recent ConfigHub servers this step can stop for a variant that has never
   been released: its change order counts it as released, so its first release
   cannot go through the order (confighubai/confighub#5794). The script says
   so, with ConfigHub's reason. You then choose: publish that variant's first
   release at head as the onboarding baseline, which skips the workflow's
   release gates for that one release, with `FIRST_RELEASE=baseline bash
   apply.sh`; or wait for ConfigHub's fix. With `PROPOSE_ONLY`, the script
   prints the command for each such variant instead. Once a variant has its
   baseline, running the script again counts it as released. Every change
   after the baseline goes through the workflow.
6. On your management cluster, adds the gateway Secret, the Secrets the
   charts render ([above](#secrets-a-chart-renders)), and the delivery
   profiles. From then on Sveltos delivers each variant's latest release to
   its cluster, within a minute of it being published, and puts back
   anything changed by hand. The script also marks each delivery profile
   with its variant's newest release
   (`profile.projectsveltos.io/redeploy: release-<n>`). On Sveltos v1.16.0
   and later a new mark makes Sveltos fetch within seconds, so a release
   the script publishes arrives in seconds (11 on kind, in a test) rather
   than at the next fetch. If the mark cannot be set, the script says so
   and goes on: the release arrives at the next fetch.

![A delivery profile as apply writes it, annotated: one per variant, addressed to one cluster by clusterRefs, drift put back, continueOnError always on, and one policyRefs entry reading the variant's latest approved release from ConfigHub's OCI gateway with a token of the delivery service account](../images/sveltos/sveltos-delivery-profile.svg)

The whole script is safe to re-run. It picks up where ConfigHub says each
step stands, and it never writes over a change made in ConfigHub since.

Sveltos reads the gateway as the service account `<prefix>-delivery`, with a
token of it: the Secret's username is the word `token`, its password the
token. A token issued this way does not expire, unless your server's policy
sets an expiry. It can pull only the releases of the Targets that grant the
account access, and the account can write nothing. The script moves the token
from `cub` into the Secret without writing it to disk or showing it, and
writes the Secret with `kubectl create` or `replace`: `kubectl apply` would
keep a copy of the token in the Secret's `last-applied-configuration`
annotation.
- **Re-runs.** The Secret records which token it holds, in the annotation
  `sveltos.confighub.com/token-jti`. A re-run keeps that token while ConfigHub
  says it is live. One that was revoked or has expired, or that belongs to an
  account made again, is replaced.
- **To rotate it without a gap,** run `ROTATE_TOKEN=1 bash apply.sh`. It puts a
  new token in the Secret and names the old one. Once the new token's
  LAST-USED moves (`cub serviceaccount token list <prefix>-delivery`, which
  names each token by the Secret it was issued for), revoke the old one with
  `cub serviceaccount token revoke <prefix>-delivery <jti>`.
- **Issuing a token takes Impersonate** on the service account; Manage does
  not include it. In our tests an organization admin could issue them, and
  so could an editor-role service account that had made the account.
- **If ConfigHub cannot be asked** whether the held token is live, the Secret
  keeps it, and the script says so.
- **A fleet onboarded before 0.15** has a Secret holding a server-hosted
  worker's ID and secret. ConfigHub v0.10.0 removed workers, so from then on
  that credential has no worker behind it. Run the new `apply.sh`: it
  replaces that Secret with a token. On a ConfigHub older than v0.10.0 it
  also names the old worker to delete once Sveltos has fetched with the
  token; until you delete it, the old worker still works there, and the
  previous version's `apply.sh` would write its credential back.

Measured on 2026-10-26 with Sveltos v1.15.0 and ConfigHub v0.9.5:
- a release pulled with username `token` and a service account's token was
  delivered;
- one token served Targets in two Spaces;
- a token of an account with no grant was refused with 403;
- a revoked token was refused with 401 at the next fetch, within a minute,
  and what was delivered stayed;
- the token's LAST-USED moved when Sveltos pulled with it, which is what
  makes the old token safe to revoke after a rotation.

### Which registry Sveltos fetches from

Every delivery profile names the registry of the ConfigHub server you are
logged in to, as that server advertises it (`OCIHost` and `OCIPort` in
`GET /api/info`): `oci.hub.confighub.com` for hub.confighub.com, and over
plain HTTP (`plainHTTP: true` on each `remoteURL`) when the server's URL is
`http://`. With no login, `plan` names `oci.hub.confighub.com`, so a plan
works without an account. A login that is broken, or a context for another
server that is not signed in, stops the plan instead of falling back. When the management cluster reaches the registry at
another address, name it with `--gateway` on `plan`, `apply` and `watch`:
`host[:port]` over TLS, or `http://host:port` over plain HTTP. A ConfigHub
server run on your laptop advertises a loopback address the clusters cannot
reach, so `plan` stops and asks for one; kind clusters on the same machine
reach it as, for example:

```bash
cub sveltos apply my-fleet.yaml --out onboard --gateway http://host.docker.internal:9093
```

### The management cluster's record, delivered from ConfigHub

By default, step 6 puts the delivery profiles on your management cluster with
`kubectl`. With `--management-release`, the management cluster takes them from
ConfigHub instead, the way Argo CD's app of apps works:
- The management Space publishes releases to the management cluster's
  Target, like any variant.
- `management/root.yaml` is one ClusterProfile, addressed to the management
  cluster itself, that fetches the latest of those releases. Each run of the
  script publishes the record if it has anything new, and makes sure the root
  is there; `kubectl` never applies a delivery profile.
- A variant's delivery profile joins the record once that variant has a
  release, beside its profile's health check. A cluster that joins still waits
  for its approval: until its variant has a release, its delivery profile
  stays out of the record. (Sveltos marks a profile `Failed`, "not found",
  while the release it points at does not exist yet, so the record never
  points at one.)
- Removing the root profile leaves everything it delivered in place
  (`stopMatchingBehavior: LeavePolicies`): withdrawing would take every add-on
  off every cluster.
- With live profiles, `handover.sh` still applies the delivery profiles
  itself, then publishes the record and applies the root, which takes them
  over.

Measured on the Meridian slice
([management-release-2026-09-30.log](../../examples/meridian-slice/management-release-2026-09-30.log)):
- The root profile was `Provisioned` 17 seconds after it was applied, and
  took over the six delivery profiles and the health check that `kubectl` had
  put there: each now names the root as its owner.
- A change made only in ConfigHub reached the management cluster 44 seconds
  after the record was published.
- A HealthCheck deleted by hand on the management cluster was back 16 seconds
  later.

## If your profiles are live

If you exported from a live management cluster, the plan says which profiles
are live, and `apply` also writes `handover.sh`, and `rollback.sh` to go
back. `apply.sh` then leaves those
profiles' delivery profiles for `handover.sh`. Run it after `apply.sh`:

```bash
MGMT_CONTEXT=<kubectl context of your management cluster> bash onboard/handover.sh
```

Before it changes anything, `handover.sh` checks that what was planned is
still what is live:
- each live profile is the one you exported, unchanged since (its uid and
  generation);
- it still reaches the clusters planned;
- each ConfigMap of policies is unchanged.

If one has moved on since the export, say a chart was upgraded in the
profile or a cluster was labelled, ConfigHub no longer holds what runs, and
the delivery profiles would change the clusters to match an older plan. So
it stops, before touching anything, and asks you to export, plan and apply
again. A run that stopped half-way can simply be run again.

Then, for each live chart on each cluster, it compares what ConfigHub
released for that cluster's variant with the manifest Helm recorded when
Sveltos installed the chart there. It reads Helm's record through the
cluster's kubeconfig Secret on the management cluster, the way Sveltos
reaches the cluster. The two match when the chart rendered the same for
ConfigHub as it did on the cluster. They differ when the chart branches on
the cluster's Kubernetes version or APIs, or reads the cluster with
`lookup`. Then the handover would change the cluster, so the script stops
and names each difference, for example:

```text
eu-central-prod1 kyverno: ConfigHub releases something other than what Helm installed, so the handover would change the cluster:
  - Deployment kyverno/kyverno-admission-controller: spec.replicas is 3 on the cluster, 1 stored
```

Helm's record holds what Helm installed, not what was set on the cluster
since: a `kubectl scale`, a `kubectl edit`, an operator or an autoscaler.
So the script also dry-runs each released object on the cluster
(`cub sveltos compare --fields`): a server-side apply under a field manager
of its own, which changes nothing. Each field the apply would take from
someone else is named, with its value, who set it and the value the
handover would give it, and stops the handover too:

```text
eu-central-prod1 web: the handover would change fields set on the cluster, which a dry run names with who set them:
  - Deployment web: .spec.replicas is 3, set by kubectl (scale), and would be 1
  - ConfigMap settings: .data.a is 2, set by kubectl-edit, and would be 1
```

A value written another way but equal, such as a cpu request released as
`0.1` that the cluster holds as `100m`, is not named. A Secret is compared
key by key with the values on the cluster, and a key that differs is named,
with who set it, never with its values; nor are env values shown. The
Secrets a chart renders, which ConfigHub does not hold, are read from the
management cluster's Secret that delivers them, and compared the same way. An object the cluster refuses even in a dry
run, say a webhook denies it or a field cannot change, is named with the
cluster's reason, and stops the handover as well: the delivery profile
would likely be refused the same way.

Find out why first. To hand over anyway, and let the delivery profiles make
those changes, run it with `ACCEPT_DIFFERENCES=yes`.

- **A cluster at an address only the management cluster can reach**, as with
  kind or many Cluster API setups: put a kubeconfig that reaches it from where
  you run the script at `<dir>/<cluster>.kubeconfig`, and set
  `CLUSTER_KUBECONFIGS=<dir>`. The script does not skip a cluster it cannot
  reach.
- **A cluster in pull mode**, which the management cluster cannot read, is
  named as not compared.

Measured on kind, against a chart Sveltos installed through Helm:
- the same values compared the same;
- a changed replica count was named, and so was a changed chart version.

Measured on kind with Kubernetes v1.35, with objects applied server-side
as field manager `helm`, then changed by `kubectl scale`, `kubectl set env`
and a merge patch: the dry run named those three fields and their managers,
did not name a cpu request written `0.1`, named a Secret's changed key
without its values, and did not name a Secret written with `stringData` and
left alone, nor a TLS Secret released but not on the cluster yet. Helm itself writes with a client-side update, which the
server reports the same way; that was not part of the measurement.

Recorded against ConfigHub v0.11.33 on 8 December 2026, with a chart Sveltos
v1.16.1 installed through Helm: a cpu request set by `kubectl edit` was named
with its manager, `kubectl-edit`, and stopped the handover, which changed
nothing. With `ACCEPT_DIFFERENCES=yes` it went ahead, and the delivery
profile put the request back to what ConfigHub releases within a minute
([handover-fields-2026-12-08.log](../../examples/onboard/handover-fields-2026-12-08.log)).

Until then your live profiles keep managing everything. `handover.sh` sets
each live profile to `stopMatchingBehavior: LeavePolicies`, so deleting it
leaves everything in place, waits until Sveltos has taken that up on each of
its clusters, and deletes it; a profile another live profile
depends on goes after it, since Sveltos holds its deletion until the
dependent is gone. Then it applies the delivery profiles, which adopt what
is there. No object ever has two profiles managing it. Do not delete a live
profile without `LeavePolicies`: by default Sveltos withdraws what it
deployed.

```mermaid
sequenceDiagram
  participant H as handover.sh
  participant L as live profile
  participant S as Sveltos
  participant D as delivery profiles
  participant C as your clusters
  H->>L: stopMatchingBehavior: LeavePolicies
  H->>L: delete, dependents first
  S-->>C: leaves every object in place
  H->>D: apply, one per variant
  D->>S: fetch each variant's release from ConfigHub
  S->>C: adopt the same objects: nothing reinstalled
```

Measured on kind: every long-running pod and the Kyverno policy kept its
identity, and each Helm release stayed at the revision it had. In an earlier
run, with the delivery profiles applied while the live ones still ran, a
live profile with drift detection took their first write as drift and ran
one more `helm upgrade`, hooks and all, and `policyRefs` objects sat in
conflict; that is why the live profiles now leave first.

Helm still records each release it installed, though ConfigHub manages the
objects now, and a `helm uninstall` would remove them. `handover.sh` prints
the command that removes the record on each cluster and leaves the objects.

If a live profile is itself applied from somewhere else, by Flux, Argo CD
or Helm, the plan says so, from the labels those tools leave, and
`handover.sh` stops while the profile is still there: deleting it would only
see it applied again, competing with its delivery profiles. Hand it over
where it comes from instead:
1. Set `stopMatchingBehavior: LeavePolicies` on it there, and let that apply.
2. Remove it there. That deletes it, and leaves everything it deployed in
   place.
3. Run `handover.sh`. It finds the profile gone and applies its delivery
   profiles.

Removing it without step 1 would withdraw its add-ons from every cluster.

### Going back

Before `handover.sh` changes a live profile, it saves it in
`onboard/handover-state/`, as it was, and so each ConfigMap of policies the
profile reads. It logs each step there too, in `handover.log`. A run that
stopped part-way keeps the copy it made before it set the profile to
`LeavePolicies`; otherwise each run saves afresh.

`rollback.sh` hands back from those copies, the handover the other way
round:

```bash
MGMT_CONTEXT=<kubectl context of your management cluster> bash onboard/rollback.sh
```

1. It sets each delivery profile to `stopMatchingBehavior: LeavePolicies`,
   waits until Sveltos has taken that up on each of its clusters, and
   deletes it, a delivery profile another depends on after the dependent.
   Everything it delivered stays in place.
2. It puts back each saved ConfigMap of policies that is gone, such as one
   you deleted once the handover was done.
3. It applies each saved live profile, which takes up what is there.

A live profile that is still there, because the handover stopped before
it, has its copy applied over it only if it is the very profile saved,
changed by nothing but the handover setting `LeavePolicies`. If it was
changed since, or deleted and made again, `rollback.sh` stops before
changing anything, rather than put back an older copy.

Each delivery profile is gone before a live profile comes back, so no
object has two profiles managing it. If Sveltos has not taken up
`LeavePolicies` on a profile's clusters within two minutes, either script
stops rather than delete it, and names the clusters it waited on; run it
again once it has. Each cluster the profile matches must have its own
ClusterSummary with `LeavePolicies`. A read that fails, with the API
server out of reach, stops either script too, rather than reading as an
object already gone. Each copy `rollback.sh` applies is moved aside, into
`handover-state/rolled-back-<time>/`, so running it again changes nothing.

ConfigHub keeps the variants. The live profiles are new objects now, so to
hand over again, export, plan and apply again, then run `handover.sh`.

Go back while Helm still records each release on the clusters: Sveltos
then takes each release up as Helm recorded it. Once you have removed that
record, as `handover.sh` suggests when the handover is settled, Helm has
no release to take up, and going back from there has not been tried.

`rollback.sh` goes back only from delivery profiles applied with `kubectl`.
With `--management-release`, the delivery profiles are in the management
record, and its root profile would apply them again once deleted, so
`rollback.sh` stops before changing anything.

Measured on kind with Sveltos v1.16.1, with a podinfo chart a live profile
installed on two clusters: handed over, then rolled back, twice, with the
variants served from a local registry in place of ConfigHub and the
comparison with Helm's record left out. Through both cycles every pod kept
its UID, and each Helm release stayed at revision 1: Sveltos took it up
again without an upgrade. Sveltos had taken up `LeavePolicies` on every
cluster by the scripts' first look, each time
([rollback-2026-12-08.log](../../examples/onboard/rollback-2026-12-08.log)).
The profile read no ConfigMap of policies, so step 2 was not part of it.

## Kyverno policies, and other `policyRefs`

A ConfigMap a profile names in `policyRefs` holds the objects Sveltos
deploys; for Kyverno, the policies themselves. The base holds those objects,
so a policy is reviewed and staged like any other change, and each cluster
gets it from its own release. After the handover the original ConfigMap is
no longer read, and `handover.sh` says so.

Secrets named in `policyRefs`, entries fetched from elsewhere, and
`kustomizationRefs` stay on each delivery profile as they were, delivered by
Sveltos from their sources; the plan names them. So do `patches`, which
Sveltos applies on top of what ConfigHub releases.

## Classes: a base per environment, or per accelerator

With `--class-label <label>`, onboarding adds a level between each base and
its clusters, the way ConfigHub's Meridian demo fleet is laid out: a root
base, one class base per value of the label, and each cluster's variant
cloned from its class base.

```bash
cub sveltos plan my-fleet.yaml --class-label class --stage-label class --stages test,uat,prod
```

- **You keep one profile per class already** (`kyverno-test`, `kyverno-uat`,
  `kyverno-prod`, each selecting its class and setting its values). The plan
  recognises them as one component, because they install the same charts.
  Each class's chart is rendered with that class's values, and its class
  base holds exactly what that rendering differs in: fields, such as
  `spec.replicas` of the admission controller's Deployment, and whole
  objects, such as the PodDisruptionBudget Kyverno adds above one replica.
  The root base is the class whose objects every other class also has, so
  the others add objects and change fields. `handover.sh` hands every
  profile over.
- **One profile covers several classes.** It gets a class base per class,
  the same as the base at first, so a change for one class has a place to go.

![One change at the root reaches three class bases; test takes 4 replicas, uat and prod keep their protected 2 and 3, and each cluster takes what its class holds. Promote with --squash](../images/sveltos/sveltos-meridian-three-levels.svg)

Each field a class departs in is protected, so a later change to the same
field at the root does not replace it. A change for every class is made
once, on the root base: the workflow's first stage, `bases`, carries it into
every class base, which are never released, and then it moves stage by stage
to the clusters. Measured on [a slice of Meridian](../../examples/meridian-slice/README.md):
Kyverno 3.8.2 and 4 replicas, both made on the root, reached every class
base in one change order. Test's clusters took the 4 replicas, and uat's and
prod's kept 2 and 3.

Protection holds on the fields ConfigHub resolves: a field, a list entry
with a name (`containers.?name=kyverno`), or a whole list. A field a class
removes cannot be protected, and the plan says so.

## Making a change afterwards

After onboarding, ConfigHub holds what runs, and a change is made to it with
ConfigHub's own commands, then taken through the stages by a change order.

```mermaid
flowchart LR
  edit["edit the base<br/>a function, or a<br/>chart upgrade"] --> co["change order"]
  co --> st["staging<br/>promote --squash,<br/>approve, publish"]
  st -->|"refused until staging<br/>has released"| pd["prod<br/>promote --squash,<br/>approve, publish"]
  st -.->|"Sveltos, within a minute"| cs["staging clusters"]
  pd -.->|"Sveltos, within a minute"| cp["prod clusters"]
```

In ConfigHub's Rollouts view, each change order shows its promotion path and
what it waits for. This one is finished: promoted through the class bases, and
promoted and released in test, uat and prod.

![A finished rollout in ConfigHub: the promotion path from source through bases, test, uat and prod, each marked promoted and released, four of four stages taken](../images/sveltos/sveltos-rollout-complete.png)

**A field**, for every cluster, on the base:

```bash
cub function set --space sveltos-kyverno-base --unit kyverno --change-desc "Admission controller at 4 replicas" -- \
  set-yq '(select(.kind == "Deployment" and .metadata.name == "kyverno-admission-controller") | .spec.replicas) = 4'
```

For one class, the same on its class base, followed by
`cub unit set-protection` on the field, so a later change at the root keeps
it.

**A chart upgrade.** Render the new version the way the chart was rendered
at onboarding, which `apply.sh` notes above the chart's unit, and store it
on the base:

```bash
{ printf 'apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n' kyverno
  helm template kyverno kyverno --repo https://kyverno.github.io/kyverno --version 3.8.2 \
    --namespace kyverno --include-crds --no-hooks -f onboard/kyverno/kyverno.values.yaml; } > kyverno.yaml
cub unit update --space sveltos-kyverno-base kyverno kyverno.yaml --change-desc "Kyverno 3.8.2"
```

The `printf` puts back the Namespace the chart does not render, which onboarding
put in front; `apply.sh` notes the exact command, with it or without it.
For a chart that renders Secrets, the command ends with `| cub sveltos
without-secrets`, which drops them, so the update stores none of their
values; it refuses empty input, as when `helm template` fails, and
`set -o pipefail` stops the pipe there too. If the new version changes them,
write them to a file with `--secrets-to`, readable by you alone, and update
the management cluster's Secret with it, knowing that every cluster takes
the new Secrets at once. Delete the file afterwards:

```bash
set -o pipefail
helm template oauth2-proxy oauth2-proxy --repo https://oauth2-proxy.github.io/manifests --version 7.13.0 \
    --namespace oauth2-proxy --include-crds --no-hooks -f onboard/oauth2-proxy/oauth2-proxy.values.yaml |
  cub sveltos without-secrets --secrets-to oauth2-proxy-secrets.yaml > oauth2-proxy.yaml
kubectl create secret generic confighub-oauth2-proxy-oauth2-proxy -n projectsveltos \
    --type addons.projectsveltos.io/cluster-profile --from-file=oauth2-proxy.yaml=oauth2-proxy-secrets.yaml \
    --dry-run=client -o yaml |
  kubectl apply --server-side --force-conflicts --field-manager cub-sveltos -f -
rm oauth2-proxy-secrets.yaml
```
A chart onboarded before v0.14.1 was rendered with `cub helm template`, whose
layout differs, so its first upgrade this way shows a large text diff. Review
it with `-o mutations`, which lists only the fields that changed.

Review it object by object: this lists what the new version changes, each
changed field by its path, including what the chart changed besides your
values, such as new RBAC rules, CRD schema and whole new objects:

```bash
cub unit diff --space sveltos-kyverno-base kyverno --from=-1 -o mutations
```

The update replaces the base's objects, so a field changed on the base since
goes back to the chart's value, and the review shows that too: upgrade
first, then change fields, in one change order. What classes and clusters
hold differently stays: a class's protected fields and added objects, and
every variant's own changes.

Then take the changes through the stages:

```bash
cub changeorder create --space sveltos-kyverno-base kyverno-3-8-2 \
  --change-workflow sveltos-kyverno-base/rollout --description "Kyverno 3.8.2"

cub variant promote --change-order sveltos-kyverno-base/kyverno-3-8-2 --target-stage staging --squash
cub variant approve --change-order sveltos-kyverno-base/kyverno-3-8-2 --stage staging
cub release publish sveltos-kyverno-staging-eu --revision ChangeOrder:sveltos-kyverno-base/kyverno-3-8-2

cub variant promote --change-order sveltos-kyverno-base/kyverno-3-8-2 --target-stage prod --squash
cub variant approve --change-order sveltos-kyverno-base/kyverno-3-8-2 --stage prod
cub release publish sveltos-kyverno-prod-eu --revision ChangeOrder:sveltos-kyverno-base/kyverno-3-8-2
cub release publish sveltos-kyverno-prod-us --revision ChangeOrder:sveltos-kyverno-base/kyverno-3-8-2
```

Promote with `--squash`, as `apply.sh` does: each variant takes the change
as one diff. Without it, a promotion replays the functions a change was made
with, one revision at a time, and a function run at the root then reaches a
class's clusters even though the class base protected that field. Measured on
kind: a root change to 4 replicas, made with `set-yq`, left the uat class base
at its protected 2, and then set the uat cluster to 4
(confighubai/confighub#5529).

ConfigHub refuses to promote into prod until staging has released the
change, and refuses each release until the change is approved in its stage;
both refusals come from the server, in its own words. What a reviewer sees
is the objects' fields: a chart upgrade shows the images and anything else
the chart changed, not a values string.

The generated workflow lets the person who promotes a change also approve
it, which one person trying this needs. Once a second person approves, set
`AllowAuthors: false` in each profile's `change-workflow.yaml`, and ConfigHub
refuses an approval from the change's author.

## Live status in ConfigHub

`cub sveltos status` tells ConfigHub what Sveltos delivered to each cluster.
Run it once, or keep it running:

```bash
cub sveltos status --kube-context <management cluster context>
cub sveltos status --kube-context <management cluster context> --watch   # every 30 seconds
```

It prints one line per cluster, and records the same reading on the newest
published release of that cluster's variant, where ConfigHub reads it:

```text
CLUSTER  SPACE             RELEASE  SYNC       HEALTH       WRITTEN  MESSAGE
mgmt     rh-sv-web-mgmt    2        OutOfSync  Progressing  yes      release 2, created 2026-10-09T16:03:18Z, not applied yet; the cluster runs release 1
prod-1   rh-sv-web-prod-1  1        Synced     Healthy      yes      release 1 applied
```

`cub release list` shows what each release holds:

```text
$ cub release list --space rh-sv-web-mgmt
NUM    TAG                                       PUBLISHED    DIGEST          LIVE                     CREATED
2      rh-sv-web-base/replicas-2-co-end          true         2a0acb546966    OutOfSync/Progressing    2026-10-09 16:03:18
1      rh-sv-web-base/onboard-a8e3fdb4-co-end    true         6fea19c3b641    Synced/Healthy           2026-10-09 16:00:47
```

**Live status is on the Release, from ConfigHub v0.8.2.** Before that,
ConfigHub read it from the Space annotation `confighub.com/live-status`, and
`cub sveltos` up to 0.13 wrote it there. ConfigHub v0.8.2 and newer read only
the Release, so 0.13's readings reach nothing: the `Healthy` gate answers
"has no live status for release 3 yet" however healthy the cluster is. From
0.14, `status` records on the Release, and removes the annotation an earlier
version left on a Space.

The reading is always of the newest release published for the Target the
Space releases to, because that is the one Sveltos fetches and the one the
`Healthy` gate reads. A release just published holds nothing until `status`
next runs; an older release keeps the last reading made of it.

Before v0.8.2, ConfigHub's component map showed the readings on each
cluster's variant, as in this picture from then. We have not looked at the
map again since live status moved:

![The Meridian slice in ConfigHub's component map: mer-kyverno-base, three class bases (prod, test, uat), and six cluster variants, each marked Live and Synced, some one release behind a rollout in progress](../images/sveltos/sveltos-meridian-tree.png)

- **Synced and Healthy:** Sveltos applied the newest release, and the
  Deployments, StatefulSets and DaemonSets it delivers were available when it
  did.
- **OutOfSync and Progressing:** the newest release was created after Sveltos
  last applied, or Sveltos is still deploying. The message names the release
  the cluster still runs.
- **Degraded:** Sveltos reports a failure, and the message says what failed.
  Sveltos can report one while a rollout's pods are still starting, and then
  tries again.

**Changes made on a cluster and put back.** A delivery profile keeps its
source profile's `syncMode`. With `ContinuousWithDriftDetection`, Sveltos
v1.17.0 and later record what they last put back, and the message names
it after what it says of the release:

```text
release 2 applied; Sveltos last put back a change made on the cluster at 2026-12-09T10:58:03Z: Deployment oauth2-proxy/oauth2-proxy
```

It names five objects at most, then says "and more". Measured on kind with
Sveltos v1.18.0: a Deployment scaled by hand from 1 to 3 was back at 1
within 10 seconds, and `status` named it. An earlier Sveltos records no such
history, and the message says nothing of drift.

**Which release a cluster runs is worked out from times.** Sveltos does not
report which release it fetched. So `status` takes the latest release created
before Sveltos last applied the delivery profile. Two releases created close
together, or clocks that disagree, can make it name the wrong one. That
matters, because the newest release is called Synced on that working-out. The
reading says what Sveltos applied and when; it is not proof that the cluster
runs that exact release. Checking the running objects against the release is
[#39](https://github.com/confighub/sveltos-confighub/issues/39)'s drift report.

One case is guarded. Sveltos stamps the time it finished applying, not the
time it fetched. A release published while Sveltos is still applying the one
before is older than that stamp, and would be taken as applied. So the newest
release is not called applied until it is older than the delivery profile's
fetch interval and 30 seconds, a minute and a half as `apply` writes them. By
then Sveltos has fetched it and started again. Until then the reading is
OutOfSync, and says the release is too new to tell.

It writes a reading only when it changes, or when the one the release holds is
older than `--refresh` (ten minutes by default). A refreshed reading has a new
time, but the health checks did not run again. A reading another reporter
wrote on the release is left alone while it is fresh or says the same. A Space
that cannot be read or written is named in an error, and the others are still
reported.

**Who may write it.** `status` writes as the `cub` user it runs as. Your own
user, as a member of the organization, can. An identity with no role in the
organization needs `View` and `ViewChildren` to read the releases (on each
variant Space, or on the Targets they release to), and `EditChildren` on the
Space, or on its Target, to record a reading; `Edit` on the Space is not
enough. Removing the annotation an earlier version left takes `Edit` on the
Space; without it the reading is still recorded, and `status` says once that
the annotation is still there.
- Measured on 2026-10-09 for a worker's bot user, against ConfigHub v0.8.10.
- Measured on 2026-10-26 for a service account signed in with a key
  (`cub auth login --private-key=<file>`), against ConfigHub v0.9.5:
  `EditChildren` on one Target let it record that Target's reading, and it
  was refused for the other.

Give `status` an account of its own rather than `<prefix>-delivery`, whose
token sits in a Secret on the management cluster: that account should only
pull.

```bash
cub serviceaccount create <prefix>-reporter
cub target update <cluster> --space <prefix>-targets \
  --permission "View:serviceaccount:<prefix>-reporter" \
  --permission "ViewChildren:serviceaccount:<prefix>-reporter" \
  --permission "EditChildren:serviceaccount:<prefix>-reporter"
cub serviceaccount key add <prefix>-reporter --generate <prefix>-reporter.jwk
cub context create <prefix>-reporter --server https://hub.confighub.com
cub --context <prefix>-reporter auth login --private-key=<prefix>-reporter.jwk
CUB_CONTEXT=<prefix>-reporter cub sveltos status --kube-context <management cluster context> --watch
```

Keep the key file where only you can read it. A key sign-in lasts a day.
`status --watch` reads the context's saved sign-in again before each
reading, but only `cub` renews it, from the key, and only once it is within a
minute of expiring. So beside the watch, run
`cub --context <prefix>-reporter auth get-token >/dev/null` every few
minutes, or restart the watch.

**Health comes from Sveltos, when it deploys and after.** Each delivery
profile carries `validateHealths` for the workloads its charts deliver, named
one by one, and Sveltos reports the profile `Provisioned` only once they are
available. Sveltos checks this when it applies a release, not afterwards: the
Sveltos project confirms these checks are like Helm's post-install and
post-upgrade hooks.

So `apply` also writes a continuous check for each profile, in
`management/<profile>-health.yaml`, which `apply.sh` applies after the
delivery profiles and ConfigHub holds in the management record:
- a **HealthCheck** that judges the Deployments, StatefulSets and DaemonSets
  the profile delivers, named one by one: Progressing while one rolls out,
  Degraded once too few of its pods are available;
- a **ClusterHealthCheck** that runs it on the profile's clusters all the time,
  and emits a Kubernetes event when a cluster's health changes.

`status` reads each cluster's condition from the ClusterHealthCheck. A
workload that goes down after its release was applied turns the cluster
Degraded, naming it, while its release stays Synced; it turns Healthy again
when the workload recovers. ConfigHub's `Healthy` gate then holds the next
stage while a cluster is Degraded. Measured on the Meridian slice
([health-2026-09-30.log](../../examples/meridian-slice/health-2026-09-30.log)):
- a Kyverno controller stopped on test1 after its release was reported in 37
  seconds, naming it, and its recovery 46 seconds after it came back, while
  Sveltos still reported the profile `Provisioned`;
- later that morning, with the laptop overloaded, Kyverno's pods began
  restarting on their own. The check found it on all six clusters, which
  `status` had reported Synced and Healthy minutes before.

Sveltos's other liveness type, `Addons`, stayed passing throughout: it follows
what Sveltos deployed, not whether it is running.

A ClusterHealthCheck chooses clusters by label only, while a delivery profile
names its one cluster. So the check selects by the profile's own labels, with
every class of a component (for Meridian, `class In (test, uat, prod)`). A
profile that names its clusters by `clusterRefs` is checked on every cluster
Sveltos manages; a cluster without its workloads passes.

A delivery profile written by 0.5 or earlier has no apply-time checks, and
`status` says so, with health `Unknown` unless a continuous check covers it.
Run `apply` again and apply the new `management/<profile>.yaml` to add both.

**ConfigHub can gate a rollout on it.** A stage in the change workflow can
list `Healthy` among its prerequisites. ConfigHub then refuses to promote
into that stage until every cluster in the stage ahead reports Synced and
Healthy. Measured on the Meridian slice, with `Healthy` added before uat:

```text
$ cub variant promote --change-order mer-kyverno-base/healthy-gate-probe --target-stage uat --squash
Failed: Variant 'eu-central-test1' is not synced
```

To use it, add `Healthy` to the `Prerequisites` of each stage after the
first in `change-workflow.yaml`, and keep `cub sveltos status --watch`
running. Without the reporter, the gate never opens. ConfigHub reads the
newest published release of each Space in the stage ahead: it must be Synced
and Healthy, with nothing running or failed. Measured on 2026-10-09 on two
kind clusters, against ConfigHub v0.8.10, with `Healthy` added before prod:

```text
$ cub variant promote --change-order rh-sv-web-base/replicas-3 --target-stage prod --squash
Failed: Variant 'mgmt' has no live status for release 3 yet          # published; 0.13 had reported Synced and Healthy, to the annotation
Failed: Variant 'mgmt' release 2 is not synced (OutOfSync)           # an earlier change, reported by 0.14 before Sveltos applied it
```

The same promotion passed once `status` had recorded Synced and Healthy on
release 3. The whole run is in
[live-status-2026-10-09.log](../../examples/onboard/live-status-2026-10-09.log).

## When a cluster joins

Register the cluster with Sveltos and label it as you always have. Nothing
ships to it yet: a label no longer deploys anything by itself. Then plan and
apply again, with the same options, from the profiles `apply` saved (with
the ConfigMaps they name) and a fresh cluster list:

```bash
kubectl get sveltosclusters -A -o yaml > clusters.yaml
cub sveltos plan onboard/profiles.yaml clusters.yaml --stage-label env --stages staging,prod --include-hooks ingress-nginx
cub sveltos apply onboard/profiles.yaml clusters.yaml --stage-label env --stages staging,prod --include-hooks ingress-nginx --out onboard
MGMT_CONTEXT=<kubectl context of your management cluster> bash onboard/apply.sh
```

```mermaid
flowchart LR
  lab["label the new cluster:<br/>nothing ships yet"] --> pl["plan and apply<br/>from onboard/profiles.yaml"]
  pl --> v["its variant, cloned from<br/>the base as it stands today"]
  v --> rel["approved and released<br/>through its stage"]
```

The plan shows the new cluster's variants. The script leaves every existing
variant as it is. It clones the new one from the base as the base stands
today, including every change made since onboarding, and releases it through
its stages. So joining the fleet is one reviewed change rather than a side
effect of a label.

### Let `cub sveltos watch` propose it

Run by hand as above, `apply.sh` approves the release itself. `cub sveltos
watch` does the same work as each cluster registers, but approves nothing:

```bash
cub sveltos watch onboard/profiles.yaml --out onboard --kube-context <management cluster context> \
  --stage-label env --stages staging,prod --include-hooks ingress-nginx
```

Give it the options you planned with. Every minute it reads the
SveltosClusters and plans them against the saved profiles. When a profile
newly selects a cluster:

1. It writes the plan to `onboard` again and runs `apply.sh` with
   `PROPOSE_ONLY=1`. The cluster's variants are made, and the release order
   is promoted stage by stage.
2. A stage with nothing new for its variants needs no approval. So the order
   stops at the new cluster's own stage, waiting for a person:

   ```
   kyverno waits for approval in stage prod: cub variant approve --change-order sveltos-kyverno-base/onboard-1a2b3c4d --stage prod
   ```

3. Nothing reaches the cluster yet. Its delivery profile is applied only once
   its variant has a release.
4. Once someone approves, the watcher's next look runs `apply.sh` again. That
   publishes the release, finishes the order and applies the delivery
   profile, marked with the new release, and Sveltos delivers within
   seconds.

While it waits, the watcher only looks. It runs `apply.sh` again only when the
order has gained an approval.

It records why it proposed each variant:
- in the release order's description, for example `Proposed by cub sveltos
  watch: prod-us joined (env=prod, region=us); selected by env in (staging,
  prod)`;
- on the variant's Space, as the annotation `sveltos.confighub.com/joined`
  (the cluster, its labels, the profile, the selector, the stage and the
  order);
- in `onboard/watch.log`, with everything `apply.sh` printed.

**What it refuses:**
- A cluster no profile selects gets nothing. The watcher names it once.
- A cluster the plan cannot place, such as one whose stage label is not one of
  the stages, stops every proposal until it is fixed. The watcher shows the
  plan's problem.
- It will not run while a profile you onboarded is still live on the
  management cluster: run `handover.sh` first.

`--once` looks once and stops. `PROPOSE_ONLY=1 bash onboard/apply.sh` is the
same behaviour by hand.

Recorded on the Meridian kind fleet
([join-2026-09-28.log](../../examples/meridian-slice/join-2026-09-28.log)):

| Time (UTC) | What happened |
| --- | --- |
| 13:06 | eu-central-prod4 registered with Sveltos, labelled `class: prod` |
| 13:10 | The watcher proposed `mer-kyverno-eu-central-prod4`. The order passed test and uat with no approval and waited in prod. Nothing reached the cluster. |
| 13:16 | A person approved: `cub variant approve --change-order mer-kyverno-base/onboard-f68adc1c --stage prod` |
| 13:18 | The watcher published the release and applied the delivery profile |
| 13:20 | Sveltos reported it `Provisioned`, with the same Kyverno as the other prod clusters |

**Two things ConfigHub does here:**
- A release order promoted through stages with nothing new for their
  variants needs no approval in them. Publishing reports no changes, the next
  stage opens, and the order completes.
- An order that carries no change for a freshly cloned variant is marked
  resolved, although that variant still waits for its first release and its
  approval. So the watcher and `apply.sh` decide what waits from the
  published releases, not from the order's stage.

eu-central-prod3 and eu-central-prod4 in the component map above are the two
clusters that joined this way.

### A cluster rebuilt under the same name

Sveltos delivers nothing to a cluster deleted, created again and registered
again under the same name before Sveltos marks it down: its summaries still
read `Provisioned`, for the cluster that was there before ([known
behaviours](known-behaviours.md)). The watcher notices. At each look it reads
each cluster's `kube-system` UID, which a cluster keeps all its life and a new
one does not share, and keeps it on the cluster's variant Spaces as
`sveltos.confighub.com/cluster-uid`. When the UID changes, it marks the
cluster's delivery profiles with `profile.projectsveltos.io/redeploy:
rebuilt-<new UID>`, and Sveltos delivers everything again:

```
2026-12-09T07:13:22Z prod-us was rebuilt (kube-system UID 082e4028-9123-4037-93da-3f697dfd80f7, was 904e97f0-75c2-4106-94ad-1ae9047091dc): marked podinfo-prod-us with profile.projectsveltos.io/redeploy=rebuilt-082e4028-9123-4037-93da-3f697dfd80f7, so Sveltos delivers p148-podinfo-prod-us again
```

- **Where it is recorded:** on the variant's Space as
  `sveltos.confighub.com/rebuilt` (both UIDs, the profiles marked, when), and
  in `onboard/watch.log`.
- **How it reaches the clusters:** through the kubeconfig Sveltos uses, from
  its Secret on the management cluster. If that names an address only the
  management cluster reaches, as kind's do, pass `--kubeconfigs <dir>` with a
  `<cluster>.kubeconfig` for each, as for `cub sveltos facts`. Each must reach
  the cluster it is named for: one that reached another cluster would read as
  a rebuild. A cluster it cannot reach, or one in pull mode without such a
  file, is named once, and read again at each look. Up to eight clusters are
  read at once; reading a cluster's `kube-system` gives up after ten seconds.
- **What it does not catch:** a cluster it never read before the rebuild. The
  first look records each cluster's UID and marks nothing; after that the UID
  is kept in ConfigHub, so a rebuild while the watcher is stopped is found
  when it starts again.
- **A mark that cannot be set** is tried again at the next look. A mark set
  whose record ConfigHub refused is set again, unchanged, at the next look,
  and the rebuild is reported again.

Measured on 9 December 2026, on kind with Sveltos v1.18.0
([the log](../../examples/onboard/rebuilt-cluster-2026-12-09.log)): prod-us
was deleted, created again and registered again 49 seconds later, and Sveltos
never marked it down. The watcher read the clusters only through
`--kubeconfigs`, as Sveltos's addresses on kind are not reachable from the
host. It read the new cluster two seconds before Sveltos had it and marked its
delivery profile, and podinfo was back on it 10 seconds after it was
registered again. The other cluster was left alone.

## What you will see

Every command in this guide was rehearsed end to end on kind clusters running
stock Sveltos v1.15.0; the [rehearsal record](../planning/onboarding-rehearsal.md)
says what was measured, and [examples/onboard](../../examples/onboard) runs it
again on your machine.

## What this version leaves alone

- Namespaced `Profile` objects; it onboards `ClusterProfile`s.
- Profiles that select through ClusterSets, or that Sveltos's event framework
  made.
- Charts whose values are templated per cluster or come from `valuesFrom`,
  ConfigMaps Sveltos instantiates as templates, and `policyRefs` deployed to
  the management cluster itself (`deploymentType: Local`). The plan names
  each as a problem.
- Charts that render differently each time they are rendered, through
  `lookup` or random values; set those values explicitly.
- Charts at a version range (`1.2.x`, `^1.2.0`) or read from a Flux source
  (`gitrepository://`, `ocirepository://`, `bucket://`). What ConfigHub
  renders must be the exact chart that is running, so the plan names each as
  a problem; pin the version that runs.
- Profiles another object owns, such as those a ClusterPromotion makes; the
  plan skips them, since the owner would make them again. Govern the owner.
- Charts that render differently by the cluster's Kubernetes version or APIs
  (`.Capabilities`), or through `lookup`. `helm template` renders them for
  a default cluster without reading it, so the plan cannot know.
  `handover.sh` finds where the result differs from what Helm installed, and
  stops.
- Profiles that select no cluster today, and clusters no profile selects;
  the plan lists them.

Cluster API clusters are addressed as their `Cluster`, the same structural
way; that path has not been rehearsed live yet.
