#!/usr/bin/env bash
# Onboard ingress-nginx, kyverno, kyverno-policies into ConfigHub: one variant per cluster per profile.
# Written by `cub sveltos apply`. Read it, then run it:
#
#   MGMT_CONTEXT=<kubectl context of your management cluster> bash apply.sh
#
# cub uses its current context; set CUB_CONTEXT to choose another.
# Steps 1 to 4 only create records in ConfigHub: each base holds the objects
# its charts and policies rendered to, in the files beside this script. Step 5
# is the first release: each stage is promoted, approved, released. All of it
# is safe to re-run, which is also how a cluster that joined since gets its
# variants. Step 6 is the one change to your management cluster: a Secret
# holding the gateway credential, and one delivery profile per variant (with
# --management-release, the published management record and the root profile
# that fetches it).
#
# Sveltos fetches each variant's releases from the registry of the ConfigHub
# server this was planned for (another with cub sveltos apply --gateway):
#   oci://oci.hub.confighub.com/space/<space>:latest
#
# PROPOSE_ONLY=1 bash apply.sh approves nothing: a release waits for a
# person to approve it in ConfigHub, and a delivery profile for its release.
set -euo pipefail
cd "$(dirname "$0")"
k() { kubectl ${MGMT_CONTEXT:+--context "$MGMT_CONTEXT"} "$@"; }
step() { printf '\n== %s\n' "$*"; }
# Re-running picks up where ConfigHub says each first release stands: once
# every variant has a published release, there is nothing to release, and a
# variant with nothing new is kept. A cluster that joined since has none, so
# a new change order releases it. (The order's own stage cannot say this: an
# order that carries no change for a freshly cloned variant is resolved
# while that variant still waits for its first release.)
# releases <Space>: how many published releases hold units. A Space given a
# release Target gets a first release with none at once, since ConfigHub
# v0.11.33 (cub variant create --target makes one), and it releases nothing,
# so it is not counted. A release that holds no units has no UnitCount.
releases() { cub release list --space "$1" -o 'jq=[.[] | select(.Release.Published and (.Release.UnitCount // 0) > 0)] | length'; }
released() { [ "$(releases "$1")" -gt 0 ]; }
rolled_out() { local s; for s in "$@"; do released "$s" || return 1; done; }
# A class base takes its departures once, as a fresh clone (an empty
# revision, then the clone), and they touch only their own fields and
# objects. Later revisions are changes made in ConfigHub, which a re-run
# leaves alone.
fresh() { [ "$(cub unit get --space "$1" "$2" -o jq=.Unit.HeadRevisionNum)" -le 2 ] || { echo "$1/$2 already has its departures"; return 1; }; }
# A base unit holds every object of its file: a document lost on the way
# shows as a different count. (ConfigHub may lay the YAML out its own way,
# so the count is of objects, not bytes.) Later revisions, changes made in
# ConfigHub since, are left alone.
stored() {
  [ "$(cub unit get --space "$1" "$2" -o jq=.Unit.HeadRevisionNum)" -le 2 ] || return 0
  local have want
  want=$(grep -c '^kind:' "$3" || true)
  have=$(cub unit data --space "$1" "$2" | grep -c '^kind:' || true)
  [ "$have" = "$want" ] || { echo "$1/$2 holds $have objects, but $3 has $want; compare them with: cub unit data --space $1 $2 | diff - $3" >&2; return 1; }
}
# A variant must hold every unit of its base before it is released: Sveltos
# removes from a cluster whatever a release no longer holds.
holds() {
  local n; n=$(cub unit list --space "$1" -o jq=length)
  [ "$n" -ge "$2" ] || { echo "$1 holds $n of its $2 units; run this script again" >&2; return 1; }
}
# A cluster that joins in a stage the workflow does not have yet adds that
# stage. Only the stages are patched, so approval settings made since stay.
stages_are() { [ "$(cub changeworkflow get --space "$1" "$2" -o 'jq=[.ChangeWorkflow.Stages[].Name] | join(",")')" = "$3" ]; }
# A promotion takes each unit's change as one diff (--squash). Walked
# revision by revision, it replays the functions a change was made with,
# and a function run at the root then reaches a class's clusters although
# the class base protected the field (measured on kind). Promoting a large
# unit, a chart with its CRDs, can also outlast the request: cub reports no
# response while the server finishes. A promotion is idempotent, so it is
# asked again, and a change order with nothing left to promote has done it.
promote() {
  local out i
  for i in 1 2 3; do
    out=$(cub variant promote --change-order "$1" --target-stage "$2" --squash --quiet 2>&1 >/dev/null) && return 0
    case "$out" in *"nothing left to promote"*) return 0 ;; esac
    sleep "${RETRY_SECONDS:-15}"
  done
  echo "$out" >&2; return 1
}
# A release ConfigHub refuses for outstanding ValidationErrors may only be
# waiting for a check still running, so it is asked again; one refused
# three times is held by the policy, and the script stops.
publish() {
  local out i reason kind
  holds "$1" "$3" || return 1
  for i in 1 2 3; do
    out=$(cub release publish "$1" --revision "ChangeOrder:$2" --quiet 2>&1) && return 0
    case "$out" in
      *"no changes were made since :latest bundle"*) echo "$1 already released"; return 0 ;;
      *"requires "*"attestation(s)"*)
        [ -n "${PROPOSE_ONLY:-}" ] || { echo "$out" >&2; return 1; }
        reason=${out##*requires }; waitfor=${reason%%:*}; waiting=$4
        if [ "$waitfor" = approval ]; then echo "$1 waits for approval"; else kind=${reason#*: }; kind=${kind#* }; echo "$1 waits for $waitfor: cub attestation create --space $1 --type ${kind%% *} --change-order $2"; fi
        return 0 ;;
      *"outstanding ValidationErrors"*) sleep "${RETRY_SECONDS:-15}" ;;
      *"the tag marks no revision of a unit that has been released"*)
        order_released "$1" "$2" || { echo "$out" >&2; return 1; }
        echo "$1 already released; $2 has nothing more for it"; return 0 ;;
      *"HTTP 422"*) refused_first "$1" "$2" || { echo "$out" >&2; return 1; }; baseline "$1" "$2" "$out"; return $? ;;
      *) echo "$out" >&2; return 1 ;;
    esac
  done
  echo "$1 is held by its policy checks, so it is not released: $out" >&2; return 1
}
# ConfigHub #5794: a change order over variants just cloned from their base
# counts them as released, so a variant's first release cannot go through it;
# the publish is refused (422) and an approval records nothing. Until ConfigHub
# fixes that, a variant that has never been released can get its first
# release at head instead, as the onboarding baseline: what its base holds,
# which the handover compared with what each cluster runs. It skips the
# workflow's release gates for that one release, so it is your call:
# FIRST_RELEASE=baseline bash apply.sh publishes it; otherwise the script
# stops and says so. With PROPOSE_ONLY it is never published by the script.
# refused_first <variant> <base>/<order> is the state #5794 leaves, and only
# that one: the order says Released, and the variant has no release. A cub
# that fails, or any other refusal, such as an approval still to come, is not.
refused_first() {
  local n state
  n=$(releases "$1") || return 1
  [ "$n" = 0 ] || return 1
  state=$(cub changeorder get --space "${2%%/*}" "${2#*/}" -o 'jq=.ChangeOrder.State') || return 1
  [ "$(printf '%s' "$state" | tr -d '"')" = Released ]
}
# order_released <variant> <base>/<order>: the variant has a release, and the
# order lists it among the Spaces it has released, so it has nothing for it.
# ConfigHub then refuses to publish the order there, as the release would
# leave out the variant's units: after its onboarding baseline, for one.
order_released() {
  local n id ids
  n=$(releases "$1") || return 1
  case "$n" in ""|0) return 1 ;; esac
  id=$(cub space get "$1" -o jq=.Space.SpaceID | tr -d '"') || return 1
  ids=$(cub changeorder get --space "${2%%/*}" "${2#*/}" -o 'jq=(.ChangeOrder.ReleasedSpaceIDs // []) | join(" ")' | tr -d '"') || return 1
  [ -n "$id" ] && case " $ids " in *" $id "*) true ;; *) false ;; esac
}
baseline() {
  if [ -n "${PROPOSE_ONLY:-}" ] || [ "${FIRST_RELEASE:-}" != baseline ]; then
    echo "$1 has never been released, and ConfigHub refuses its first release through $2 (confighub#5794): $3"
    echo "  Once you have reviewed it, publish its first release at head as the onboarding baseline, then run this script again:"
    echo "  cub release publish $1 --annotation sveltos.confighub.com/first-release=baseline"
    [ -n "${PROPOSE_ONLY:-}" ] && return 0
    echo "  (or run this script with FIRST_RELEASE=baseline, which does it for every such variant)"; return 1
  fi
  cub release publish "$1" --annotation sveltos.confighub.com/first-release=baseline --quiet || { echo "$3" >&2; return 1; }
  echo "$1: first release published at head as the onboarding baseline (confighub#5794)"
}
# PROPOSE_ONLY=1 approves nothing. Each stage is promoted, and a release
# waits in ConfigHub until a person approves it; run the script again to
# publish what was approved. A stage with nothing new for its variants needs
# no approval, so a joining cluster waits in its own stage only.
# cub sveltos watch runs the script this way when a cluster joins.
approve() { [ -n "${PROPOSE_ONLY:-}" ] || cub variant approve --change-order "$1" --stage "$2" --quiet; }
awaits() { [ -z "$waiting" ] || [ "$waitfor" != approval ] || echo "$1 waits for approval in stage $waiting: cub variant approve --change-order $2 --stage $waiting"; }
# deliver <profile> <variant Spaces>: apply the profile's delivery profiles.
# With PROPOSE_ONLY, only those whose variant has a release; the others
# follow on the run after their release is approved.
deliver() {
  local p=$1 file=management/$1.yaml health s; shift
  health=$(health_file "management/$p-health.yaml")
  if [ -z "${PROPOSE_ONLY:-}" ]; then
    k apply -f "$file"
  else
    for s in "$@"; do
      if released "$s"; then
        k apply -f "$file" -l "sveltos.confighub.com/variant=$s"
      else
        echo "$s has no release yet, so its delivery profile waits"
      fi
    done
  fi
  for s in "$@"; do redeploy "$s"; done
  watch_health "$health"
}
# redeploy <variant Space>: mark the variant's delivery profile with its
# newest published release. Sveltos v1.16.0 and later then fetch it within
# seconds (11 on kind, in a test) rather than at the next fetch, within a
# minute. The mark changes only when a release is published; an older
# Sveltos ignores it. It only speeds delivery up, so when it cannot be set
# the script says so and goes on.
redeploy() {
  local n
  n=$(cub release list --space "$1" -o 'jq=[.[] | select(.Release.Published) | .Release.ReleaseNum] | max // 0') ||
    { echo "$1: could not read its newest release, so its delivery profile is not marked and Sveltos fetches it within a minute" >&2; return 0; }
  case "$n" in
    0) return 0 ;;
    ''|*[!0-9]*) echo "$1: its newest release read as '$n', so its delivery profile is not marked and Sveltos fetches it within a minute" >&2; return 0 ;;
  esac
  k annotate clusterprofile -l "sveltos.confighub.com/variant=$1" profile.projectsveltos.io/redeploy="release-$n" --overwrite >/dev/null ||
    echo "$1: its delivery profile could not be marked, so Sveltos fetches release $n within a minute" >&2
}
# watch_health <file>: the profile's continuous health check, which Sveltos
# runs on its clusters all the time. A management cluster without Sveltos's
# health checks installed goes on without it.
watch_health() {
  [ -f "$1" ] || return 0
  k apply -f "$1" || echo "Sveltos's ClusterHealthCheck is not installed here, so health is checked only when Sveltos deploys"
}
# health_file <file>: the profile's health check to apply. Sveltos v1.17.0
# and later name a ClusterHealthCheck's clusters by clusterRefs, so a profile
# that names its clusters is checked on those alone, from <file>'s -refs.yaml
# sibling. An older Sveltos has no such field, and checks every cluster.
health_file() {
  local refs=${1%.yaml}-refs.yaml v
  v=$(k get deployment addon-controller -n projectsveltos -o jsonpath='{.spec.template.spec.containers[0].image}' 2>/dev/null) || v=
  v=${v%@*}; v=${v##*:}
  if [ -f "$refs" ] && [ "$(printf '%s\n' v1.17.0 "$v" | sort -V | head -1)" = v1.17.0 ]; then echo "$refs"; else echo "$1"; fi
}

step "0/6 Check before changing anything"
cub space list --quiet >/dev/null || { echo "cub is not logged in: run cub auth login"; exit 1; }
# Sveltos pulls with a service account's token, which cub v0.8.13 and later
# issue. The help text is read into a variable first: a pipe into grep -q
# would end cub early, which pipefail reports as a failure.
case "$(cub serviceaccount token create --help 2>&1)" in *--expires-in*) ;; *) old_cub=1 ;; esac
[ -z "${old_cub:-}" ] || { echo "cub is older than v0.8.13, which this script needs for service accounts: run cub upgrade"; exit 1; }
image=$(k get deployment addon-controller -n projectsveltos -o jsonpath='{.spec.template.spec.containers[0].image}')
version=${image##*:}
if [ "$(printf '%s\n' v1.14.0 "$version" | sort -V | head -1)" != v1.14.0 ]; then
  echo "the management cluster runs addon-controller $version; ConfigHub's gateway serves gzipped layers, which Sveltos reads from v1.14.0"; exit 1
fi
if [ "$(printf '%s\n' v1.16.1 "$version" | sort -V | head -1)" != v1.16.1 ]; then
  echo "note: addon-controller $version is older than v1.16.1, which stops a namespaced Profile reading other namespaces (GHSA-p45x-hwmp-fvrj); upgrade Sveltos when you can"
fi

step "1/6 One named Target per cluster, in sveltos-targets"
cub space create sveltos-targets --allow-exists --quiet
# The service account Sveltos pulls with. It has no role in the organization,
# and holds View and ViewChildren on each Target, to find it and pull its
# Releases; it can write nothing.
cub serviceaccount create sveltos-delivery --allow-exists --quiet
# --allow-exists leaves a Target that already exists as it is, so the grant
# is made with update, which adds it to a Target from an earlier run too.
grant=(--permission "View:serviceaccount:sveltos-delivery" --permission "ViewChildren:serviceaccount:sveltos-delivery")
cub target create mgmt --space sveltos-targets --allow-exists --quiet
cub target update mgmt --space sveltos-targets --quiet "${grant[@]}"
cub target create prod-eu --space sveltos-targets --allow-exists --quiet
cub target update prod-eu --space sveltos-targets --quiet "${grant[@]}"
cub target create prod-us --space sveltos-targets --allow-exists --quiet
cub target update prod-us --space sveltos-targets --quiet "${grant[@]}"
cub target create staging-eu --space sveltos-targets --allow-exists --quiet
cub target update staging-eu --space sveltos-targets --quiet "${grant[@]}"
# Each cluster's facts (Kubernetes version, CRDs, storage and ingress classes)
# on its Target, read through the kubeconfig Sveltos reaches it with. A cluster
# only the management cluster reaches needs CLUSTER_KUBECONFIGS=<dir> holding
# <cluster>.kubeconfig; without it, onboarding goes on and says so.
cub sveltos facts ${MGMT_CONTEXT:+--kube-context "$MGMT_CONTEXT"} --targets sveltos-targets ${CLUSTER_KUBECONFIGS:+--kubeconfigs "$CLUSTER_KUBECONFIGS"} || echo "Some clusters' facts were not collected; run cub sveltos facts again once they can be reached"

step "2/6 One component per profile: a base holding what its charts and policies render to, and a rollout workflow"
cub component create sveltos-ingress-nginx --allow-exists --quiet
cub space create sveltos-ingress-nginx-base --component sveltos-ingress-nginx --label Component=sveltos-ingress-nginx --label Role=base --allow-exists --quiet
# ingress-nginx is rendered with: { printf 'apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n' ingress-nginx; helm template ingress-nginx ingress-nginx --repo https://kubernetes.github.io/ingress-nginx --version 4.15.1 --namespace ingress-nginx --include-crds; }
cub unit create --space sveltos-ingress-nginx-base ingress-nginx ingress-nginx/ingress-nginx.yaml --change-desc 'Onboard ingress-nginx: chart ingress-nginx 4.15.1 from https://kubernetes.github.io/ingress-nginx' --allow-exists --quiet
stored sveltos-ingress-nginx-base ingress-nginx ingress-nginx/ingress-nginx.yaml
cub changeworkflow create --space sveltos-ingress-nginx-base rollout --filename ingress-nginx/change-workflow.yaml --allow-exists --quiet
stages_are sveltos-ingress-nginx-base rollout prod || echo '{"Stages":[{"Name":"prod","WhereSpace":"Labels.Stage = '\''prod'\''","ReleasePrerequisites":["approval"]}]}' | cub changeworkflow update --patch --space sveltos-ingress-nginx-base rollout --from-stdin --quiet
cub component create sveltos-kyverno --allow-exists --quiet
cub space create sveltos-kyverno-base --component sveltos-kyverno --label Component=sveltos-kyverno --label Role=base --allow-exists --quiet
# kyverno is rendered with: { printf 'apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n' kyverno; helm template kyverno kyverno --repo https://kyverno.github.io/kyverno --version 3.8.1 --namespace kyverno --include-crds --no-hooks -f kyverno/kyverno.values.yaml; }
cub unit create --space sveltos-kyverno-base kyverno kyverno/kyverno.yaml --change-desc 'Onboard kyverno: chart kyverno 3.8.1 from https://kyverno.github.io/kyverno' --allow-exists --quiet
stored sveltos-kyverno-base kyverno kyverno/kyverno.yaml
cub changeworkflow create --space sveltos-kyverno-base rollout --filename kyverno/change-workflow.yaml --allow-exists --quiet
stages_are sveltos-kyverno-base rollout staging,prod || echo '{"Stages":[{"Name":"staging","WhereSpace":"Labels.Stage = '\''staging'\''","ReleasePrerequisites":["approval"]},{"Name":"prod","WhereSpace":"Labels.Stage = '\''prod'\''","Prerequisites":["Released"],"ReleasePrerequisites":["approval"]}]}' | cub changeworkflow update --patch --space sveltos-kyverno-base rollout --from-stdin --quiet
cub component create sveltos-kyverno-policies --allow-exists --quiet
cub space create sveltos-kyverno-policies-base --component sveltos-kyverno-policies --label Component=sveltos-kyverno-policies --label Role=base --allow-exists --quiet
cub unit create --space sveltos-kyverno-policies-base kyverno-policies kyverno-policies/kyverno-policies.yaml --change-desc 'Onboard kyverno-policies: ConfigMap default/kyverno-policies' --allow-exists --quiet
stored sveltos-kyverno-policies-base kyverno-policies kyverno-policies/kyverno-policies.yaml
cub changeworkflow create --space sveltos-kyverno-policies-base rollout --filename kyverno-policies/change-workflow.yaml --allow-exists --quiet
stages_are sveltos-kyverno-policies-base rollout staging,prod || echo '{"Stages":[{"Name":"staging","WhereSpace":"Labels.Stage = '\''staging'\''","ReleasePrerequisites":["approval"]},{"Name":"prod","WhereSpace":"Labels.Stage = '\''prod'\''","Prerequisites":["Released"],"ReleasePrerequisites":["approval"]}]}' | cub changeworkflow update --patch --space sveltos-kyverno-policies-base rollout --from-stdin --quiet

step "3/6 One variant per cluster, each holding what its base holds"
cub variant create prod-eu sveltos-ingress-nginx-base --stage prod --space-pattern template:sveltos-ingress-nginx-prod-eu --target sveltos-targets/prod-eu --space-label Role=deployment --space-label Cluster=prod-eu --allow-exists --quiet
holds sveltos-ingress-nginx-prod-eu 1
cub variant create prod-us sveltos-ingress-nginx-base --stage prod --space-pattern template:sveltos-ingress-nginx-prod-us --target sveltos-targets/prod-us --space-label Role=deployment --space-label Cluster=prod-us --allow-exists --quiet
holds sveltos-ingress-nginx-prod-us 1
cub variant create staging-eu sveltos-kyverno-base --stage staging --space-pattern template:sveltos-kyverno-staging-eu --target sveltos-targets/staging-eu --space-label Role=deployment --space-label Cluster=staging-eu --allow-exists --quiet
holds sveltos-kyverno-staging-eu 1
cub variant create prod-eu sveltos-kyverno-base --stage prod --space-pattern template:sveltos-kyverno-prod-eu --target sveltos-targets/prod-eu --space-label Role=deployment --space-label Cluster=prod-eu --allow-exists --quiet
holds sveltos-kyverno-prod-eu 1
cub variant create prod-us sveltos-kyverno-base --stage prod --space-pattern template:sveltos-kyverno-prod-us --target sveltos-targets/prod-us --space-label Role=deployment --space-label Cluster=prod-us --allow-exists --quiet
holds sveltos-kyverno-prod-us 1
cub variant create staging-eu sveltos-kyverno-policies-base --stage staging --space-pattern template:sveltos-kyverno-policies-staging-eu --target sveltos-targets/staging-eu --space-label Role=deployment --space-label Cluster=staging-eu --allow-exists --quiet
holds sveltos-kyverno-policies-staging-eu 1
cub variant create prod-eu sveltos-kyverno-policies-base --stage prod --space-pattern template:sveltos-kyverno-policies-prod-eu --target sveltos-targets/prod-eu --space-label Role=deployment --space-label Cluster=prod-eu --allow-exists --quiet
holds sveltos-kyverno-policies-prod-eu 1
cub variant create prod-us sveltos-kyverno-policies-base --stage prod --space-pattern template:sveltos-kyverno-policies-prod-us --target sveltos-targets/prod-us --space-label Role=deployment --space-label Cluster=prod-us --allow-exists --quiet
holds sveltos-kyverno-policies-prod-us 1

step "4/6 The management cluster's record: one delivery profile per variant"
cub component create sveltos-management --allow-exists --quiet
cub space create sveltos-management --component sveltos-management --allow-exists --quiet
# The record is for the management cluster's Target: since cub v0.11.33 a
# unit takes its Space's release Target, and has none of its own.
cub space update sveltos-management --release-target sveltos-targets/mgmt --quiet
cub unit create --space sveltos-management delivery-ingress-nginx management/ingress-nginx.yaml --change-desc 'The profiles that deliver each ingress-nginx variant'\''s releases to its cluster' --allow-exists --quiet
cub unit update --space sveltos-management delivery-ingress-nginx management/ingress-nginx.yaml --change-desc 'The delivery profiles for every ingress-nginx variant this plan holds' --quiet
cub unit create --space sveltos-management health-ingress-nginx "$(health_file management/ingress-nginx-health.yaml)" --change-desc 'The continuous health check for the ingress-nginx profile'\''s clusters' --allow-exists --quiet
cub unit update --space sveltos-management health-ingress-nginx "$(health_file management/ingress-nginx-health.yaml)" --change-desc 'The continuous health check for the ingress-nginx profile'\''s clusters' --quiet
cub unit create --space sveltos-management delivery-kyverno management/kyverno.yaml --change-desc 'The profiles that deliver each kyverno variant'\''s releases to its cluster' --allow-exists --quiet
cub unit update --space sveltos-management delivery-kyverno management/kyverno.yaml --change-desc 'The delivery profiles for every kyverno variant this plan holds' --quiet
cub unit create --space sveltos-management health-kyverno "$(health_file management/kyverno-health.yaml)" --change-desc 'The continuous health check for the kyverno profile'\''s clusters' --allow-exists --quiet
cub unit update --space sveltos-management health-kyverno "$(health_file management/kyverno-health.yaml)" --change-desc 'The continuous health check for the kyverno profile'\''s clusters' --quiet
cub unit create --space sveltos-management delivery-kyverno-policies management/kyverno-policies.yaml --change-desc 'The profiles that deliver each kyverno-policies variant'\''s releases to its cluster' --allow-exists --quiet
cub unit update --space sveltos-management delivery-kyverno-policies management/kyverno-policies.yaml --change-desc 'The delivery profiles for every kyverno-policies variant this plan holds' --quiet

step "5/6 Release each variant, stage by stage: promote, approve, publish"
if rolled_out sveltos-ingress-nginx-prod-eu sveltos-ingress-nginx-prod-us; then
  echo 'ingress-nginx: every variant in this plan is released'
else
  cub changeorder create --space sveltos-ingress-nginx-base onboard-c3558924 --change-workflow sveltos-ingress-nginx-base/rollout --description 'First release of sveltos-ingress-nginx-prod-eu, sveltos-ingress-nginx-prod-us' --allow-exists --quiet
  waiting= waitfor=
  promote sveltos-ingress-nginx-base/onboard-c3558924 prod
  approve sveltos-ingress-nginx-base/onboard-c3558924 prod
  publish sveltos-ingress-nginx-prod-eu sveltos-ingress-nginx-base/onboard-c3558924 1 prod
  publish sveltos-ingress-nginx-prod-us sveltos-ingress-nginx-base/onboard-c3558924 1 prod
  awaits ingress-nginx sveltos-ingress-nginx-base/onboard-c3558924
fi
if rolled_out sveltos-kyverno-staging-eu sveltos-kyverno-prod-eu sveltos-kyverno-prod-us; then
  echo 'kyverno: every variant in this plan is released'
else
  cub changeorder create --space sveltos-kyverno-base onboard-25e1c3f8 --change-workflow sveltos-kyverno-base/rollout --description 'First release of sveltos-kyverno-staging-eu, sveltos-kyverno-prod-eu, sveltos-kyverno-prod-us' --allow-exists --quiet
  waiting= waitfor=
  promote sveltos-kyverno-base/onboard-25e1c3f8 staging
  approve sveltos-kyverno-base/onboard-25e1c3f8 staging
  publish sveltos-kyverno-staging-eu sveltos-kyverno-base/onboard-25e1c3f8 1 staging
  if [ -z "$waiting" ]; then
    promote sveltos-kyverno-base/onboard-25e1c3f8 prod
    approve sveltos-kyverno-base/onboard-25e1c3f8 prod
    publish sveltos-kyverno-prod-eu sveltos-kyverno-base/onboard-25e1c3f8 1 prod
    publish sveltos-kyverno-prod-us sveltos-kyverno-base/onboard-25e1c3f8 1 prod
  fi
  awaits kyverno sveltos-kyverno-base/onboard-25e1c3f8
fi
if rolled_out sveltos-kyverno-policies-staging-eu sveltos-kyverno-policies-prod-eu sveltos-kyverno-policies-prod-us; then
  echo 'kyverno-policies: every variant in this plan is released'
else
  cub changeorder create --space sveltos-kyverno-policies-base onboard-1b86298b --change-workflow sveltos-kyverno-policies-base/rollout --description 'First release of sveltos-kyverno-policies-staging-eu, sveltos-kyverno-policies-prod-eu, sveltos-kyverno-policies-prod-us' --allow-exists --quiet
  waiting= waitfor=
  promote sveltos-kyverno-policies-base/onboard-1b86298b staging
  approve sveltos-kyverno-policies-base/onboard-1b86298b staging
  publish sveltos-kyverno-policies-staging-eu sveltos-kyverno-policies-base/onboard-1b86298b 1 staging
  if [ -z "$waiting" ]; then
    promote sveltos-kyverno-policies-base/onboard-1b86298b prod
    approve sveltos-kyverno-policies-base/onboard-1b86298b prod
    publish sveltos-kyverno-policies-prod-eu sveltos-kyverno-policies-base/onboard-1b86298b 1 prod
    publish sveltos-kyverno-policies-prod-us sveltos-kyverno-policies-base/onboard-1b86298b 1 prod
  fi
  awaits kyverno-policies sveltos-kyverno-policies-base/onboard-1b86298b
fi

step "6/6 Point Sveltos at ConfigHub (your management cluster)"
# Sveltos reads the gateway as the service account sveltos-delivery, with a token
# of it: the username is the word token, the password the token. It pulls
# only the releases of the Targets that grant the account access. A token
# issued here does not expire, unless your server's policy sets an expiry.
# The Secret records which token it holds (annotation sveltos.confighub.com/token-jti),
# and a re-run keeps it while ConfigHub says it is live: one revoked or
# expired, or of an account made again, is replaced. The token goes from cub
# into the Secret through a variable and a file descriptor, never to disk,
# the command line, or the terminal.
# To rotate it without a gap: ROTATE_TOKEN=1 bash apply.sh puts a new token in
# the Secret and names the old one; once the new one's LAST-USED moves
# (cub serviceaccount token list sveltos-delivery), revoke the old one.
held=$(k get secret -n projectsveltos confighub-sveltos-targets -o go-template='{{ index .data "username" | base64decode }}' 2>/dev/null || true)
jti=$(k get secret -n projectsveltos confighub-sveltos-targets -o go-template='{{ index .metadata.annotations "sveltos.confighub.com/token-jti" }}' 2>/dev/null || true)
case "$jti" in "<no value>") jti= ;; esac
# cub v0.9.0 and later list each token as {UserToken: ...}; earlier ones list
# the token itself. (.UserToken // .) reads both. If ConfigHub cannot be asked,
# the Secret keeps its token rather than gaining another.
live=0
if [ "$held" = token ] && [ -n "$jti" ] && [ -z "${ROTATE_TOKEN:-}" ]; then
  live=$(cub serviceaccount token list sveltos-delivery -o "jq=[.[] | (.UserToken // .) | select(.Jti == \"$jti\" and .RevokedAt == null and (.ExpiresAt == null or .ExpiresAt > (now | todate)))] | length") || live=unknown
fi
if [ "$live" = unknown ]; then
  echo "Could not ask ConfigHub whether the gateway Secret's token $jti is still live; the Secret keeps it. Run this script again to check."
elif [ "$live" != 1 ]; then
  issued=$(cub serviceaccount token create sveltos-delivery --description "Sveltos on ${MGMT_CONTEXT:-the management cluster}, Secret projectsveltos/confighub-sveltos-targets" -o 'jq=((.UserToken // .).Jti // "") + " " + (.Token // "")' | tr -d '"') || issued=
  new_jti=${issued%% *}; token=${issued#* }
  if [ -z "$new_jti" ] || [ -z "$token" ] || [ "$token" = null ] || [ "$token" = "$issued" ]; then echo "could not issue a token for sveltos-delivery: issuing one takes Impersonate on the service account (Manage does not include it)"; exit 1; fi
  # Not kubectl apply, which keeps a copy of what it applies, token and all, in
  # the Secret's last-applied-configuration annotation. create and replace write
  # the Secret alone, and replace drops that copy from a Secret an earlier
  # version applied.
  secret_yaml=$(k create secret generic confighub-sveltos-targets --namespace projectsveltos --type addons.projectsveltos.io/cluster-profile \
      --from-literal=username=token --from-file=password=<(printf '%s' "$token") \
      --dry-run=client -o yaml | k annotate --local -f - sveltos.confighub.com/token-jti="$new_jti" -o yaml) || secret_yaml=
  if k get secret -n projectsveltos confighub-sveltos-targets >/dev/null 2>&1; then write=replace; else write=create; fi
  if [ -z "$secret_yaml" ] || ! printf '%s\n' "$secret_yaml" | k "$write" -f -; then
    cub serviceaccount token revoke sveltos-delivery "$new_jti" --quiet || true
    echo "could not write the gateway Secret; the token issued for it is revoked"; exit 1
  fi
  unset token issued secret_yaml
  # A Secret from before cub sveltos 0.15 held a worker's ID and secret.
  [ -z "$held" ] || [ "$held" = token ] || echo "The gateway Secret held a worker's credential; it now holds a token of sveltos-delivery. With a cub older than v0.11.33, which still has workers, delete the old worker once Sveltos has fetched with the token: cub worker delete --space sveltos-targets server-worker"
  [ -z "$jti" ] || [ "$jti" = "$new_jti" ] || echo "The gateway Secret had token $jti. If it is still live, revoke it once the new token's LAST-USED moves: cub serviceaccount token revoke sveltos-delivery $jti"
fi
# A Secret an earlier apply.sh wrote with kubectl apply keeps a copy of its
# credential in this annotation, even when its token is kept: drop it.
k annotate secret -n projectsveltos confighub-sveltos-targets kubectl.kubernetes.io/last-applied-configuration- >/dev/null 2>&1 || true
deliver ingress-nginx sveltos-ingress-nginx-prod-eu sveltos-ingress-nginx-prod-us
deliver kyverno sveltos-kyverno-staging-eu sveltos-kyverno-prod-eu sveltos-kyverno-prod-us
deliver kyverno-policies sveltos-kyverno-policies-staging-eu sveltos-kyverno-policies-prod-eu sveltos-kyverno-policies-prod-us

echo
echo "Done. Sveltos delivers each variant's release to its cluster within a minute, within seconds on v1.16.0 and later. Watch it with:"
echo "  kubectl get clustersummaries -A"
