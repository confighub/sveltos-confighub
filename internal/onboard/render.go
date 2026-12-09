package onboard

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/confighub/sveltos-confighub/chartrender"
	"gopkg.in/yaml.v3"
)

func count(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func (p *Plan) variantCount() int {
	n := 0
	for _, pr := range p.Profiles {
		n += len(pr.Variants)
	}
	return n
}

// RenderPlan is what `cub sveltos plan` prints. Nextline says what to run next.
func RenderPlan(plan *Plan, next bool) string {
	var out []string
	variants := plan.variantCount()
	clusters := map[string]bool{}
	for _, p := range plan.Profiles {
		for _, v := range p.Variants {
			clusters[v.ClusterKey] = true
		}
	}
	inputs := 0
	width := 12
	for _, p := range plan.Profiles {
		inputs += len(p.Members)
		for _, v := range p.Variants {
			if len(v.Cluster) > width {
				width = len(v.Cluster)
			}
		}
	}
	what := count(len(plan.Profiles), "profile")
	if inputs != len(plan.Profiles) {
		what = fmt.Sprintf("%s made from %s", count(len(plan.Profiles), "component"), count(inputs, "profile"))
	}
	out = append(out,
		fmt.Sprintf("Onboarding plan: %s over %s, one variant per cluster per component (%s).",
			what, count(len(clusters), "cluster"), count(variants, "variant")),
		"Nothing has changed. This is what ConfigHub would hold.")
	for _, p := range plan.Profiles {
		out = append(out, "")
		var how []string
		if p.Selector != "" {
			how = append(how, "selects "+p.Selector)
		}
		if p.ClusterRefs > 0 {
			how = append(how, "names "+count(p.ClusterRefs, "cluster"))
		}
		out = append(out, fmt.Sprintf("%s  (%s)", p.Name, strings.Join(how, "; ")))
		out = append(out, fmt.Sprintf("  base     %s  holds what its charts and policies render to, and delivers to no cluster:", p.BaseSpace))
		uw := 0
		for _, u := range p.Units {
			if len(u.Slug) > uw {
				uw = len(u.Slug)
			}
		}
		for _, u := range p.Units {
			out = append(out, fmt.Sprintf("    unit   %-*s  %s: %s", uw, u.Slug, u.Source, u.Summary()))
		}
		for _, m := range p.Members {
			for _, s := range m.ChartSecrets {
				var shown []string
				for _, o := range s.Objects {
					shown = append(shown, fmt.Sprintf("%s (keys %s)", o.Shown(), strings.Join(secretKeys(o), ", ")))
				}
				from := ""
				if len(p.Members) > 1 {
					from = " for profile " + m.Name
				}
				out = append(out, fmt.Sprintf("  secrets  %s/%s  on the management cluster, not in ConfigHub: what chart %s renders%s, %s", secretNamespace, s.Name, s.Unit, from, strings.Join(shown, "; ")))
			}
		}
		for _, c := range p.Classes {
			differs := "the same as the base"
			if len(c.Departures) > 0 {
				differs = "differs from the base in " + describeDepartures(c.Departures)
			}
			from := ""
			if len(p.Members) > 1 {
				from = "from profile " + c.Member + "; "
			}
			out = append(out, fmt.Sprintf("  class    %-12s %s  %s%s", c.Value, c.Space, from, differs))
		}
		for _, stage := range p.Stages {
			out = append(out, "  stage "+stage)
			for _, v := range p.Variants {
				if v.Stage != stage {
					continue
				}
				out = append(out, fmt.Sprintf("    %-*s variant %s%s  ->  Target %s/%s", width, v.Cluster, v.Space, classNote(v), plan.TargetsSpace, v.Target))
			}
		}
	}
	if m := plan.Management; m != nil {
		n, watched := 0, 0
		for _, b := range m.ByProfile {
			n += len(b.Profiles)
			if len(b.Health) > 0 {
				watched++
			}
		}
		out = append(out, "",
			fmt.Sprintf("Management cluster %s/%s", m.Namespace, m.Cluster),
			fmt.Sprintf("  record   %s  one delivery profile per variant (%d): each sends its variant's releases to its one cluster", m.Space, n))
		if watched > 0 {
			out = append(out, fmt.Sprintf("  health   a ClusterHealthCheck per profile (%d): watches the workloads it delivers on its clusters, after each release too", watched))
		}
		if m.Root != nil {
			out = append(out, fmt.Sprintf("  root     management/root.yaml, applied once: the management cluster takes this record from %s's releases", m.Space))
		}
	}
	if len(plan.Ungoverned) > 0 || len(plan.Skipped) > 0 {
		out = append(out, "", "Not onboarded")
		for _, c := range plan.Ungoverned {
			out = append(out, fmt.Sprintf("  cluster %s: no profile selects it", c.Name))
		}
		for _, s := range plan.Skipped {
			out = append(out, fmt.Sprintf("  profile %s: %s", s.Name, s.Reason))
		}
	}
	spaces := 1
	for _, p := range plan.Profiles {
		spaces += 1 + len(p.Classes) + len(p.Variants)
	}
	if plan.Management != nil {
		spaces++
	}
	var rollouts []string
	for _, p := range plan.Profiles {
		after := ""
		if len(p.Classes) > 0 {
			after = " after its class bases"
		}
		rollouts = append(rollouts, fmt.Sprintf("%s in %s%s", p.Name, count(len(p.Stages), "stage"), after))
	}
	out = append(out, "", "In ConfigHub",
		fmt.Sprintf("  %s in %s, one per cluster, which the service account %s may pull from", count(len(plan.Targets), "Target"), plan.TargetsSpace, deliveryAccount(plan.Prefix)),
		fmt.Sprintf("  %s, each one base, %s%s, 1 management record", count(len(plan.Profiles), "component"), classCount(plan), count(variants, "variant")),
		fmt.Sprintf("  %s and %s, one tying each unit of a class base or a variant to its upstream (check your organization's quotas for both first)", count(spaces, "Space"), count(plan.linkCount(), "Link")),
		fmt.Sprintf("  first rollout: %s; one approval per stage, one release per variant", strings.Join(rollouts, ", ")))
	for _, note := range plan.Notes {
		out = append(out, "", "Note: "+note)
	}
	if plan.Live {
		var live []string
		for _, p := range plan.Profiles {
			for _, m := range p.Members {
				if m.Live {
					live = append(live, m.Name)
				}
			}
		}
		out = append(out, "", fmt.Sprintf("Live on your management cluster: %s. Each delivery profile deploys the same objects to the same cluster. apply also writes handover.sh, which steps each live profile aside without removing anything, so the delivery profiles carry on alone; run it after apply.sh. See \"If your profiles are live\" in docs/user/onboard-your-sveltos-fleet.md.", strings.Join(live, ", ")))
	}
	if len(plan.Problems) > 0 {
		out = append(out, "", "Fix these before apply:")
		for _, p := range plan.Problems {
			out = append(out, "  - "+p)
		}
	} else if next {
		out = append(out, "", "Next: cub sveltos apply <the same input and options> --out <dir>, read <dir>/apply.sh, then run it.")
	}
	return strings.Join(out, "\n") + "\n"
}

func classNote(v Variant) string {
	if v.Class == "" {
		return ""
	}
	return " (class " + v.Class + ")"
}

// linkCount is the Links the plan makes: cub variant create ties each unit of
// a class base or a variant to its upstream's.
func (p *Plan) linkCount() int {
	n := 0
	for _, pr := range p.Profiles {
		n += len(pr.Units) * (len(pr.Classes) + len(pr.Variants))
	}
	return n
}

func classCount(plan *Plan) string {
	n := 0
	for _, p := range plan.Profiles {
		n += len(p.Classes)
	}
	if n == 0 {
		return ""
	}
	return count(n, "class base") + ", "
}

// The workflow's stage names: the class bases first when there are any.
func workflowStages(p Profile) []string {
	if len(p.Classes) == 0 {
		return p.Stages
	}
	return append([]string{basesStage}, p.Stages...)
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./:=@-]+$`)

func q(value string) string {
	if shellSafe.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func line(words ...string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = q(w)
	}
	return strings.Join(quoted, " ")
}

// ApplyScript is the one script apply writes: cub and kubectl steps to read,
// then run, and safe to run again.
func ApplyScript(plan *Plan) string {
	var names []string
	for _, p := range plan.Profiles {
		names = append(names, p.Name)
	}
	L := []string{
		"#!/usr/bin/env bash",
		fmt.Sprintf("# Onboard %s into ConfigHub: one variant per cluster per profile.", strings.Join(names, ", ")),
		"# Written by `cub sveltos apply`. Read it, then run it:",
		"#",
		"#   MGMT_CONTEXT=<kubectl context of your management cluster> bash apply.sh",
		"#",
		"# cub uses its current context; set CUB_CONTEXT to choose another.",
		"# Steps 1 to 4 only create records in ConfigHub: each base holds the objects",
		"# its charts and policies rendered to, in the files beside this script. Step 5",
		"# is the first release: each stage is promoted, approved, released. All of it",
		"# is safe to re-run, which is also how a cluster that joined since gets its",
		"# variants. Step 6 is the one change to your management cluster: a Secret",
		"# holding the gateway credential, and one delivery profile per variant (with",
		"# --management-release, the published management record and the root profile",
		"# that fetches it).",
		"#",
		"# Sveltos fetches each variant's releases from the registry of the ConfigHub",
		"# server this was planned for (another with cub sveltos apply --gateway):",
		"#   " + plan.Gateway.reference("<space>"),
		"#",
		"# PROPOSE_ONLY=1 bash apply.sh approves nothing: a release waits for a",
		"# person to approve it in ConfigHub, and a delivery profile for its release.",
		"set -euo pipefail",
		`cd "$(dirname "$0")"`,
		`k() { kubectl ${MGMT_CONTEXT:+--context "$MGMT_CONTEXT"} "$@"; }`,
		`step() { printf '\n== %s\n' "$*"; }`,
		"# Re-running picks up where ConfigHub says each first release stands: once",
		"# every variant has a published release, there is nothing to release, and a",
		"# variant with nothing new is kept. A cluster that joined since has none, so",
		"# a new change order releases it. (The order's own stage cannot say this: an",
		"# order that carries no change for a freshly cloned variant is resolved",
		"# while that variant still waits for its first release.)",
		"# releases <Space>: how many published releases hold units. A Space given a",
		"# release Target gets a first release with none at once, since ConfigHub",
		"# v0.11.33 (cub variant create --target makes one), and it releases nothing,",
		"# so it is not counted. A release that holds no units has no UnitCount.",
		`releases() { cub release list --space "$1" -o 'jq=[.[] | select(.Release.Published and (.Release.UnitCount // 0) > 0)] | length'; }`,
		`released() { [ "$(releases "$1")" -gt 0 ]; }`,
		`rolled_out() { local s; for s in "$@"; do released "$s" || return 1; done; }`,
		"# A class base takes its departures once, as a fresh clone (an empty",
		"# revision, then the clone), and they touch only their own fields and",
		"# objects. Later revisions are changes made in ConfigHub, which a re-run",
		"# leaves alone.",
		`fresh() { [ "$(cub unit get --space "$1" "$2" -o jq=.Unit.HeadRevisionNum)" -le 2 ] || { echo "$1/$2 already has its departures"; return 1; }; }`,
		"# A base unit holds every object of its file: a document lost on the way",
		"# shows as a different count. (ConfigHub may lay the YAML out its own way,",
		"# so the count is of objects, not bytes.) Later revisions, changes made in",
		"# ConfigHub since, are left alone.",
		"stored() {",
		`  [ "$(cub unit get --space "$1" "$2" -o jq=.Unit.HeadRevisionNum)" -le 2 ] || return 0`,
		`  local have want`,
		`  want=$(grep -c '^kind:' "$3" || true)`,
		`  have=$(cub unit data --space "$1" "$2" | grep -c '^kind:' || true)`,
		`  [ "$have" = "$want" ] || { echo "$1/$2 holds $have objects, but $3 has $want; compare them with: cub unit data --space $1 $2 | diff - $3" >&2; return 1; }`,
		"}",
		"# A variant must hold every unit of its base before it is released: Sveltos",
		"# removes from a cluster whatever a release no longer holds.",
		"holds() {",
		`  local n; n=$(cub unit list --space "$1" -o jq=length)`,
		`  [ "$n" -ge "$2" ] || { echo "$1 holds $n of its $2 units; run this script again" >&2; return 1; }`,
		"}",
		"# A cluster that joins in a stage the workflow does not have yet adds that",
		"# stage. Only the stages are patched, so approval settings made since stay.",
		`stages_are() { [ "$(cub changeworkflow get --space "$1" "$2" -o 'jq=[.ChangeWorkflow.Stages[].Name] | join(",")')" = "$3" ]; }`,
	}
	if plan.Gates.any() {
		L = append(L,
			"# gated <space> <workflow> <expression>: the workflow already has every gate",
			"# the plan adds. When it lacks one, the gate is added beside what is there,",
			"# so a gate or stage setting made in ConfigHub since stays.",
			`gated() { [ "$(cub changeworkflow get --space "$1" "$2" -o "jq=$3")" = true ]; }`)
	}
	if plan.Gates.Policy != "" {
		L = append(L,
			"# policed <space> <filter>: the Space runs the Triggers the policy filter",
			"# selects, such as a Kyverno check. A Space given a filter since keeps it.",
			`policed() { [ -n "$(cub space get "$1" -o 'jq=.Space.TriggerFilterID // empty')" ] || cub space update --patch "$1" --trigger-filter "$2" --where-trigger=- --refresh-triggers --quiet; }`)
	}
	L = append(L,
		"# A promotion takes each unit's change as one diff (--squash). Walked",
		"# revision by revision, it replays the functions a change was made with,",
		"# and a function run at the root then reaches a class's clusters although",
		"# the class base protected the field (measured on kind). Promoting a large",
		"# unit, a chart with its CRDs, can also outlast the request: cub reports no",
		"# response while the server finishes. A promotion is idempotent, so it is",
		"# asked again, and a change order with nothing left to promote has done it.",
		"promote() {",
		"  local out i",
		"  for i in 1 2 3; do",
		`    out=$(cub variant promote --change-order "$1" --target-stage "$2" --squash --quiet 2>&1 >/dev/null) && return 0`,
		`    case "$out" in *"nothing left to promote"*) return 0 ;; esac`,
		`    sleep "${RETRY_SECONDS:-15}"`,
		"  done",
		`  echo "$out" >&2; return 1`,
		"}",
		"# A release ConfigHub refuses for outstanding ValidationErrors may only be",
		"# waiting for a check still running, so it is asked again; one refused",
		"# three times is held by the policy, and the script stops.",
		"publish() {",
		"  local out i reason kind",
		`  holds "$1" "$3" || return 1`,
		"  for i in 1 2 3; do",
		`    out=$(cub release publish "$1" --revision "ChangeOrder:$2" --quiet 2>&1) && return 0`,
		`    case "$out" in`,
		`      *"no changes were made since :latest bundle"*) echo "$1 already released"; return 0 ;;`,
		`      *"requires "*"attestation(s)"*)`,
		`        [ -n "${PROPOSE_ONLY:-}" ] || { echo "$out" >&2; return 1; }`,
		`        reason=${out##*requires }; waitfor=${reason%%:*}; waiting=$4`,
		`        if [ "$waitfor" = approval ]; then echo "$1 waits for approval"; else kind=${reason#*: }; kind=${kind#* }; echo "$1 waits for $waitfor: cub attestation create --space $1 --type ${kind%% *} --change-order $2"; fi`,
		"        return 0 ;;",
		`      *"outstanding ValidationErrors"*) sleep "${RETRY_SECONDS:-15}" ;;`,
		`      *"the tag marks no revision of a unit that has been released"*)`,
		`        order_released "$1" "$2" || { echo "$out" >&2; return 1; }`,
		`        echo "$1 already released; $2 has nothing more for it"; return 0 ;;`,
		`      *"HTTP 422"*) refused_first "$1" "$2" || { echo "$out" >&2; return 1; }; baseline "$1" "$2" "$out"; return $? ;;`,
		`      *) echo "$out" >&2; return 1 ;;`,
		"    esac",
		"  done",
		`  echo "$1 is held by its policy checks, so it is not released: $out" >&2; return 1`,
		"}",
		"# ConfigHub #5794: a change order over variants just cloned from their base",
		"# counts them as released, so a variant's first release cannot go through it;",
		"# the publish is refused (422) and an approval records nothing. Until ConfigHub",
		"# fixes that, a variant that has never been released can get its first",
		"# release at head instead, as the onboarding baseline: what its base holds,",
		"# which the handover compared with what each cluster runs. It skips the",
		"# workflow's release gates for that one release, so it is your call:",
		"# FIRST_RELEASE=baseline bash apply.sh publishes it; otherwise the script",
		"# stops and says so. With PROPOSE_ONLY it is never published by the script.",
		"# refused_first <variant> <base>/<order> is the state #5794 leaves, and only",
		"# that one: the order says Released, and the variant has no release. A cub",
		"# that fails, or any other refusal, such as an approval still to come, is not.",
		"refused_first() {",
		"  local n state",
		`  n=$(releases "$1") || return 1`,
		`  [ "$n" = 0 ] || return 1`,
		`  state=$(cub changeorder get --space "${2%%/*}" "${2#*/}" -o 'jq=.ChangeOrder.State') || return 1`,
		`  [ "$(printf '%s' "$state" | tr -d '"')" = Released ]`,
		"}",
		"# order_released <variant> <base>/<order>: the variant has a release, and the",
		"# order lists it among the Spaces it has released, so it has nothing for it.",
		"# ConfigHub then refuses to publish the order there, as the release would",
		"# leave out the variant's units: after its onboarding baseline, for one.",
		"order_released() {",
		"  local n id ids",
		`  n=$(releases "$1") || return 1`,
		`  case "$n" in ""|0) return 1 ;; esac`,
		`  id=$(cub space get "$1" -o jq=.Space.SpaceID | tr -d '"') || return 1`,
		`  ids=$(cub changeorder get --space "${2%%/*}" "${2#*/}" -o 'jq=(.ChangeOrder.ReleasedSpaceIDs // []) | join(" ")' | tr -d '"') || return 1`,
		`  [ -n "$id" ] && case " $ids " in *" $id "*) true ;; *) false ;; esac`,
		"}",
		"baseline() {",
		`  if [ -n "${PROPOSE_ONLY:-}" ] || [ "${FIRST_RELEASE:-}" != baseline ]; then`,
		`    echo "$1 has never been released, and ConfigHub refuses its first release through $2 (confighub#5794): $3"`,
		`    echo "  Once you have reviewed it, publish its first release at head as the onboarding baseline, then run this script again:"`,
		`    echo "  cub release publish $1 --annotation sveltos.confighub.com/first-release=baseline"`,
		`    [ -n "${PROPOSE_ONLY:-}" ] && return 0`,
		`    echo "  (or run this script with FIRST_RELEASE=baseline, which does it for every such variant)"; return 1`,
		"  fi",
		`  cub release publish "$1" --annotation sveltos.confighub.com/first-release=baseline --quiet || { echo "$3" >&2; return 1; }`,
		`  echo "$1: first release published at head as the onboarding baseline (confighub#5794)"`,
		"}",
		"# PROPOSE_ONLY=1 approves nothing. Each stage is promoted, and a release",
		"# waits in ConfigHub until a person approves it; run the script again to",
		"# publish what was approved. A stage with nothing new for its variants needs",
		"# no approval, so a joining cluster waits in its own stage only.",
		"# cub sveltos watch runs the script this way when a cluster joins.",
		`approve() { [ -n "${PROPOSE_ONLY:-}" ] || cub variant approve --change-order "$1" --stage "$2" --quiet; }`,
		`awaits() { [ -z "$waiting" ] || [ "$waitfor" != approval ] || echo "$1 waits for approval in stage $waiting: cub variant approve --change-order $2 --stage $waiting"; }`,
		"# deliver <profile> <variant Spaces>: apply the profile's delivery profiles.",
		"# With PROPOSE_ONLY, only those whose variant has a release; the others",
		"# follow on the run after their release is approved.",
		"deliver() {",
		`  local p=$1 file=management/$1.yaml health s; shift`,
		`  health=$(health_file "management/$p-health.yaml")`,
		`  if [ -z "${PROPOSE_ONLY:-}" ]; then`,
		`    k apply -f "$file"`,
		"  else",
		`    for s in "$@"; do`,
		`      if released "$s"; then`,
		fmt.Sprintf(`        k apply -f "$file" -l "%s=$s"`, VariantLabel),
		"      else",
		`        echo "$s has no release yet, so its delivery profile waits"`,
		"      fi",
		"    done",
		"  fi",
		`  for s in "$@"; do redeploy "$s"; done`,
		"  watch_health \"$health\"",
		"}",
		"# redeploy <variant Space>: mark the variant's delivery profile with its",
		"# newest published release. Sveltos v1.16.0 and later then fetch it within",
		"# seconds (11 on kind, in a test) rather than at the next fetch, within a",
		"# minute. The mark changes only when a release is published; an older",
		"# Sveltos ignores it. It only speeds delivery up, so when it cannot be set",
		"# the script says so and goes on.",
		"redeploy() {",
		`  local n`,
		`  n=$(cub release list --space "$1" -o 'jq=[.[] | select(.Release.Published) | .Release.ReleaseNum] | max // 0') ||`,
		`    { echo "$1: could not read its newest release, so its delivery profile is not marked and Sveltos fetches it within a minute" >&2; return 0; }`,
		`  case "$n" in`,
		`    0) return 0 ;;`,
		`    ''|*[!0-9]*) echo "$1: its newest release read as '$n', so its delivery profile is not marked and Sveltos fetches it within a minute" >&2; return 0 ;;`,
		`  esac`,
		fmt.Sprintf(`  k annotate clusterprofile -l "%s=$1" profile.projectsveltos.io/redeploy="release-$n" --overwrite >/dev/null ||`, VariantLabel),
		`    echo "$1: its delivery profile could not be marked, so Sveltos fetches release $n within a minute" >&2`,
		"}",
		"# watch_health <file>: the profile's continuous health check, which Sveltos",
		"# runs on its clusters all the time. A management cluster without Sveltos's",
		"# health checks installed goes on without it.",
		"watch_health() {",
		`  [ -f "$1" ] || return 0`,
		`  k apply -f "$1" || echo "Sveltos's ClusterHealthCheck is not installed here, so health is checked only when Sveltos deploys"`,
		"}",
		healthFileHelper,
		recordHelpers,
		"",
		`step "0/6 Check before changing anything"`,
		`cub space list --quiet >/dev/null || { echo "cub is not logged in: run cub auth login"; exit 1; }`,
		"# Sveltos pulls with a service account's token, which cub "+MinimumCub+" and later",
		"# issue. The help text is read into a variable first: a pipe into grep -q",
		"# would end cub early, which pipefail reports as a failure.",
		`case "$(cub serviceaccount token create --help 2>&1)" in *--expires-in*) ;; *) old_cub=1 ;; esac`,
		fmt.Sprintf(`[ -z "${old_cub:-}" ] || { echo "cub is older than %s, which this script needs for service accounts: run cub upgrade"; exit 1; }`, MinimumCub),
		`image=$(k get deployment addon-controller -n projectsveltos -o jsonpath='{.spec.template.spec.containers[0].image}')`,
		`version=${image##*:}`,
		fmt.Sprintf(`if [ "$(printf '%%s\n' %s "$version" | sort -V | head -1)" != %s ]; then`, MinimumSveltos, MinimumSveltos),
		fmt.Sprintf(`  echo "the management cluster runs addon-controller $version; ConfigHub's gateway serves gzipped layers, which Sveltos reads from %s"; exit 1`, MinimumSveltos),
		"fi",
		fmt.Sprintf(`if [ "$(printf '%%s\n' %s "$version" | sort -V | head -1)" != %s ]; then`, AdvisedSveltos, AdvisedSveltos),
		fmt.Sprintf(`  echo "note: addon-controller $version is older than %s, which stops a namespaced Profile reading other namespaces (GHSA-p45x-hwmp-fvrj); upgrade Sveltos when you can"`, AdvisedSveltos),
		"fi",
		"",
		fmt.Sprintf(`step "1/6 One named Target per cluster, in %s"`, plan.TargetsSpace),
		line("cub", "space", "create", plan.TargetsSpace, "--allow-exists", "--quiet"),
		"# The service account Sveltos pulls with. It has no role in the organization,",
		"# and holds View and ViewChildren on each Target, to find it and pull its",
		"# Releases; it can write nothing.",
		line("cub", "serviceaccount", "create", deliveryAccount(plan.Prefix), "--allow-exists", "--quiet"),
		"# --allow-exists leaves a Target that already exists as it is, so the grant",
		"# is made with update, which adds it to a Target from an earlier run too.",
		fmt.Sprintf(`grant=(--permission "View:serviceaccount:%[1]s" --permission "ViewChildren:serviceaccount:%[1]s")`, deliveryAccount(plan.Prefix)),
	)
	for _, t := range plan.Targets {
		L = append(L,
			line("cub", "target", "create", t.Target, "--space", plan.TargetsSpace, "--allow-exists", "--quiet"),
			line("cub", "target", "update", t.Target, "--space", plan.TargetsSpace, "--quiet")+` "${grant[@]}"`)
	}
	L = append(L,
		"# Each cluster's facts (Kubernetes version, CRDs, storage and ingress classes)",
		"# on its Target, read through the kubeconfig Sveltos reaches it with. A cluster",
		"# only the management cluster reaches needs CLUSTER_KUBECONFIGS=<dir> holding",
		"# <cluster>.kubeconfig; without it, onboarding goes on and says so.",
		fmt.Sprintf(`cub sveltos facts ${MGMT_CONTEXT:+--kube-context "$MGMT_CONTEXT"} --targets %s ${CLUSTER_KUBECONFIGS:+--kubeconfigs "$CLUSTER_KUBECONFIGS"} || echo "Some clusters' facts were not collected; run cub sveltos facts again once they can be reached"`, plan.TargetsSpace))
	L = append(L, "", `step "2/6 One component per profile: a base holding what its charts and policies render to, and a rollout workflow"`)
	for _, p := range plan.Profiles {
		L = append(L,
			line("cub", "component", "create", p.Component, "--allow-exists", "--quiet"),
			line("cub", "space", "create", p.BaseSpace, "--component", p.Component, "--label", "Component="+p.Component, "--label", "Role=base", "--allow-exists", "--quiet"))
		for _, u := range p.Units {
			if u.Chart != nil {
				L = append(L, "# "+u.Slug+" is rendered with: "+renderCommand(p, u))
			}
			L = append(L,
				line("cub", "unit", "create", "--space", p.BaseSpace, u.Slug, p.Name+"/"+u.Slug+".yaml", "--change-desc", fmt.Sprintf("Onboard %s: %s", p.Name, u.Source), "--allow-exists", "--quiet"),
				line("stored", p.BaseSpace, u.Slug, p.Name+"/"+u.Slug+".yaml"))
		}
		if plan.Gates.Policy != "" {
			L = append(L, line("policed", p.BaseSpace, plan.Gates.Policy))
		}
		L = append(L,
			line("cub", "changeworkflow", "create", "--space", p.BaseSpace, workflowSlug, "--filename", p.Name+"/change-workflow.yaml", "--allow-exists", "--quiet"),
			fmt.Sprintf("stages_are %s %s %s || %s | %s", p.BaseSpace, workflowSlug, strings.Join(workflowStages(p), ","),
				line("echo", stagesJSON(p.Stages, len(p.Classes) > 0, plan.Gates)), line("cub", "changeworkflow", "update", "--patch", "--space", p.BaseSpace, workflowSlug, "--from-stdin", "--quiet")))
		if plan.Gates.any() {
			has, merged := gatesJQ(p.Stages, len(p.Classes) > 0, plan.Gates)
			L = append(L, fmt.Sprintf("gated %s %s %s || %s | %s", p.BaseSpace, workflowSlug, q(has),
				line("cub", "changeworkflow", "get", "--space", p.BaseSpace, workflowSlug, "-o", "jq="+merged),
				line("cub", "changeworkflow", "update", "--patch", "--space", p.BaseSpace, workflowSlug, "--from-stdin", "--quiet")))
		}
	}
	L = append(L, "", `step "3/6 One variant per cluster, each holding what its base holds"`)
	for _, p := range plan.Profiles {
		for _, c := range p.Classes {
			L = append(L,
				line("cub", "variant", "create", "class-"+Slug(c.Value), p.BaseSpace, "--stage", basesStage, "--space-pattern", "template:"+c.Space, "--allow-exists", "--quiet"),
				line("holds", c.Space, fmt.Sprint(len(p.Units))))
			for _, u := range p.Units {
				var ds []Departure
				for _, d := range c.Departures {
					if d.Unit == u.Slug {
						ds = append(ds, d)
					}
				}
				if len(ds) == 0 {
					continue
				}
				L = append(L, "if "+line("fresh", c.Space, u.Slug)+"; then")
				// cub prints the mutations these make even with --quiet; a
				// failure still reaches stderr.
				for _, cmd := range departureCommands(c.Space, u.Slug, fmt.Sprintf("Class %s departs from the base", c.Value), ds) {
					L = append(L, "  "+line(cmd...)+" >/dev/null")
				}
				L = append(L, "fi")
			}
			if plan.Gates.Policy != "" {
				L = append(L, line("policed", c.Space, plan.Gates.Policy))
			}
		}
		for _, v := range p.Variants {
			L = append(L,
				line("cub", "variant", "create", v.Cluster, v.Upstream, "--stage", v.Stage, "--space-pattern", "template:"+v.Space, "--target", plan.TargetsSpace+"/"+v.Target, "--space-label", "Role=deployment", "--space-label", "Cluster="+v.Cluster, "--allow-exists", "--quiet"),
				line("holds", v.Space, fmt.Sprint(len(p.Units))))
			if plan.Gates.Policy != "" {
				L = append(L, line("policed", v.Space, plan.Gates.Policy))
			}
		}
	}
	if m := plan.Management; m != nil {
		L = append(L, "", `step "4/6 The management cluster's record: one delivery profile per variant"`,
			line("cub", "component", "create", m.Component, "--allow-exists", "--quiet"),
			line("cub", "space", "create", m.Space, "--component", m.Component, "--allow-exists", "--quiet"),
			"# The record is for the management cluster's Target: since cub v0.11.33 a",
			"# unit takes its Space's release Target, and has none of its own.",
			line("cub", "space", "update", m.Space, "--release-target", plan.TargetsSpace+"/"+m.Target, "--quiet"))
		if m.Root != nil {
			L = append(L,
				"# The management record is delivered from ConfigHub: its Space releases to",
				"# the management cluster's Target, and each profile's delivery profiles join",
				"# it once every variant they deliver has a release (step 6).",
				"MANAGEMENT="+q(m.Space))
		}
		for _, b := range m.ByProfile {
			if m.Root != nil {
				continue // record() makes each profile's units once its variants have releases
			}
			L = append(L,
				line("cub", "unit", "create", "--space", m.Space, b.Unit, "management/"+b.Profile+".yaml", "--change-desc", fmt.Sprintf("The profiles that deliver each %s variant's releases to its cluster", b.Profile), "--allow-exists", "--quiet"))
			if m.Root == nil {
				L = append(L, line("cub", "unit", "update", "--space", m.Space, b.Unit, "management/"+b.Profile+".yaml", "--change-desc", fmt.Sprintf("The delivery profiles for every %s variant this plan holds", b.Profile), "--quiet"))
			}
			if len(b.Health) > 0 {
				unit := healthUnit(b.Profile)
				why := fmt.Sprintf("The continuous health check for the %s profile's clusters", b.Profile)
				L = append(L, line("cub", "unit", "create", "--space", m.Space, unit)+" "+healthArg(b.Profile)+" "+line("--change-desc", why, "--allow-exists", "--quiet"))
				if m.Root == nil {
					L = append(L, line("cub", "unit", "update", "--space", m.Space, unit)+" "+healthArg(b.Profile)+" "+line("--change-desc", why, "--quiet"))
				}
			}
		}
	}
	L = append(L, "", `step "5/6 Release each variant, stage by stage: promote, approve, publish"`)
	for _, p := range plan.Profiles {
		order := p.BaseSpace + "/" + p.ReleaseOrder
		var spaces []string
		for _, v := range p.Variants {
			spaces = append(spaces, v.Space)
		}
		description := p.Description
		if description == "" {
			description = "First release of " + strings.Join(spaces, ", ")
		}
		L = append(L,
			"if "+line(append([]string{"rolled_out"}, spaces...)...)+"; then",
			"  echo "+q(p.Name+": every variant in this plan is released"),
			"else",
			"  "+line("cub", "changeorder", "create", "--space", p.BaseSpace, p.ReleaseOrder, "--change-workflow", p.BaseSpace+"/"+workflowSlug, "--description", description, "--allow-exists", "--quiet"),
			"  waiting= waitfor=")
		if len(p.Classes) > 0 {
			L = append(L, "  "+line("promote", order, basesStage))
		}
		// Each stage after the first waits for the stage ahead to release, so
		// once a release waits for approval, the stages after it wait too.
		for i, stage := range p.Stages {
			indent := "  "
			if i > 0 {
				L = append(L, `  if [ -z "$waiting" ]; then`)
				indent = "    "
			}
			L = append(L,
				indent+line("promote", order, stage),
				indent+line("approve", order, stage))
			for _, v := range p.Variants {
				if v.Stage == stage {
					L = append(L, indent+line("publish", v.Space, order, fmt.Sprint(len(p.Units)), stage))
				}
			}
			if i > 0 {
				L = append(L, "  fi")
			}
		}
		L = append(L, "  "+line("awaits", p.Name, order), "fi")
	}
	if plan.Management != nil {
		account, secret := deliveryAccount(plan.Prefix), gatewaySecretName(plan.TargetsSpace)
		L = append(L, "", `step "6/6 Point Sveltos at ConfigHub (your management cluster)"`,
			"# Sveltos reads the gateway as the service account "+account+", with a token",
			"# of it: the username is the word token, the password the token. It pulls",
			"# only the releases of the Targets that grant the account access. A token",
			"# issued here does not expire, unless your server's policy sets an expiry.",
			"# The Secret records which token it holds (annotation "+tokenJTIAnnotation+"),",
			"# and a re-run keeps it while ConfigHub says it is live: one revoked or",
			"# expired, or of an account made again, is replaced. The token goes from cub",
			"# into the Secret through a variable and a file descriptor, never to disk,",
			"# the command line, or the terminal.",
			"# To rotate it without a gap: ROTATE_TOKEN=1 bash apply.sh puts a new token in",
			"# the Secret and names the old one; once the new one's LAST-USED moves",
			"# (cub serviceaccount token list "+account+"), revoke the old one.",
			fmt.Sprintf(`held=$(k get secret -n %s %s -o go-template='{{ index .data "username" | base64decode }}' 2>/dev/null || true)`, secretNamespace, secret),
			fmt.Sprintf(`jti=$(k get secret -n %s %s -o go-template='{{ index .metadata.annotations "%s" }}' 2>/dev/null || true)`, secretNamespace, secret, tokenJTIAnnotation),
			`case "$jti" in "<no value>") jti= ;; esac`,
			"# cub v0.9.0 and later list each token as {UserToken: ...}; earlier ones list",
			"# the token itself. (.UserToken // .) reads both. If ConfigHub cannot be asked,",
			"# the Secret keeps its token rather than gaining another.",
			"live=0",
			`if [ "$held" = token ] && [ -n "$jti" ] && [ -z "${ROTATE_TOKEN:-}" ]; then`,
			fmt.Sprintf(`  live=$(cub serviceaccount token list %s -o "jq=%s") || live=unknown`, account, liveTokenJQ),
			"fi",
			`if [ "$live" = unknown ]; then`,
			`  echo "Could not ask ConfigHub whether the gateway Secret's token $jti is still live; the Secret keeps it. Run this script again to check."`,
			`elif [ "$live" != 1 ]; then`,
			fmt.Sprintf(`  issued=$(cub serviceaccount token create %s --description "Sveltos on ${MGMT_CONTEXT:-the management cluster}, Secret %s/%s" -o 'jq=((.UserToken // .).Jti // "") + " " + (.Token // "")' | tr -d '"') || issued=`, account, secretNamespace, secret),
			`  new_jti=${issued%% *}; token=${issued#* }`,
			fmt.Sprintf(`  if [ -z "$new_jti" ] || [ -z "$token" ] || [ "$token" = null ] || [ "$token" = "$issued" ]; then echo "could not issue a token for %s: issuing one takes Impersonate on the service account (Manage does not include it)"; exit 1; fi`, account),
			"  # Not kubectl apply, which keeps a copy of what it applies, token and all, in",
			"  # the Secret's last-applied-configuration annotation. create and replace write",
			"  # the Secret alone, and replace drops that copy from a Secret an earlier",
			"  # version applied.",
			fmt.Sprintf(`  secret_yaml=$(k create secret generic %s --namespace %s --type %s \`, secret, secretNamespace, secretType),
			`      --from-literal=username=token --from-file=password=<(printf '%s' "$token") \`,
			fmt.Sprintf(`      --dry-run=client -o yaml | k annotate --local -f - %s="$new_jti" -o yaml) || secret_yaml=`, tokenJTIAnnotation),
			fmt.Sprintf(`  if k get secret -n %s %s >/dev/null 2>&1; then write=replace; else write=create; fi`, secretNamespace, secret),
			`  if [ -z "$secret_yaml" ] || ! printf '%s\n' "$secret_yaml" | k "$write" -f -; then`,
			fmt.Sprintf(`    cub serviceaccount token revoke %s "$new_jti" --quiet || true`, account),
			`    echo "could not write the gateway Secret; the token issued for it is revoked"; exit 1`,
			"  fi",
			"  unset token issued secret_yaml",
			"  # A Secret from before cub sveltos 0.15 held a worker's ID and secret.",
			fmt.Sprintf(`  [ -z "$held" ] || [ "$held" = token ] || echo "The gateway Secret held a worker's credential; it now holds a token of %s. With a cub older than v0.11.33, which still has workers, delete the old worker once Sveltos has fetched with the token: cub worker delete --space %s %s"`, account, plan.TargetsSpace, oldWorkerSlug),
			fmt.Sprintf(`  [ -z "$jti" ] || [ "$jti" = "$new_jti" ] || echo "The gateway Secret had token $jti. If it is still live, revoke it once the new token's LAST-USED moves: cub serviceaccount token revoke %s $jti"`, account),
			"fi",
			"# A Secret an earlier apply.sh wrote with kubectl apply keeps a copy of its",
			"# credential in this annotation, even when its token is kept: drop it.",
			fmt.Sprintf(`k annotate secret -n %s %s kubectl.kubernetes.io/last-applied-configuration- >/dev/null 2>&1 || true`, secretNamespace, secret))
		first := true
		for _, p := range plan.Profiles {
			if !p.hasChartSecrets() {
				continue
			}
			if first {
				L = append(L,
					"# The Secrets the charts render, which ConfigHub does not hold: each delivery",
					"# profile reads its chart's from a Secret here, written from the chart's",
					"# values in secrets/. A server-side apply keeps no copy of them in an",
					"# annotation, as kubectl apply would. A change to one reaches every cluster",
					"# its profile delivers to at once, not stage by stage.")
				first = false
			}
			L = append(L, applyChartSecrets(p))
		}
		var live []string
		for _, p := range plan.Profiles {
			if p.Live {
				live = append(live, p.Name)
				continue
			}
			words := []string{"deliver", p.Name}
			if root := plan.Management.Root != nil; root {
				words = []string{"record", p.Name, "delivery-" + Slug(p.Name), "-"}
				for _, b := range plan.Management.ByProfile {
					if b.Profile == p.Name && len(b.Health) > 0 {
						words[3] = healthUnit(p.Name)
					}
				}
			}
			for _, v := range p.Variants {
				words = append(words, v.Space)
			}
			L = append(L, line(words...))
		}
		if plan.Management.Root != nil {
			L = append(L, "publish_record")
		}
		L = append(L, "", "echo", `echo "Done. Sveltos delivers each variant's release to its cluster within a minute, within seconds on v1.16.0 and later. Watch it with:"`, `echo "  kubectl get clustersummaries -A"`)
		if len(live) > 0 {
			L = append(L, "echo "+q(fmt.Sprintf("The delivery profiles of %s wait for handover.sh, which steps your live profiles aside first, so no object has two profiles managing it.", strings.Join(live, ", "))))
		}
	}
	L = withRecordHelpers(L, plan.Management != nil && plan.Management.Root != nil)
	return strings.Join(L, "\n") + "\n"
}

// HandoverScript hands each live profile's add-ons to the delivery profiles.
// Measured on kind with Sveltos v1.15.0: set to LeavePolicies and then deleted,
// a live profile leaves everything in place, and a delivery profile applied
// after it adopts what is there. Applied while the live profile still ran, a
// delivery profile found policyRefs objects in conflict, and a live profile
// with drift detection took its first write as drift and ran one more helm
// upgrade, hooks and all; so the live profiles leave first.
func HandoverScript(plan *Plan) string {
	var live []Profile
	var names []string
	for _, p := range plan.Profiles {
		if p.Live {
			live = append(live, p)
			for _, m := range p.Members {
				if m.Live {
					names = append(names, m.Name)
				}
			}
		}
	}
	L := []string{
		"#!/usr/bin/env bash",
		fmt.Sprintf("# Hand %s to the delivery profiles ConfigHub releases to,", strings.Join(names, ", ")),
		"# without reinstalling anything. Run it after apply.sh:",
		"#",
		"#   MGMT_CONTEXT=<kubectl context of your management cluster> bash handover.sh",
		"#",
		"# It sets each live profile to LeavePolicies, so deleting it leaves what it",
		"# deployed in place, and deletes it; a profile another depends on goes after",
		"# the one that depends on it. Then it applies the delivery profiles, which",
		"# adopt what is there. So no object ever has two profiles managing it.",
		"# Skipping LeavePolicies would uninstall the add-ons first.",
		"#",
		"# Before it changes anything, it checks that each live profile, and each",
		"# ConfigMap of policies, is still what was exported and planned, and still",
		"# reaches the clusters planned. If one has changed, what ConfigHub holds",
		"# may not be what runs, and the delivery profiles would change the",
		"# clusters to match it; so it stops, and asks for a fresh export.",
		"#",
		"# Before it changes a live profile, or anything that profile reads, it",
		"# saves it in handover-state/, and it logs each step in",
		"# handover-state/handover.log. rollback.sh hands back from that copy.",
		"set -euo pipefail",
		`cd "$(dirname "$0")"`,
		`k() { kubectl ${MGMT_CONTEXT:+--context "$MGMT_CONTEXT"} "$@"; }`,
		`fail() { echo "handover.sh: $*" >&2; exit 1; }`,
		foundHelper,
		`watch_health() { [ -f "$1" ] || return 0; k apply -f "$1" || echo "Sveltos's ClusterHealthCheck is not installed here, so health is checked only when Sveltos deploys"; }`,
		healthFileHelper,
		`again="export again, then plan and apply again"`,
		"# unchanged <profile> <uid> <generation>: the profile is as exported, or gone.",
		"# A run of this script that stopped after setting LeavePolicies leaves it",
		"# one generation on.",
		`unchanged() {`,
		`  local now uid gen leave`,
		`  found clusterprofile "$1" || return 0`,
		`  now=$(k get clusterprofile "$1" -o jsonpath='{.metadata.uid} {.metadata.generation} {.spec.stopMatchingBehavior}') || fail "could not read $1"`,
		`  read -r uid gen leave <<<"$now"`,
		`  [ "$uid" = "$2" ] || fail "$1 is not the profile you exported: it was deleted and made again; $again"`,
		`  [ "$gen" = "$3" ] && return 0`,
		`  [ "$gen" = "$(($3 + 1))" ] && [ "$leave" = LeavePolicies ] && return 0`,
		`  fail "$1 has changed since you exported it (generation $3, now $gen), so ConfigHub may not hold what it deploys; $again"`,
		`}`,
		"# reaches <profile> <clusters>: the profile reaches exactly the clusters planned, or is gone.",
		`reaches() {`,
		`  local now`,
		`  found clusterprofile "$1" || return 0`,
		`  now=$(k get clusterprofile "$1" -o jsonpath='{range .status.matchingClusters[*]}{.kind}/{.namespace}/{.name}{"\n"}{end}') || fail "could not read $1"`,
		`  now=$(sort <<<"$now" | sed '/^$/d' | paste -sd' ' -)`,
		`  [ "$now" = "$2" ] || fail "$1 reaches ${now:-no cluster} now, not the clusters planned ($2); $again"`,
		`}`,
		"# policies <namespace> <name> <resourceVersion>: the ConfigMap is as exported.",
		`policies() {`,
		`  local now`,
		`  found configmap -n "$1" "$2" || fail "ConfigMap $1/$2 is gone; $again"`,
		`  now=$(k get configmap -n "$1" "$2" -o jsonpath='{.metadata.resourceVersion}') || fail "could not read ConfigMap $1/$2"`,
		`  [ "$now" = "$3" ] || fail "ConfigMap $1/$2 has changed since you exported it, so ConfigHub holds other policies than the clusters run; $again"`,
		`}`,
		"# compare <cluster> <release> <space> <unit>: what ConfigHub released for the",
		"# variant is what Helm installed on its cluster. cub sveltos reads Helm's record",
		"# there through the cluster's kubeconfig Secret, as Sveltos reaches it, and",
		"# dry-run applies each released object there, naming who set any field the",
		"# handover would change since Helm installed it.",
		"# CLUSTER_KUBECONFIGS, if set, is a directory of <cluster>.kubeconfig files for",
		"# clusters Sveltos reaches at an address only the management cluster can.",
		"# A fifth argument names the management cluster's Secret holding the Secrets",
		"# the chart renders, which ConfigHub does not hold; their values are compared",
		"# and never shown.",
		`compare() { ${SVELTOS:-cub sveltos} compare ${MGMT_CONTEXT:+--kube-context "$MGMT_CONTEXT"} ${CLUSTER_KUBECONFIGS:+--kubeconfig-dir "$CLUSTER_KUBECONFIGS"} --cluster "$1" --release "$2" --space "$3" --unit "$4" ${5:+--chart-secrets "$5"} --fields || differs=1; }`,
		`differs=`,
		"# released <variant Space>: the variant has a published release that holds",
		"# units, for its delivery profile to deliver. Without one, the live profile",
		"# would step aside for a delivery profile that delivers nothing, so",
		"# ACCEPT_DIFFERENCES does not pass over this. A Space given a release Target",
		"# gets a first release with no units at once, since ConfigHub v0.11.33; a",
		"# release that holds none has no UnitCount.",
		`released() {`,
		`  local n`,
		`  n=$(cub release list --space "$1" -o 'jq=[.[] | select(.Release.Published and (.Release.UnitCount // 0) > 0)] | length') || fail "could not read $1's releases, so nothing is handed over"`,
		`  case "$n" in`,
		`    ''|*[!0-9]*) fail "could not count $1's releases (cub said '$n'), so nothing is handed over" ;;`,
		`    0) fail "$1 has no release that holds its units, so its delivery profile would deliver nothing: run apply.sh first" ;;`,
		`  esac`,
		`}`,
		fmt.Sprintf(`found secret -n %s %s || fail "the gateway Secret is missing: run apply.sh first"`, secretNamespace, gatewaySecretName(plan.TargetsSpace)),
	}
	L = append(L, "", "echo "+q("== what was planned is what is live"))
	for _, p := range live {
		for _, m := range p.Members {
			if !m.Live {
				continue
			}
			if m.ManagedBy != "" {
				L = append(L, fmt.Sprintf("! found clusterprofile %s || fail %s", m.Name, q(fmt.Sprintf("%s is applied by %s, which would apply it again once deleted: set stopMatchingBehavior: LeavePolicies on it there, let that apply, then remove it there, and run handover.sh again", m.Name, m.ManagedBy))))
			}
			if m.UID != "" && m.Generation != "" {
				L = append(L, line("unchanged", m.Name, m.UID, m.Generation))
			}
			var keys []string
			for _, v := range p.Variants {
				if v.Member == m.Name {
					keys = append(keys, v.ClusterRef.Kind+"/"+v.ClusterRef.Namespace+"/"+v.ClusterRef.Name)
				}
			}
			sort.Strings(keys)
			L = append(L, line("reaches", m.Name, strings.Join(keys, " ")))
		}
		for _, d := range p.PolicyMaps {
			meta := obj(d.Value["metadata"])
			if rv := str(meta["resourceVersion"]); rv != "" {
				L = append(L, line("policies", str(meta["namespace"]), str(meta["name"]), rv))
			}
		}
	}
	var releasedLines []string
	seen := map[string]bool{}
	for _, p := range live {
		for _, m := range p.Members {
			if !m.Live {
				continue
			}
			for _, v := range p.Variants {
				if v.Member == m.Name && !seen[v.Space] {
					seen[v.Space] = true
					releasedLines = append(releasedLines, line("released", v.Space))
				}
			}
		}
	}
	if len(releasedLines) > 0 {
		L = append(L, "", "echo "+q("== each variant has a release for its delivery profile to deliver"))
		L = append(L, releasedLines...)
	}
	var compares []string
	for _, p := range live {
		for _, m := range p.Members {
			if !m.Live {
				continue
			}
			first := true
			for _, v := range p.Variants {
				if v.Member != m.Name {
					continue
				}
				for _, u := range p.Units {
					if u.Chart == nil {
						continue
					}
					if patches := mapGet(mapGet(m.Source, "spec"), "patches"); first && patches != nil && len(patches.Content) > 0 {
						compares = append(compares, "# "+m.Name+" has patches, which Sveltos applied to what Helm installed and applies to what ConfigHub releases; a difference in a patched field is theirs.")
					}
					first = false
					ref := v.ClusterRef
					args := []string{"compare", ref.Kind + "/" + ref.Namespace + "/" + ref.Name, u.Chart.Namespace + "/" + u.Chart.Release, v.Space, u.Slug}
					for _, s := range m.ChartSecrets {
						if s.Unit == u.Slug {
							args = append(args, secretNamespace+"/"+s.Name)
						}
					}
					compares = append(compares, line(args...))
				}
			}
		}
	}
	if len(compares) > 0 {
		L = append(L, "", "echo "+q("== what ConfigHub releases is what Helm installed"))
		L = append(L, compares...)
		L = append(L, `[ -z "$differs" ] || [ "${ACCEPT_DIFFERENCES:-}" = yes ] || fail "what ConfigHub releases is not shown to be what Helm installed, or someone has set fields on the cluster since, as above, so the handover could change those clusters. Find out why first: a chart that branches on the cluster's Kubernetes version or APIs, or reads it with lookup, renders differently; a field set by hand, an operator or an autoscaler is put back by the delivery profile. To hand over anyway, and let the delivery profiles make any such changes: ACCEPT_DIFFERENCES=yes bash handover.sh"`)
	}
	L = append(append(L, ""), stateHelpers...)
	for _, p := range live {
		for _, d := range p.PolicyMaps {
			meta := obj(d.Value["metadata"])
			L = append(L, line("save", "configmap", str(meta["name"]), str(meta["namespace"])))
		}
	}
	var order []string
	byName := map[string]Member{}
	deps := map[string][]string{}
	for _, p := range live {
		for _, m := range p.Members {
			if m.Live {
				order = append(order, m.Name)
				byName[m.Name] = m
				deps[m.Name] = dependsOnOf(m.Source)
			}
		}
	}
	// A live profile another live profile depends on cannot leave first:
	// Sveltos holds its deletion, Blocked, until the dependent is gone. So each
	// dependent is handed over before what it depends on.
	for _, name := range dependentsFirst(order, deps) {
		m := byName[name]
		L = append(L, "",
			"echo "+q("== "+m.Name),
			fmt.Sprintf("if ! found clusterprofile %s; then", m.Name),
			"  echo "+q(m.Name+" is already gone"),
			"else",
			"  "+line("save_profile", m.Name),
			fmt.Sprintf(`  log "%s: stopMatchingBehavior $(k get clusterprofile %s -o jsonpath='{.spec.stopMatchingBehavior}'), set to LeavePolicies"`, m.Name, m.Name),
			fmt.Sprintf(`  k patch clusterprofile %s --type merge -p '{"spec":{"stopMatchingBehavior":"LeavePolicies"}}'`, m.Name),
			"  "+line("left", m.Name),
			fmt.Sprintf("  k delete clusterprofile %s --wait=true --timeout=5m", m.Name),
			fmt.Sprintf(`  log "%s: deleted, leaving everything it deployed in place"`, m.Name),
			"fi")
	}
	L = append(L, "", "echo "+q("== the delivery profiles"))
	for _, p := range live {
		if p.hasChartSecrets() {
			L = append(L, applyChartSecrets(p), "log "+q("applied the Secrets its charts render, from "+chartSecretsFile(p)))
		}
		L = append(L, line("k", "apply", "-f", "management/"+p.Name+".yaml"), "log "+q("applied the delivery profiles in management/"+p.Name+".yaml"))
		if m := plan.Management; m != nil {
			for _, b := range m.ByProfile {
				if b.Profile == p.Name && len(b.Health) > 0 {
					L = append(L, "watch_health "+healthArg(p.Name))
				}
			}
		}
	}
	for _, p := range live {
		var clusters []string
		for _, v := range p.Variants {
			clusters = append(clusters, v.Cluster)
		}
		for _, u := range p.Units {
			if u.Chart == nil {
				continue
			}
			L = append(L, "echo "+q(fmt.Sprintf("Helm still records release %s on %s, though ConfigHub manages its objects now, so a helm uninstall there would remove them. Remove the record, which leaves the objects, on each of those clusters: kubectl -n %s delete secret -l owner=helm,name=%s", u.Chart.Release, strings.Join(clusters, ", "), u.Chart.Namespace, u.Chart.Release)))
		}
		for _, key := range p.Policies {
			ns, name, _ := strings.Cut(key, "/")
			L = append(L, "echo "+q(fmt.Sprintf("ConfigMap %s is no longer read; ConfigHub holds its objects. Delete it when you are ready: kubectl delete configmap -n %s %s", key, ns, name)))
		}
	}
	if m := plan.Management; m != nil && m.Root != nil {
		L = append(L, "", "echo "+q("== the management record, delivered from ConfigHub from now on"))
		// file is a shell word, quoted already.
		unit := func(name, file, why string) {
			L = append(L,
				line("cub", "unit", "create", "--space", m.Space, name)+" "+file+" "+line("--change-desc", why, "--allow-exists", "--quiet"),
				line("cub", "unit", "update", "--space", m.Space, name)+" "+file+" "+line("--change-desc", why, "--quiet"))
		}
		for _, p := range live {
			unit("delivery-"+Slug(p.Name), q("management/"+p.Name+".yaml"), fmt.Sprintf("The delivery profiles for every %s variant", p.Name))
			for _, b := range m.ByProfile {
				if b.Profile == p.Name && len(b.Health) > 0 {
					unit(healthUnit(p.Name), healthArg(p.Name), fmt.Sprintf("The continuous health check for the %s profile's clusters", p.Name))
				}
			}
		}
		L = append(L,
			"if ! out=$("+line("cub", "release", "publish", m.Space, "--quiet")+" 2>&1); then",
			`  case "$out" in *"no changes were made since :latest bundle"*) ;; *) echo "$out" >&2; exit 1 ;; esac`,
			"fi",
			line("k", "apply", "-f", "management/root.yaml"))
	}
	L = append(L, "", "echo",
		`echo "Done. Each delivery profile reports Provisioned within a minute:"`,
		`echo "  kubectl get clustersummaries -A"`,
		`echo "To hand back to the live profiles saved in handover-state/, without reinstalling anything: bash rollback.sh"`)
	return strings.Join(L, "\n") + "\n"
}

// RollbackScript hands each live profile's add-ons back from the delivery
// profiles to the live profile handover.sh saved, the handover the other way
// round: each delivery profile is set to LeavePolicies and deleted, then each
// saved live profile is applied, and adopts what is there. Measured on kind
// with Sveltos v1.16.1: no pod was replaced, and Sveltos took each Helm
// release up at the revision it had.
func RollbackScript(plan *Plan) string {
	var names, delivery []string
	var members []Member
	deps := map[string][]string{}
	for _, p := range plan.Profiles {
		if !p.Live {
			continue
		}
		for _, m := range p.Members {
			if m.Live {
				names = append(names, m.Name)
				members = append(members, m)
			}
		}
		if m := plan.Management; m != nil {
			for _, b := range m.ByProfile {
				if b.Profile != p.Name {
					continue
				}
				for _, d := range b.Profiles {
					if n := mapGet(mapGet(d, "metadata"), "name"); n != nil {
						delivery = append(delivery, n.Value)
						deps[n.Value] = dependsOnOf(d)
					}
				}
			}
		}
	}
	// Sveltos holds the deletion of a delivery profile another depends on,
	// Blocked, until the dependent is gone, so each dependent goes first.
	delivery = dependentsFirst(delivery, deps)
	L := []string{
		"#!/usr/bin/env bash",
		fmt.Sprintf("# Hand %s back from the delivery profiles to the live profiles", strings.Join(names, ", ")),
		"# handover.sh saved in handover-state/, without reinstalling anything:",
		"#",
		"#   MGMT_CONTEXT=<kubectl context of your management cluster> bash rollback.sh",
		"#",
		"# It sets each delivery profile to LeavePolicies, so deleting it leaves what",
		"# it deployed in place, and deletes it. Then it puts back each ConfigMap of",
		"# policies that is gone, and applies each saved live profile, which adopts",
		"# what is there. So no object ever has two profiles managing it.",
		"#",
		"# Go back while Helm still records each release on the clusters: Sveltos",
		"# then takes each release up as Helm recorded it, at the same revision.",
		"# Once that record is removed, as handover.sh suggests when the handover",
		"# is settled, Helm has no release to take up; going back from there has",
		"# not been tried.",
		"set -euo pipefail",
		`cd "$(dirname "$0")"`,
		`k() { kubectl ${MGMT_CONTEXT:+--context "$MGMT_CONTEXT"} "$@"; }`,
		`fail() { echo "rollback.sh: $*" >&2; exit 1; }`,
		foundHelper,
		`mkdir -p handover-state`,
		`log() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "rollback: $*" >> handover-state/handover.log; }`,
		leftHelper,
		"# A copy applied is moved aside, so a second run, or one after a fresh",
		"# handover, never applies it again.",
		`aside=handover-state/rolled-back-$(date -u +%Y%m%dT%H%M%SZ)`,
		`set_aside() { mkdir -p "$aside"; mv "$1" "$aside/"; [ ! -f "$1.from" ] || mv "$1.from" "$aside/"; }`,
		"# kept <name>: the saved copy of a live profile may be applied. Either the",
		"# profile is gone, handed over, or it is still the very profile saved,",
		"# changed only by handover.sh setting LeavePolicies, as a run that stopped",
		"# part-way leaves it. A profile changed since, or made again, is not",
		"# overwritten with an older copy.",
		`kept() {`,
		`  local f=handover-state/clusterprofile_$1.yaml now uid gen leave was wasgen`,
		`  found clusterprofile "$1" || return 0`,
		`  now=$(k get clusterprofile "$1" -o jsonpath='{.metadata.uid} {.metadata.generation} {.spec.stopMatchingBehavior}') || fail "could not read $1"`,
		`  read -r uid gen leave <<<"$now"`,
		`  read -r was wasgen 2>/dev/null <"$f.from" || fail "$1 is live, and $f.from, which says which profile the copy is of, is not here, so the copy is not applied over it"`,
		`  [ "$uid" = "$was" ] || fail "$1 is live, and is not the profile handover.sh saved: it was deleted and made again since, so the copy is not applied over it. If $1 is as it should be, move $f and $f.from out of handover-state/"`,
		`  [ "$gen" = "$wasgen" ] && return 0`,
		`  [ "$gen" = "$((wasgen + 1))" ] && [ "$leave" = LeavePolicies ] && return 0`,
		`  fail "$1 is live, and has changed since handover.sh saved it (generation $wasgen, now $gen), so the copy is not applied over it. If $1 is as it should be, move $f and $f.from out of handover-state/"`,
		`}`,
	}
	if m := plan.Management; m != nil && m.Root != nil {
		L = append(L, "fail "+q(fmt.Sprintf("the delivery profiles are in the management record that ConfigHub releases to %s, and its root profile would apply them again once deleted. rollback.sh goes back only from delivery profiles applied with kubectl.", m.Space)))
	}
	L = append(L, "", "echo "+q("== what handover.sh saved"))
	for _, m := range members {
		L = append(L, fmt.Sprintf("[ -s handover-state/clusterprofile_%s.yaml ] || found clusterprofile %s || fail %s", m.Name, m.Name,
			q(fmt.Sprintf("%s is gone and handover-state/clusterprofile_%s.yaml is not here, so there is nothing to apply again: run rollback.sh from the directory handover.sh ran in", m.Name, m.Name))),
			fmt.Sprintf("[ ! -s handover-state/clusterprofile_%s.yaml ] || kept %s", m.Name, m.Name))
	}
	L = append(L, "", "echo "+q("== the delivery profiles step aside"))
	for _, d := range delivery {
		L = append(L,
			fmt.Sprintf("if found clusterprofile %s; then", d),
			fmt.Sprintf(`  k patch clusterprofile %s --type merge -p '{"spec":{"stopMatchingBehavior":"LeavePolicies"}}'`, d),
			"  log "+q(d+": set to LeavePolicies"),
			"fi")
	}
	for _, d := range delivery {
		L = append(L,
			fmt.Sprintf("if found clusterprofile %s; then", d),
			"  "+line("left", d),
			fmt.Sprintf("  k delete clusterprofile %s --wait=true --timeout=5m", d),
			"  log "+q(d+": deleted, leaving everything it deployed in place"),
			"fi")
	}
	L = append(L, "", "echo "+q("== the live profiles, as they were"),
		"for f in handover-state/configmap_*.yaml; do",
		`  [ -s "$f" ] || continue`,
		`  if ! found -f "$f"; then k create -f "$f"; log "put back the ConfigMap in $f"; fi`,
		"done")
	for _, m := range members {
		f := "handover-state/clusterprofile_" + m.Name + ".yaml"
		L = append(L,
			fmt.Sprintf("if [ -s %s ]; then", f),
			"  "+line("k", "apply", "-f", f),
			"  log "+q("applied "+m.Name+" as handover.sh saved it"),
			"  "+line("set_aside", f),
			"else",
			"  echo "+q(m.Name+" was not handed over: it is still live"),
			"fi")
	}
	L = append(L,
		`for f in handover-state/configmap_*.yaml; do [ ! -s "$f" ] || set_aside "$f"; done`,
		"", "echo",
		`echo "Done. Each live profile reports Provisioned within a minute:"`,
		`echo "  kubectl get clustersummaries -A"`,
		`echo "ConfigHub keeps the variants. The live profiles are new objects now, so to hand over again, export, plan and apply again, then run handover.sh."`)
	return strings.Join(L, "\n") + "\n"
}

// stateHelpers are handover.sh's log and save, the record rollback.sh hands
// back from, and left, which both scripts wait on before deleting a profile.
var stateHelpers = []string{
	"# What the handover changes, and the copies it hands back from.",
	`mkdir -p handover-state`,
	`log() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >> handover-state/handover.log; }`,
	"# save <kind> <name> [namespace]: keep the object as it is now in",
	"# handover-state/<kind>_[<namespace>_]<name>.yaml, without what the server",
	"# sets in its metadata, or its status (kubectl prints the fields sorted, so",
	"# status comes last). No name holds an underscore.",
	`save() {`,
	`  local file=handover-state/$1_${3:+$3_}$2.yaml`,
	`  k get "$1" "$2" ${3:+-n "$3"} -o yaml > "$file.tmp" || fail "could not read $1 $2 to save it"`,
	`  sed -E -e '/^metadata:/,/^[^ ]/{/^  (creationTimestamp|generation|resourceVersion|uid):/d;}' -e '/^status:/,$d' "$file.tmp" > "$file"`,
	`  rm -f "$file.tmp"`,
	`  [ -s "$file" ] || fail "could not save $1 $2 in handover-state/"`,
	`  log "$1 $2${3:+ in $3}: saved as $file"`,
	`}`,
	"# save_profile <name>: save the live profile, except over a copy of this very",
	"# profile made before a run that stopped part-way set it to LeavePolicies.",
	`save_profile() {`,
	`  local file=handover-state/clusterprofile_$1.yaml uid gen leave was wasgen`,
	`  read -r uid gen leave <<<"$(k get clusterprofile "$1" -o jsonpath='{.metadata.uid} {.metadata.generation} {.spec.stopMatchingBehavior}')"`,
	`  if [ -s "$file" ] && read -r was wasgen < "$file.from" && [ "$uid" = "$was" ]; then`,
	`    [ "$gen" = "$wasgen" ] && return 0`,
	`    [ "$gen" = "$((wasgen + 1))" ] && [ "$leave" = LeavePolicies ] && return 0`,
	`  fi`,
	`  save clusterprofile "$1"`,
	`  printf '%s %s\n' "$uid" "$gen" > "$file.from"`,
	`}`,
	leftHelper,
}

// foundHelper tells an object that is not there from one that cannot be read:
// handover.sh and rollback.sh decide what to delete and apply by what is there,
// so a read that fails (an API server out of reach) stops them, rather than
// reading as gone.
// healthFileHelper is health_file, which picks a profile's health check by
// the Sveltos the management cluster runs.
var healthFileHelper = strings.Join([]string{
	"# health_file <file>: the profile's health check to apply. Sveltos v1.17.0",
	"# and later name a ClusterHealthCheck's clusters by clusterRefs, so a profile",
	"# that names its clusters is checked on those alone, from <file>'s -refs.yaml",
	"# sibling. An older Sveltos has no such field, and checks every cluster.",
	"health_file() {",
	`  local refs=${1%.yaml}-refs.yaml v`,
	`  v=$(k get deployment addon-controller -n projectsveltos -o jsonpath='{.spec.template.spec.containers[0].image}' 2>/dev/null) || v=`,
	`  v=${v%@*}; v=${v##*:}`,
	fmt.Sprintf(`  if [ -f "$refs" ] && [ "$(printf '%%s\n' %[1]s "$v" | sort -V | head -1)" = %[1]s ]; then echo "$refs"; else echo "$1"; fi`, healthByRefsSveltos),
	"}",
}, "\n")

// healthByRefsSveltos is the first Sveltos whose ClusterHealthCheck has
// clusterRefs.
const healthByRefsSveltos = "v1.17.0"

// healthArg is the shell word for a profile's health check file, picked by
// health_file.
func healthArg(profile string) string {
	return `"$(health_file ` + q("management/"+profile+"-health.yaml") + `)"`
}

// healthByRefsFile is where apply writes the health check that names the
// clusters by clusterRefs.
func healthByRefsFile(profile string) string { return "management/" + profile + "-health-refs.yaml" }

const foundHelper = `# found <kubectl get arguments>: whether the object is there. A read that fails
# for any other reason stops the script.
found() {
  local n
  n=$(k get "$@" --ignore-not-found -o name) || fail "kubectl get $* failed, so the script stops here; run it again once the cluster can be read"
  [ -n "$n" ]
}`

// leftHelper waits until Sveltos has copied LeavePolicies to each of a
// profile's ClusterSummaries, which decide what deleting the profile does on
// each cluster: one per cluster the profile matches, each named with its
// value, so a summary missing or without the field is waited for. A read that
// fails stops the script.
const leftHelper = `# left <profile>: wait until Sveltos has taken up LeavePolicies on each of the
# clusters the profile matches (each one's ClusterSummary carries it), so
# deleting the profile leaves what it deployed. Each cluster is matched to its
# own summary by type, namespace and name.
left() {
  local i c matched summaries pending
  for i in $(seq 1 60); do
    matched=$(k get clusterprofile "$1" -o jsonpath='{range .status.matchingClusters[*]}{.kind}:{.namespace}/{.name}{"\n"}{end}') || fail "could not read $1, so it is not deleted"
    summaries=$(k get clustersummary -A -l projectsveltos.io/cluster-profile-name="$1" -o jsonpath='{range .items[*]}{.spec.clusterType}:{.spec.clusterNamespace}/{.spec.clusterName}={.spec.clusterProfileSpec.stopMatchingBehavior}{"\n"}{end}') || fail "could not read $1's ClusterSummaries, so it is not deleted"
    pending=$( { sed -n '/=LeavePolicies$/!s/=.*//p' <<<"$summaries"
      for c in $(sed -e 's/^SveltosCluster:/Sveltos:/' -e 's/^Cluster:/Capi:/' <<<"$matched"); do
        grep -qxF "$c=LeavePolicies" <<<"$summaries" || echo "$c"
      done; } | sort -u)
    if [ -z "$pending" ]; then
      log "$1: Sveltos has taken up LeavePolicies on $(grep -c . <<<"$matched" || true) cluster(s), after $(( (i - 1) * 2 ))s"
      return 0
    fi
    sleep 2
  done
  fail "Sveltos has not taken up LeavePolicies on $1's clusters in two minutes (still waiting on ${pending//$'\n'/ }), so $1 is not deleted: deleting it now could withdraw what it deployed. Run this script again once it has."
}`

// recordHelpers marks where apply.sh defines record and publish_record, which
// only --management-release uses.
const recordHelpers = "\x00record-helpers"

// recordFunctions are apply.sh's record and publish_record.
var recordFunctions = []string{
	"# record <profile> <delivery unit> <health unit> <variant Spaces>: with",
	"# --management-release, the management record holds the delivery profile of",
	"# each variant that has a release, and the profile's health check. A variant",
	"# without a release stays out, so a joining cluster still waits for approval,",
	"# and Sveltos never fetches a release that does not exist yet.",
	"record() {",
	`  local p=$1 delivery=$2 health=$3 file=management/$1.record.yaml s; shift 3`,
	`  : > "$file"`,
	`  for s in "$@"; do`,
	`    if released "$s"; then`,
	`      { echo ---; cat "management/variants/$s.yaml"; } >> "$file"`,
	"    else",
	`      echo "$s has no release yet, so its delivery profile stays out of the management record"`,
	"    fi",
	"  done",
	`  [ -s "$file" ] || return 0`,
	`  record_unit "$delivery" "$file" "The delivery profiles for each $p variant with a release"`,
	`  [ "$health" = - ] || record_unit "$health" "$(health_file "management/$p-health.yaml")" "The continuous health check for the $p profile's clusters"`,
	"  recorded=1",
	"}",
	"# record_unit <unit> <file> <reason>: the unit in the management record, made",
	"# or brought up to date.",
	"record_unit() {",
	`  cub unit create --space "$MANAGEMENT" "$1" "$2" --change-desc "$3" --allow-exists --quiet`,
	`  cub unit update --space "$MANAGEMENT" "$1" "$2" --change-desc "$3" --quiet`,
	"}",
	"# publish_record: publish the management record, and make sure the root",
	"# profile that fetches it is in place. A record with nothing new is already",
	"# published.",
	"publish_record() {",
	`  [ -n "${recorded:-}" ] || return 0`,
	"  local out",
	`  if ! out=$(cub release publish "$MANAGEMENT" --quiet 2>&1); then`,
	`    case "$out" in`,
	`      *"no changes were made since :latest bundle"*) echo "The management record has nothing new" ;;`,
	`      *) echo "$out" >&2; return 1 ;;`,
	"    esac",
	"  fi",
	"  k apply -f management/root.yaml",
	`  echo "The management cluster takes the management record from ConfigHub within a minute"`,
	"}",
}

// withRecordHelpers puts record and publish_record where the marker is, or
// drops the marker.
func withRecordHelpers(L []string, root bool) []string {
	var out []string
	for _, l := range L {
		if l != recordHelpers {
			out = append(out, l)
		} else if root {
			out = append(out, recordFunctions...)
		}
	}
	return out
}

// healthUnit is the management record's unit for a profile's continuous
// health check.
func healthUnit(profile string) string { return "health-" + Slug(profile) }

// dependsOnOf is the profiles a profile names in dependsOn.
// dependentsFirst orders profiles so that each comes before any profile it
// depends on: Sveltos holds the deletion of a profile another depends on,
// Blocked, until the dependent is gone. A cycle, which Sveltos would not
// deploy either, is broken at the first profile left.
func dependentsFirst(names []string, deps map[string][]string) []string {
	pending := append([]string(nil), names...)
	var out []string
	for len(pending) > 0 {
		next := 0
		for i, n := range pending {
			needed := false
			for _, other := range pending {
				if contains(deps[other], n) {
					needed = true
				}
			}
			if !needed {
				next = i
				break
			}
		}
		out = append(out, pending[next])
		pending = append(pending[:next], pending[next+1:]...)
	}
	return out
}

func dependsOnOf(source *yaml.Node) []string {
	var out []string
	if deps := mapGet(mapGet(source, "spec"), "dependsOn"); deps != nil {
		for _, d := range deps.Content {
			out = append(out, d.Value)
		}
	}
	return out
}

// renderCommand is the helm template command a chart unit was rendered with,
// reading its values from the file apply writes beside it, and printing the
// Namespace the rendering put in front when the chart has none. Rendering the
// next version the same way is how a chart upgrade starts.
func renderCommand(p Profile, u Unit) string {
	values := ""
	if u.Chart.Values != "" {
		values = valuesFile(p, u)
	}
	cmd := line(u.Chart.HelmCommand(values)...)
	if bytes.HasPrefix(u.raw, []byte(chartrender.NamespaceDoc(u.Chart.Namespace))) {
		cmd = "{ printf " + q(`apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n`) + " " + q(u.Chart.Namespace) + "; " + cmd + "; }"
	}
	if len(u.Secrets) > 0 {
		cmd += " | cub sveltos without-secrets"
	}
	return cmd
}

// valuesFile is where apply writes a chart's values.
func valuesFile(p Profile, u Unit) string { return p.Name + "/" + u.Slug + ".values.yaml" }

// departureCommands are the cub commands that make a class base's departures
// in one unit: its fields in one set-yq, each object it adds or removes, then
// the protection of its fields, so a later change at the root keeps them.
func departureCommands(space, unit, desc string, ds []Departure) [][]string {
	var cmds [][]string
	var edits, shown, protect []string
	for _, d := range ds {
		switch {
		case d.Adds:
			cmds = append(cmds, []string{"cub", "function", "set", "--space", space, "--unit", unit, "--change-desc", desc + ": " + d.Shown, "--quiet", "--", "upsert-resource", d.Object, d.ResourceType, d.ResourceName})
		case d.Deletes:
			cmds = append(cmds, []string{"cub", "function", "set", "--space", space, "--unit", unit, "--change-desc", desc + ": " + d.Shown, "--quiet", "--", "delete-resource", d.ResourceType, d.ResourceName})
		default:
			edits = append(edits, d.Edit)
			shown = append(shown, d.Shown)
			if !d.Removed {
				protect = append(protect, "--protect", d.Resource+":"+d.Path)
			}
		}
	}
	if len(edits) > 0 {
		cmds = append([][]string{{"cub", "function", "set", "--space", space, "--unit", unit, "--change-desc", desc + ": " + strings.Join(shown, ", "), "--quiet", "--", "set-yq", strings.Join(edits, " | ")}}, cmds...)
	}
	if len(protect) > 0 {
		cmds = append(cmds, append(append([]string{"cub", "unit", "set-protection", "--space", space, unit}, protect...), "--quiet"))
	}
	return cmds
}
