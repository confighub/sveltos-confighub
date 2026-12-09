package onboard

import (
	"os"
	"os/exec"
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
		`health=$(health_file "management/$p-health.yaml")`, `record_unit "$health" "$(health_file "management/$p-health.yaml")"`} {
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

// shellFunction returns the definition of function name in script.
func shellFunction(t *testing.T, script, name string) string {
	t.Helper()
	i := strings.Index(script, "\n"+name+"() {")
	if i < 0 {
		t.Fatalf("no %s in the script", name)
	}
	j := strings.Index(script[i:], "\n}\n")
	return script[i+1 : i+j+3]
}

// deliver applies the health check of the profile it was given, by
// clusterRefs on Sveltos v1.17.0 and later, whatever the image's tag carries;
// this runs apply.sh's own functions against a stand-in kubectl.
func TestDeliverAppliesTheHealthCheckForItsSveltos(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("needs bash")
	}
	byRefs := mgmt + cluster("a", "projectsveltos", "env", "prod") + profile("p", "  clusterRefs: [{kind: SveltosCluster, namespace: projectsveltos, name: a}]")
	plan := mustPlan(t, parse(t, byRefs), Options{})
	dir := t.TempDir()
	if _, err := WriteApply(plan, dir); err != nil {
		t.Fatal(err)
	}
	script := ApplyScript(plan)
	program := "set -euo pipefail\ncd " + dir + "\n" +
		`k() { case "$*" in "get deployment addon-controller"*) echo "$IMAGE" ;; *) echo "k $*" ;; esac; }` + "\n" +
		"released() { return 0; }\nredeploy() { :; }\n" +
		shellFunction(t, script, "watch_health") + shellFunction(t, script, "health_file") + shellFunction(t, script, "deliver") +
		"deliver p sveltos-p-a\n"
	for _, c := range []struct{ image, want string }{
		{"docker.io/projectsveltos/addon-controller:v1.18.0", "k apply -f management/p-health-refs.yaml"},
		{"docker.io/projectsveltos/addon-controller:v1.17.0@sha256:0123", "k apply -f management/p-health-refs.yaml"},
		{"docker.io/projectsveltos/addon-controller:v1.16.1", "k apply -f management/p-health.yaml"},
		{"", "k apply -f management/p-health.yaml"},
	} {
		cmd := exec.Command("bash", "-c", program)
		cmd.Env = append(os.Environ(), "IMAGE="+c.image)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", c.image, err, out)
		}
		if !strings.Contains(string(out), "k apply -f management/p.yaml\n") || !strings.HasSuffix(string(out), c.want+"\n") {
			t.Errorf("Sveltos %q: want the delivery profiles, then %q:\n%s", c.image, c.want, out)
		}
	}
}
