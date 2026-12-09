package onboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A profile that names its clusters gets a second health check naming them
// by clusterRefs, and the scripts pick between the two by the Sveltos the
// management cluster runs; a profile that selects its clusters gets one.
func TestHealthCheckByClusterRefs(t *testing.T) {
	byRefs := mgmt + cluster("a", "projectsveltos", "env", "prod") + profile("p", "  clusterRefs: [{kind: SveltosCluster, namespace: projectsveltos, name: a}]")
	plan := mustPlan(t, parse(t, byRefs), Options{ManagementRelease: true})
	if len(plan.Problems) > 0 {
		t.Fatal(plan.Problems)
	}
	dir := t.TempDir()
	if _, err := WriteApply(plan, dir); err != nil {
		t.Fatal(err)
	}
	refs, err := os.ReadFile(filepath.Join(dir, "management/p-health-refs.yaml"))
	if err != nil || !strings.Contains(string(refs), "clusterRefs:") || !strings.Contains(string(refs), "name: a") || strings.Contains(string(refs), "clusterSelector") {
		t.Errorf("the check by clusterRefs: %v\n%s", err, refs)
	}
	if plain, _ := os.ReadFile(filepath.Join(dir, "management/p-health.yaml")); !strings.Contains(string(plain), "projectsveltos.io/k8s-version") {
		t.Errorf("and the one for an older Sveltos, on every cluster:\n%s", plain)
	}
	script, handover := ApplyScript(plan), HandoverScript(plan)
	for _, want := range []string{"health_file() {", `if [ -f "$refs" ] && [ "$(printf '%s\n' v1.17.0 "$v" | sort -V | head -1)" = v1.17.0 ]; then echo "$refs"; else echo "$1"; fi`,
		`health=$(health_file "management/$1-health.yaml")`, `record_unit "$health" "$(health_file "management/$p-health.yaml")"`} {
		if !strings.Contains(script, want) {
			t.Errorf("apply.sh lacks %q", want)
		}
	}
	if !strings.Contains(handover, "health_file() {") {
		t.Errorf("handover.sh defines health_file too")
	}

	selects := mustPlan(t, parse(t, mgmt+cluster("a", "projectsveltos", "env", "prod")+profile("p", "  clusterSelector: {matchLabels: {env: prod}}")), Options{})
	dir = t.TempDir()
	if _, err := WriteApply(selects, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "management/p-health-refs.yaml")); !os.IsNotExist(err) {
		t.Errorf("a profile that selects its clusters keeps one check: %v", err)
	}
}
