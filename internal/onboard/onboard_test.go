package onboard

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/confighub/sveltos-confighub/chartrender"
	"gopkg.in/yaml.v3"
)

// go test ./internal/onboard -update rewrites the committed example from the code.
var update = flag.Bool("update", false, "rewrite examples/onboard from the code")

// go test ./internal/onboard -record renders the example's charts with helm
// template and keeps what it printed in testdata, so the tests run offline.
var record = flag.Bool("record", false, "render the example's charts with helm template and record them")

const exampleDir = "../../examples/onboard"

var exampleOpts = Options{StageLabel: "env", Stages: []string{"staging", "prod"}, IncludeHooks: []string{"ingress-nginx"}, Render: recorded}

// recorded replays a rendering helm template printed for the same chart,
// recorded under testdata/renders.
func recorded(c Chart) (Rendering, error) {
	file := filepath.Join("testdata", "renders", c.Key()+".json.gz")
	if *record {
		r, err := Helm(c)
		if err != nil {
			return r, err
		}
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		_ = json.NewEncoder(zw).Encode(recording{string(r.Stdout), string(r.Stderr)})
		_ = zw.Close()
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return r, err
		}
		return r, os.WriteFile(file, buf.Bytes(), 0o644)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return Rendering{}, fmt.Errorf("no recorded rendering of %s %s; run go test ./internal/onboard -record", c.Ref, c.Version)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return Rendering{}, err
	}
	var r recording
	err = json.NewDecoder(zr).Decode(&r)
	return Rendering{Stdout: []byte(r.Stdout), Stderr: []byte(r.Stderr)}, err
}

// recording is a rendering as testdata keeps it: text, which compresses.
type recording struct {
	Stdout string
	Stderr string
}

// fake renders a chart into a Namespace and one Deployment whose fields come
// from the values: replicas, and one environment variable per value, so a
// class's values show up as real fields. More than one replica adds a
// PodDisruptionBudget, as Kyverno's chart does. A value hooks: install adds a
// hook the rendering leaves out.
func fake(c Chart) (Rendering, error) {
	var values map[string]any
	if err := yaml.Unmarshal([]byte(c.Values), &values); err != nil {
		return Rendering{}, err
	}
	replicas := 1
	if r, ok := values["replicas"].(int); ok {
		replicas = r
	}
	var env []string
	var flat func(prefix string, v any)
	flat = func(prefix string, v any) {
		if m, ok := v.(map[string]any); ok {
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				flat(strings.Trim(prefix+"_"+strings.ToUpper(k), "_"), m[k])
			}
			return
		}
		env = append(env, fmt.Sprintf("            - {name: %s, value: %q}", prefix, fmt.Sprint(v)))
	}
	delete(values, "replicas")
	delete(values, "hooks")
	flat("", values)
	envBlock := ""
	if len(env) > 0 {
		envBlock = "\n          env:\n" + strings.Join(env, "\n")
	}
	out := fmt.Sprintf(`# Unit: namespace
apiVersion: v1
kind: Namespace
metadata:
  name: %[1]s
---
# Unit: deployment
apiVersion: apps/v1
kind: Deployment
metadata:
  name: %[2]s
  namespace: %[1]s
spec:
  replicas: %[3]d
  template:
    spec:
      containers:
        - name: %[2]s
          image: %[4]s:%[5]s%[6]s
`, c.Namespace, c.Release, replicas, c.Ref, c.Version, envBlock)
	if replicas > 1 {
		out += fmt.Sprintf(`---
# Unit: pdb
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: %[1]s
  namespace: %[2]s
spec:
  minAvailable: 1
`, c.Release, c.Namespace)
	}
	stderr := ""
	if strings.Contains(c.Values, "hooks: install") && !c.IncludeHooks {
		stderr = fmt.Sprintf("Dropped hook manifest: Job %s-certgen (helm.sh/hook: pre-install,pre-upgrade) from x\nDropped hook manifest: Pod %s-test (helm.sh/hook: test) from y\n", c.Release, c.Release)
	}
	return Rendering{Stdout: []byte(out), Stderr: []byte(stderr)}, nil
}

func exampleDocs(t *testing.T) []Doc {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(exampleDir, "my-fleet.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	docs, err := ParseDocs(data)
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

func mustPlan(t *testing.T, docs []Doc, opts Options) *Plan {
	t.Helper()
	if opts.Render == nil {
		opts.Render = fake
	}
	p, err := PlanFleet(docs, opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func parse(t *testing.T, text string) []Doc {
	t.Helper()
	docs, err := ParseDocs([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

func cluster(name, ns string, labels ...string) string {
	var l strings.Builder
	for i := 0; i+1 < len(labels); i += 2 {
		l.WriteString("\n    " + labels[i] + ": " + labels[i+1])
	}
	labelBlock := ""
	if l.Len() > 0 {
		labelBlock = "\n  labels:" + l.String()
	}
	return "apiVersion: lib.projectsveltos.io/v1beta1\nkind: SveltosCluster\nmetadata:\n  name: " + name + "\n  namespace: " + ns + labelBlock + "\n---\n"
}

const mgmt = "apiVersion: lib.projectsveltos.io/v1beta1\nkind: SveltosCluster\nmetadata:\n  name: mgmt\n  namespace: mgmt\n---\n"

// profile is a ClusterProfile installing one chart, named for the profile.
func profile(name, spec string) string {
	return "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: " + name + "}\nspec:\n" + spec +
		"\n  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/" + name + ", chartVersion: 1.0.0, releaseName: " + name + ", releaseNamespace: " + name + "}]\n---\n"
}

func TestSelects(t *testing.T) {
	labels := map[string]string{"env": "prod", "region": "eu"}
	cases := []struct {
		selector string
		want     bool
	}{
		{"matchLabels: {env: prod}", true},
		{"matchLabels: {env: staging}", false},
		{"matchExpressions: [{key: env, operator: In, values: [staging, prod]}]", true},
		{"matchExpressions: [{key: tier, operator: In, values: [a]}]", false},
		{"matchExpressions: [{key: tier, operator: NotIn, values: [a]}]", true},
		{"matchExpressions: [{key: env, operator: NotIn, values: [prod]}]", false},
		{"matchExpressions: [{key: region, operator: Exists}]", true},
		{"matchExpressions: [{key: region, operator: DoesNotExist}]", false},
	}
	for _, c := range cases {
		var sel map[string]any
		if err := yaml.Unmarshal([]byte(c.selector), &sel); err != nil {
			t.Fatal(err)
		}
		got, err := Selects(sel, labels)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v %v, want %v", c.selector, got, err, c.want)
		}
	}
}

// renderedCharts are the files apply writes that hold a rendered chart. The
// committed example leaves them out (Kyverno's alone is over 5 MB); they are
// what cub helm template prints, recorded under testdata/renders.
func renderedCharts(plan *Plan) map[string]bool {
	out := map[string]bool{}
	for _, p := range plan.Profiles {
		for _, u := range p.Units {
			if u.Chart != nil {
				out[p.Name+"/"+u.Slug+".yaml"] = true
			}
		}
	}
	return out
}

// The committed example is what the code produces today; -update rewrites it.
func TestExampleIsCurrent(t *testing.T) {
	plan := mustPlan(t, exampleDocs(t), exampleOpts)
	if len(plan.Problems) > 0 {
		t.Fatalf("the example plans with problems: %v", plan.Problems)
	}
	scratch := t.TempDir()
	if _, err := WriteApply(plan, scratch); err != nil {
		t.Fatal(err)
	}
	planText := RenderPlan(plan, true)
	if *update {
		if err := os.WriteFile(filepath.Join(exampleDir, "plan.txt"), []byte(planText), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(exampleDir, "apply")); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteApply(plan, filepath.Join(exampleDir, "apply")); err != nil {
			t.Fatal(err)
		}
		for f := range renderedCharts(plan) {
			if err := os.Remove(filepath.Join(exampleDir, "apply", f)); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	committed, err := os.ReadFile(filepath.Join(exampleDir, "plan.txt"))
	if err != nil || string(committed) != planText {
		t.Errorf("examples/onboard/plan.txt is not what plan prints today; run go test ./internal/onboard -update")
	}
	skip := renderedCharts(plan)
	want, got := listFiles(t, filepath.Join(exampleDir, "apply"), skip), listFiles(t, scratch, skip)
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("examples/onboard/apply holds %v but apply writes %v; run go test ./internal/onboard -update", want, got)
	}
	for _, f := range got {
		a, _ := os.ReadFile(filepath.Join(exampleDir, "apply", f))
		b, _ := os.ReadFile(filepath.Join(scratch, f))
		if string(a) != string(b) {
			t.Errorf("examples/onboard/apply/%s is not what apply writes today; run go test ./internal/onboard -update", f)
		}
	}
}

func listFiles(t *testing.T, dir string, skip map[string]bool) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			if !skip[rel] {
				out = append(out, rel)
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func TestExamplePlan(t *testing.T) {
	plan := mustPlan(t, exampleDocs(t), exampleOpts)
	byName := map[string]Profile{}
	for _, p := range plan.Profiles {
		byName[p.Name] = p
	}
	var got [][2]string
	for _, v := range byName["kyverno"].Variants {
		got = append(got, [2]string{v.Cluster, v.Stage})
	}
	want := [][2]string{{"staging-eu", "staging"}, {"prod-eu", "prod"}, {"prod-us", "prod"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("kyverno should reach staging-eu in staging, then prod-eu and prod-us in prod; got %v", got)
	}
	if !reflect.DeepEqual(byName["ingress-nginx"].Stages, []string{"prod"}) {
		t.Errorf("ingress-nginx selects only prod clusters, so its workflow should hold only prod")
	}
	if len(plan.Ungoverned) != 1 || plan.Ungoverned[0].Name != "dev-1" {
		t.Errorf("dev-1 is selected by no profile and should be reported: %v", plan.Ungoverned)
	}
	n := 0
	var units []string
	for _, b := range plan.Management.ByProfile {
		n += len(b.Profiles)
		units = append(units, b.Unit)
	}
	if n != 8 || strings.Join(units, ",") != "delivery-ingress-nginx,delivery-kyverno,delivery-kyverno-policies" {
		t.Errorf("one delivery profile per variant, one unit per profile; got %d in %v", n, units)
	}
	if plan.Live {
		t.Errorf("the written example is not live")
	}
	kyverno := byName["kyverno"].Units
	if len(kyverno) != 1 || kyverno[0].Slug != "kyverno" || kyverno[0].count("CustomResourceDefinition") == 0 {
		t.Fatalf("kyverno's base should hold its chart rendered to objects, CRDs included, as one unit: %+v", kyverno)
	}
	for _, o := range kyverno[0].Objects {
		if o.Kind == "Deployment" && o.Name == "kyverno-admission-controller" && fmt.Sprint(obj(o.Value["spec"])["replicas"]) != "3" {
			t.Errorf("the chart should render with the profile's values: the admission controller at 3 replicas")
		}
	}
	if text, _ := kyverno[0].Text(); !strings.HasPrefix(string(text), chartrender.NamespaceDoc("kyverno")+"---\n# Source: kyverno/") {
		t.Errorf("a chart's unit holds what helm template printed, as printed, after the Namespace it lacks, so rendering the next version shows only what changed")
	}
	if !strings.Contains(RenderPlan(plan, true), "13 Spaces and 8 Links") {
		t.Errorf("one Link per unit of each variant: %s", RenderPlan(plan, true))
	}
}

// Everything the management cluster gets addresses exactly one cluster: no
// selector, no ClusterSet, one clusterRefs entry naming a SveltosCluster or a
// Cluster API Cluster. This is the rule the repository holds its examples to.
func addressedStructurally(v map[string]any) bool {
	spec := obj(v["spec"])
	if _, ok := spec["clusterSelector"]; ok {
		return false
	}
	if _, ok := spec["setRefs"]; ok {
		return false
	}
	refs := list(spec["clusterRefs"])
	if len(refs) != 1 {
		return false
	}
	ref := obj(refs[0])
	kind := str(ref["kind"])
	return (kind == "SveltosCluster" || kind == "Cluster") && str(ref["name"]) != "" && str(ref["namespace"]) != ""
}

func valueOf(t *testing.T, n *yaml.Node) map[string]any {
	t.Helper()
	var v map[string]any
	if err := n.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestEverythingDeliveredAddressesOneCluster(t *testing.T) {
	plan := mustPlan(t, exampleDocs(t), exampleOpts)
	for _, p := range plan.Profiles {
		for _, u := range p.Units {
			for _, o := range u.Objects {
				if o.Kind == "ClusterProfile" || o.Kind == "Profile" {
					t.Errorf("%s's base should hold what is delivered, not a Sveltos profile: %s", p.Name, o.Shown())
				}
			}
		}
	}
	for _, b := range plan.Management.ByProfile {
		for i, dp := range b.Profiles {
			value := valueOf(t, dp)
			if !addressedStructurally(value) {
				t.Errorf("delivery profile %s fans out", str(obj(value["metadata"])["name"]))
			}
			var p Profile
			for _, pr := range plan.Profiles {
				if pr.Name == b.Profile {
					p = pr
				}
			}
			v := p.Variants[i]
			ref := obj(list(obj(value["spec"])["policyRefs"])[0])
			if str(obj(ref["remoteURL"])["url"]) != "oci://oci.hub.confighub.com/space/"+v.Space+":latest" || str(ref["deploymentType"]) != "Remote" {
				t.Errorf("%s should deliver %s's latest release to its cluster: %v", v.ProfileName, v.Space, ref)
			}
			if str(obj(list(obj(value["spec"])["clusterRefs"])[0])["name"]) != v.Cluster {
				t.Errorf("%s should be addressed to %s", v.ProfileName, v.Cluster)
			}
		}
	}
}

func TestDeliveryKeepsTheProfilesSettings(t *testing.T) {
	plan := mustPlan(t, exampleDocs(t), exampleOpts)
	for _, b := range plan.Management.ByProfile {
		data, err := EncodeYAML(b.Profiles[0])
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if !strings.Contains(text, "syncMode: ContinuousWithDriftDetection") {
			t.Errorf("%s's delivery profile should keep its syncMode, so Sveltos still repairs drift:\n%s", b.Profile, text)
		}
		if strings.Index(text, "clusterRefs") > strings.Index(text, "syncMode") || strings.Index(text, "syncMode") > strings.Index(text, "policyRefs") {
			t.Errorf("the delivery profile reads clusterRefs, the profile's own settings, then policyRefs:\n%s", text)
		}
		if strings.Contains(text, "helmCharts") || strings.Contains(text, "kind: ConfigMap") {
			t.Errorf("what ConfigHub holds is not delivered a second time:\n%s", text)
		}
		if !strings.Contains(text, "continueOnError: true") {
			t.Errorf("a delivery profile continues past an object that fails, so a custom resource listed before its CRD lands on the retry:\n%s", text)
		}
	}
	carried := mustPlan(t, parse(t, mgmt+cluster("a", "projectsveltos", "env", "prod")+profile("p", "  clusterSelector: {matchLabels: {env: prod}}\n  continueOnError: false\n  tier: 50\n  policyRefs: [{kind: Secret, namespace: default, name: creds}]\n  kustomizationRefs: [{kind: GitRepository, namespace: flux-system, name: apps, path: ./apps}]")), Options{})
	text, _ := EncodeYAML(carried.Management.ByProfile[0].Profiles[0])
	if strings.Contains(string(text), "continueOnError: false") || !strings.Contains(string(text), "continueOnError: true") {
		t.Errorf("a delivery profile always continues: an exported profile says false by default, which is no choice:\n%s", text)
	}
	for _, want := range []string{"tier: 50", "name: creds", "kustomizationRefs:", "path: ./apps"} {
		if !strings.Contains(string(text), want) {
			t.Errorf("a setting ConfigHub does not hold stays on the delivery profile (%s):\n%s", want, text)
		}
	}
	notes := strings.Join(carried.Notes, " ")
	if !strings.Contains(notes, "Secret default/creds") || !strings.Contains(notes, "kustomizationRefs") {
		t.Errorf("the plan should say what stays out of ConfigHub: %v", carried.Notes)
	}
}

func TestWorkflowGates(t *testing.T) {
	plan := mustPlan(t, exampleDocs(t), exampleOpts)
	for _, p := range plan.Profiles {
		if p.Name != "kyverno" {
			continue
		}
		if !regexp.MustCompile(`Name: staging\n {4}WhereSpace: "Labels.Stage = 'staging'"\n {4}ReleasePrerequisites`).MatchString(p.WorkflowText) {
			t.Errorf("the first stage should wait only for approval")
		}
		if !regexp.MustCompile(`Name: prod\n[^\x00]*Prerequisites:\n {6}- Released\n {4}ReleasePrerequisites:\n {6}- approval`).MatchString(p.WorkflowText) {
			t.Errorf("a later stage should wait for Released and approval")
		}
	}
}

func TestApplyScript(t *testing.T) {
	plan := mustPlan(t, exampleDocs(t), exampleOpts)
	script := ApplyScript(plan)
	var kyverno Profile
	for _, p := range plan.Profiles {
		if p.Name == "kyverno" {
			kyverno = p
		}
	}
	order := "sveltos-kyverno-base/" + kyverno.ReleaseOrder
	checks := []struct {
		ok   bool
		what string
	}{
		{strings.Contains(script, "cub unit create --space sveltos-kyverno-base kyverno kyverno/kyverno.yaml --change-desc 'Onboard kyverno: chart kyverno 3.8.1 from https://kyverno.github.io/kyverno'"),
			"the base holds the chart's rendered objects, from the file apply wrote"},
		{strings.Contains(script, "publish sveltos-kyverno-prod-eu "+order+" 1") && strings.Contains(script, `--revision "ChangeOrder:$2"`),
			"a release names its change order with its base Space, and how many units the variant must hold"},
		{strings.Contains(script, `holds "$1" "$3" || return 1`), "a variant that lacks units is never released: Sveltos would remove what the release no longer holds"},
		{strings.Contains(script, "holds sveltos-kyverno-prod-eu 1\n"), "a variant is checked right after it is made"},
		{strings.Contains(script, "if rolled_out sveltos-kyverno-staging-eu sveltos-kyverno-prod-eu") && strings.Index(script, "if rolled_out sveltos-kyverno-") < strings.Index(script, "cub changeorder create --space sveltos-kyverno-base"),
			"a re-run skips the first release once every variant has one, before making an order"},
		{strings.Contains(script, `stages_are sveltos-kyverno-base rollout staging,prod || echo '{"Stages":[{"Name":"staging","WhereSpace":"Labels.Stage = '\''staging'\''","ReleasePrerequisites":["approval"]},{"Name":"prod","WhereSpace":"Labels.Stage = '\''prod'\''","Prerequisites":["Released"],"ReleasePrerequisites":["approval"]}]}' | cub changeworkflow update --patch --space sveltos-kyverno-base rollout --from-stdin --quiet`),
			"a stage a joining cluster brings is patched into the workflow, and only the stages"},
		{!strings.Contains(script, "depart sveltos-kyverno-prod-eu"), "a cluster's variant holds what its base holds: Sveltos addresses it, so it has nothing to depart in"},
		{strings.Index(script, "promote "+order+" staging") > 0 && strings.Index(script, "promote "+order+" staging") < strings.Index(script, "promote "+order+" prod"),
			"a profile's stages roll out in order"},
		{strings.Contains(script, `case "$out" in *"nothing left to promote"*) return 0`), "a promotion that outlasts its request is asked again, and one the change order finished counts as done"},
		{strings.Contains(script, `--target-stage "$2" --squash --quiet`), "a promotion takes each change as one diff, so a function run at the root cannot reach a class's clusters past its protection"},
		{strings.Contains(script, "k create secret generic confighub-sveltos-targets "), "the gateway Secret is named for its Targets Space"},
		{strings.Contains(script, "cub serviceaccount token create sveltos-delivery ") &&
			strings.Contains(script, `--from-literal=username=token --from-file=password=<(printf '%s' "$token")`) &&
			strings.Contains(script, "k annotate --local -f - sveltos.confighub.com/token-jti="),
			"the gateway credential is a token of the delivery service account, fed to the Secret through a file descriptor"},
		{!strings.Contains(script, "cub worker create") && !strings.Contains(script, "cub worker get"), "no worker is made or read: ConfigHub is removing workers"},
		{!strings.Contains(script, "get-token"), "a login token expires within a day, so the fleet must not read the gateway with one"},
		{!strings.Contains(script, "--from-literal=password"), "a credential on the command line shows in the process list"},
	}
	for _, c := range checks {
		if !c.ok {
			t.Error(c.what)
		}
	}
	for _, b := range plan.Management.ByProfile {
		for _, dp := range b.Profiles {
			v := valueOf(t, dp)
			ref := obj(list(obj(v["spec"])["policyRefs"])[0])
			if str(obj(obj(ref["remoteURL"])["secretRef"])["name"]) != "confighub-sveltos-targets" {
				t.Errorf("%s should read the gateway through this onboarding's own Secret", str(obj(v["metadata"])["name"]))
			}
		}
	}
}

func TestKyvernoPolicies(t *testing.T) {
	plan := mustPlan(t, exampleDocs(t), exampleOpts)
	var policies Profile
	for _, p := range plan.Profiles {
		if p.Name == "kyverno-policies" {
			policies = p
		}
	}
	if len(policies.Units) != 1 || policies.Units[0].Slug != "kyverno-policies" || policies.Units[0].Chart != nil {
		t.Fatalf("the policy ConfigMap's objects should be held in ConfigHub as one unit: %+v", policies.Units)
	}
	o := policies.Units[0].Objects[0]
	if o.Kind != "ClusterPolicy" || o.Name != "disallow-latest-tag" {
		t.Errorf("the unit should hold the policy itself, not the ConfigMap around it: %s", o.Shown())
	}
	for _, v := range policies.Variants {
		if len(v.DependsOn) != 1 || v.DependsOn[0] != "kyverno-"+v.Target {
			t.Errorf("%s should wait for the kyverno delivery profile of its own cluster: %v", v.ProfileName, v.DependsOn)
		}
	}
	dp, _ := EncodeYAML(plan.Management.ByProfile[2].Profiles[0])
	if !strings.Contains(string(dp), "dependsOn: [kyverno-staging-eu]") || strings.Contains(string(dp), "kind: ConfigMap") {
		t.Errorf("the delivery profile should depend on kyverno's for its cluster, and read the policies from ConfigHub, not the ConfigMap:\n%s", dp)
	}

	missing := mustPlan(t, parse(t, mgmt+cluster("a", "projectsveltos", "env", "prod")+profile("p", "  clusterSelector: {matchLabels: {env: prod}}\n  policyRefs: [{kind: ConfigMap, namespace: default, name: pols}, {kind: Secret, namespace: default, name: creds}, {kind: ConfigMap, name: local}]")), Options{})
	all := strings.Join(missing.Problems, " ")
	if !strings.Contains(all, "kubectl get configmap -n default pols -o yaml > pols.yaml and pass that file too") {
		t.Errorf("a ConfigMap missing from the input should be named with the command that adds it: %v", missing.Problems)
	}
	if !strings.Contains(all, "without a namespace") {
		t.Errorf("a ConfigMap named without a namespace should be named as not yet onboarded")
	}
	if !strings.Contains(strings.Join(missing.Notes, " "), "Secret default/creds") {
		t.Errorf("a Secret should be named and left where it is")
	}
	templated := mustPlan(t, parse(t, mgmt+cluster("a", "projectsveltos", "env", "prod")+"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: pols, namespace: default, annotations: {projectsveltos.io/template: ok}}\ndata: {p.yaml: \"kind: ClusterPolicy\\nmetadata: {name: x}\"}\n---\n"+profile("p", "  clusterSelector: {matchLabels: {env: prod}}\n  policyRefs: [{kind: ConfigMap, namespace: default, name: pols}]")), Options{})
	if !strings.Contains(strings.Join(templated.Problems, " "), "a Sveltos template") {
		t.Errorf("a templated ConfigMap differs per cluster and should be named: %v", templated.Problems)
	}

	live := mgmt + cluster("a", "projectsveltos", "env", "prod") + "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: pols, namespace: default, uid: \"9\"}\ndata: {p.yaml: \"apiVersion: kyverno.io/v1\\nkind: ClusterPolicy\\nmetadata: {name: x}\"}\n---\napiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: p, uid: \"1\"}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n  policyRefs: [{kind: ConfigMap, namespace: default, name: pols}]\n"
	handover := HandoverScript(mustPlan(t, parse(t, live), Options{}))
	if !strings.Contains(handover, "kubectl delete configmap -n default pols") {
		t.Errorf("the handover should name the original ConfigMap, which is no longer read")
	}
}

func TestHooks(t *testing.T) {
	fleet := mgmt + cluster("a", "projectsveltos", "env", "prod") + "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: ingress}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/ingress, chartVersion: 1.0.0, releaseName: ingress, releaseNamespace: ingress, values: \"hooks: install\\n\"}]\n"
	dropped := mustPlan(t, parse(t, fleet), Options{})
	if !strings.Contains(strings.Join(dropped.Problems, " "), "runs Helm hooks when it installs (Job ingress-certgen)") ||
		!strings.Contains(strings.Join(dropped.Problems, " "), "--include-hooks ingress") {
		t.Errorf("a chart that needs its hooks to install should be named, with the flag that keeps them: %v", dropped.Problems)
	}
	if !strings.Contains(strings.Join(dropped.Notes, " "), "1 Helm hook for upgrade, delete or test") {
		t.Errorf("hooks only Helm needs (test, upgrade, delete) should be named as left out: %v", dropped.Notes)
	}
	kept := mustPlan(t, parse(t, fleet), Options{IncludeHooks: []string{"ingress"}})
	if len(kept.Problems) > 0 || !kept.Profiles[0].Units[0].Chart.IncludeHooks {
		t.Errorf("--include-hooks should render the chart with its hooks as plain objects: %v", kept.Problems)
	}
}

func TestRenderProblems(t *testing.T) {
	base := mgmt + cluster("a", "projectsveltos", "env", "prod")
	chart := func(extra string) string {
		return base + "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: p}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/p, chartVersion: 1.0.0, releaseName: p, releaseNamespace: p" + extra + "}]\n"
	}
	cases := map[string]string{
		", valuesFrom: [{kind: ConfigMap, name: v}]":      "valuesFrom",
		`, values: "image: {{ .Cluster.metadata.name }}"`: "templates the values",
		", helmChartAction: Uninstall":                    "uninstalls chart",
	}
	for extra, want := range cases {
		p := mustPlan(t, parse(t, chart(extra)), Options{})
		if !strings.Contains(strings.Join(p.Problems, " "), want) {
			t.Errorf("%s should be a problem saying %q: %v", extra, want, p.Problems)
		}
	}
	n := 0
	random := func(c Chart) (Rendering, error) {
		n++
		return Rendering{Stdout: []byte(fmt.Sprintf("apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: p}\nstringData: {password: \"%d\"}\n", n))}, nil
	}
	p := mustPlan(t, parse(t, chart("")), Options{Render: random})
	if !strings.Contains(strings.Join(p.Problems, " "), "renders differently each time") {
		t.Errorf("a chart that renders differently each time should be a problem: %v", p.Problems)
	}
	broken := mustPlan(t, parse(t, chart("")), Options{Render: func(Chart) (Rendering, error) {
		return Rendering{}, errors.New("rendering charts needs the cub helm plugin: cub plugin install confighub/cub-helm")
	}})
	if !strings.Contains(strings.Join(broken.Problems, " "), "cub plugin install confighub/cub-helm") {
		t.Errorf("a chart that cannot be rendered should say why: %v", broken.Problems)
	}
	nothing := mustPlan(t, parse(t, base+"apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: p}\nspec: {clusterSelector: {matchLabels: {env: prod}}}\n"), Options{})
	if !strings.Contains(strings.Join(nothing.Problems, " "), "ConfigHub would hold nothing") {
		t.Errorf("a profile with nothing to hold should be named: %v", nothing.Problems)
	}
}

func TestChartReferences(t *testing.T) {
	var spec map[string]any
	_ = yaml.Unmarshal([]byte(`helmCharts:
  - {repositoryURL: https://kyverno.github.io/kyverno/, chartName: kyverno/kyverno, chartVersion: 3.8.1, releaseName: kyverno, releaseNamespace: kyverno}
  - {repositoryURL: oci://registry-1.docker.io/bitnamicharts, chartName: vault, chartVersion: 1.4.0, releaseName: vault}
  - {repositoryURL: oci://ghcr.io/org/charts/app, chartName: app, chartVersion: 2.0.0, releaseName: app, releaseNamespace: apps, options: {skipCRDs: true}}
`), &spec)
	charts, problems := chartsOf("p", spec, func(string) bool { return false })
	if len(problems) > 0 || len(charts) != 3 {
		t.Fatalf("%v %v", charts, problems)
	}
	got := []string{strings.Join(charts[0].Command("v.yaml"), " "), strings.Join(charts[1].Command(""), " "), strings.Join(charts[2].Command(""), " ")}
	want := []string{
		"cub helm template kyverno kyverno --repo https://kyverno.github.io/kyverno --version 3.8.1 --namespace kyverno --create-namespace",
		"cub helm template vault oci://registry-1.docker.io/bitnamicharts/vault --version 1.4.0 --namespace default --create-namespace",
		"cub helm template app oci://ghcr.io/org/charts/app --version 2.0.0 --namespace apps --create-namespace --skip-crds",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("chart references:\n got %q\nwant %q", got, want)
	}
	got = []string{strings.Join(charts[0].HelmCommand("v.yaml"), " "), strings.Join(charts[1].HelmCommand(""), " "), strings.Join(charts[2].HelmCommand(""), " ")}
	want = []string{
		"helm template kyverno kyverno --repo https://kyverno.github.io/kyverno --version 3.8.1 --namespace kyverno --include-crds --no-hooks",
		"helm template vault oci://registry-1.docker.io/bitnamicharts/vault --version 1.4.0 --namespace default --include-crds --no-hooks",
		"helm template app oci://ghcr.io/org/charts/app --version 2.0.0 --namespace apps --no-hooks",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("helm template commands:\n got %q\nwant %q", got, want)
	}
}

func gpuFamily(extraMeta string) string {
	return mgmt + cluster("gpu-a", "projectsveltos", "env", "staging", "accelerator", "h100") +
		cluster("gpu-b", "projectsveltos", "env", "prod", "accelerator", "h100") +
		cluster("rtx-a", "projectsveltos", "env", "prod", "accelerator", "rtx-pro-6000") + `apiVersion: config.projectsveltos.io/v1beta1
kind: ClusterProfile
metadata: {name: gpu-operator-h100` + extraMeta + `}
spec:
  clusterSelector: {matchLabels: {accelerator: h100}}
  helmCharts:
    - {repositoryURL: https://helm.ngc.nvidia.com/nvidia, chartName: nvidia/gpu-operator, chartVersion: v26.7.0, releaseName: gpu-operator, releaseNamespace: gpu-operator, values: "replicas: 1\ndriver:\n  version: 580.173.02\nmig:\n  strategy: single\n"}
---
apiVersion: config.projectsveltos.io/v1beta1
kind: ClusterProfile
metadata: {name: gpu-operator-rtx-pro-6000` + extraMeta + `}
spec:
  clusterSelector:
    matchExpressions: [{key: accelerator, operator: In, values: [rtx-pro-6000]}]
  helmCharts:
    - {repositoryURL: https://helm.ngc.nvidia.com/nvidia, chartName: nvidia/gpu-operator, chartVersion: v26.7.0, releaseName: gpu-operator, releaseNamespace: gpu-operator, values: "replicas: 2\ndriver:\n  version: 580.173.02\nmig:\n  strategy: none\n"}
`
}

func TestClassBasesFromAccelerators(t *testing.T) {
	plan := mustPlan(t, parse(t, gpuFamily("")), Options{StageLabel: "env", Stages: []string{"staging", "prod"}, ClassLabel: "accelerator"})
	if len(plan.Problems) > 0 {
		t.Fatalf("problems: %v", plan.Problems)
	}
	if len(plan.Profiles) != 1 || plan.Profiles[0].Name != "gpu-operator" {
		t.Fatalf("two accelerator profiles of one chart should be one component named for what they share: %+v", plan.Profiles)
	}
	p := plan.Profiles[0]
	if len(p.Classes) != 2 || p.Classes[0].Value != "h100" || len(p.Classes[0].Departures) != 0 {
		t.Fatalf("the first class is the base itself, with no departures: %+v", p.Classes)
	}
	rtx := p.Classes[1]
	var shown, paths, edits []string
	for _, d := range rtx.Departures {
		shown = append(shown, d.Shown)
		paths = append(paths, d.Resource+":"+d.Path)
		edits = append(edits, d.Edit)
	}
	if rtx.Space != "sveltos-gpu-operator-class-rtx-pro-6000" || !reflect.DeepEqual(shown, []string{
		"Deployment gpu-operator/gpu-operator spec.replicas",
		"Deployment gpu-operator/gpu-operator spec.template.spec.containers[gpu-operator].env[MIG_STRATEGY].value",
		"adds PodDisruptionBudget gpu-operator/gpu-operator",
	}) {
		t.Fatalf("the rtx class should depart in the fields its values render to, and only those: %v", shown)
	}
	if paths[1] != "apps/v1/Deployment:gpu-operator/gpu-operator:spec.template.spec.containers.?name=gpu-operator.env.?name=MIG_STRATEGY.value" {
		t.Errorf("a departure is protected by the path ConfigHub resolves, a named list entry as ?name=: %s", paths[1])
	}
	if edits[1] != `(select(.kind == "Deployment" and .metadata.name == "gpu-operator" and .metadata.namespace == "gpu-operator") | .spec.template.spec.containers[] | select(.name == "gpu-operator") | .env[] | select(.name == "MIG_STRATEGY") | .value) = "none"` {
		t.Errorf("a departure edits one field of one object: %s", edits[1])
	}
	up := map[string]string{}
	for _, v := range p.Variants {
		up[v.Cluster] = v.Upstream
	}
	if up["gpu-a"] != "sveltos-gpu-operator-class-h100" || up["rtx-a"] != "sveltos-gpu-operator-class-rtx-pro-6000" {
		t.Errorf("each cluster's variant should come from its class base: %v", up)
	}
	if !strings.Contains(p.WorkflowText, "- Name: bases") || strings.Contains(p.WorkflowText, "Name: bases\n    WhereSpace: \"Labels.Stage = 'bases'\"\n    ReleasePrerequisites") {
		t.Errorf("the workflow should carry changes into the class bases first, with nothing to release there:\n%s", p.WorkflowText)
	}
	script := ApplyScript(plan)
	for _, want := range []string{
		"cub variant create class-rtx-pro-6000 sveltos-gpu-operator-base --stage bases --space-pattern template:sveltos-gpu-operator-class-rtx-pro-6000 --allow-exists --quiet",
		"if fresh sveltos-gpu-operator-class-rtx-pro-6000 gpu-operator; then\n  cub function set --space sveltos-gpu-operator-class-rtx-pro-6000 --unit gpu-operator --change-desc 'Class rtx-pro-6000 departs from the base: Deployment",
		`-- upsert-resource '[{"ResourceBody":"apiVersion: policy/v1\nkind: PodDisruptionBudget`,
		"policy/v1/PodDisruptionBudget gpu-operator/gpu-operator >/dev/null\n",
		"cub unit set-protection --space sveltos-gpu-operator-class-rtx-pro-6000 gpu-operator --protect apps/v1/Deployment:gpu-operator/gpu-operator:spec.replicas --protect 'apps/v1/Deployment:gpu-operator/gpu-operator:spec.template.spec.containers.?name=gpu-operator.env.?name=MIG_STRATEGY.value' --quiet",
		"cub variant create rtx-a sveltos-gpu-operator-class-rtx-pro-6000 --stage prod",
		"--space-label Role=deployment --space-label Cluster=rtx-a",
		"--component sveltos-gpu-operator --label Component=sveltos-gpu-operator --label Role=base",
		" bases\n",
		"stages_are sveltos-gpu-operator-base rollout bases,staging,prod",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("apply.sh should contain %q", want)
		}
	}
	if strings.Contains(script, "fresh sveltos-gpu-operator-class-h100 ") {
		t.Errorf("a class that is the base itself has nothing to depart in")
	}
	if strings.Index(script, "set-protection --space sveltos-gpu-operator-class-rtx-pro-6000") < strings.Index(script, "-- set-yq '(select(.kind == \"Deployment\"") {
		t.Errorf("a class protects its departures after making them")
	}
	if strings.Index(script, "/onboard-") < 0 || strings.Index(script, " bases\n") > strings.Index(script, " staging\n") {
		t.Errorf("a change should reach the class bases before any cluster")
	}
	text := RenderPlan(plan, true)
	if !strings.Contains(text, "one profile per accelerator: h100, rtx-pro-6000") || !strings.Contains(text, "differs from the base in Deployment gpu-operator/gpu-operator spec.replicas") {
		t.Errorf("the plan should say which classes it made and what they differ in:\n%s", text)
	}

	live := mustPlan(t, parse(t, gpuFamily(`, uid: "1"`)), Options{StageLabel: "env", Stages: []string{"staging", "prod"}, ClassLabel: "accelerator"})
	handover := HandoverScript(live)
	if !strings.Contains(handover, "k delete clusterprofile gpu-operator-h100 ") || !strings.Contains(handover, "k delete clusterprofile gpu-operator-rtx-pro-6000 ") {
		t.Errorf("the handover should hand over every live profile the component was made from")
	}
	if !strings.Contains(handover, "kubectl -n gpu-operator delete secret -l owner=helm,name=gpu-operator") {
		t.Errorf("the handover should say how to remove Helm's record of the release, which a helm uninstall would act on")
	}
}

func TestClassesThatDifferInObjects(t *testing.T) {
	// Kyverno renders a PodDisruptionBudget only above one replica, so a
	// class at 1 lacks an object the others have. The root is the class
	// whose objects every other class has; the others add theirs.
	fleet := mgmt + cluster("t", "projectsveltos", "class", "test") + cluster("p", "projectsveltos", "class", "prod") +
		"apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: kyverno-prod}\nspec:\n  clusterSelector: {matchLabels: {class: prod}}\n  helmCharts: [{repositoryURL: https://kyverno.github.io/kyverno, chartName: kyverno/kyverno, chartVersion: 3.8.1, releaseName: kyverno, releaseNamespace: kyverno, values: \"replicas: 3\"}]\n---\n" +
		"apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: kyverno-test}\nspec:\n  clusterSelector: {matchLabels: {class: test}}\n  helmCharts: [{repositoryURL: https://kyverno.github.io/kyverno, chartName: kyverno/kyverno, chartVersion: 3.8.1, releaseName: kyverno, releaseNamespace: kyverno, values: \"replicas: 1\"}]\n"
	plan := mustPlan(t, parse(t, fleet), Options{ClassLabel: "class"})
	if len(plan.Problems) > 0 {
		t.Fatalf("classes that differ in objects are classes: %v", plan.Problems)
	}
	p := plan.Profiles[0]
	for _, o := range p.Units[0].Objects {
		if o.Kind == "PodDisruptionBudget" {
			t.Errorf("the base holds what every class has, so no PodDisruptionBudget")
		}
	}
	var prod Class
	for _, c := range p.Classes {
		if c.Value == "prod" {
			prod = c
		}
		if c.Value == "test" && len(c.Departures) > 0 {
			t.Errorf("the class the root was rendered from departs in nothing: %v", c.Departures)
		}
	}
	if describeDepartures(prod.Departures) != "Deployment kyverno/kyverno spec.replicas, adds PodDisruptionBudget kyverno/kyverno" {
		t.Errorf("prod departs in its replicas and adds its PodDisruptionBudget: %s", describeDepartures(prod.Departures))
	}

	var root, class Unit
	root.Slug, class.Slug = "app", "app"
	root.Objects, _ = objectsOf([]byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a, namespace: n}\ndata: {k: v}\n---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: n}\n"))
	class.Objects, _ = objectsOf([]byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a, namespace: n}\ndata: {k: v}\n---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: b, namespace: n}\n"))
	if got := describeDepartures(departuresOf(root, class)); got != "adds ConfigMap n/b, removes ConfigMap n/c" {
		t.Errorf("a class adds the objects only it has and removes those only the root has: %s", got)
	}
}

func TestFieldChanges(t *testing.T) {
	var from, to map[string]any
	_ = yaml.Unmarshal([]byte(`spec:
  a: 1
  keep: x
  gone: y
  tolerations: [{key: gpu}]
  containers: [{name: c, image: "i:1", env: [{name: A, value: "1"}]}, {name: s, image: "s:1"}]
  labels: {app.kubernetes.io/version: "1"}
`), &from)
	_ = yaml.Unmarshal([]byte(`spec:
  a: 2
  keep: x
  tolerations: [{key: gpu}, {key: infra}]
  containers: [{name: c, image: "i:2", env: [{name: A, value: "2"}]}, {name: s, image: "s:1"}]
  labels: {app.kubernetes.io/version: "2"}
`), &to)
	got := map[string]string{}
	for _, fc := range fieldChanges(from, to, fieldPath{}) {
		got[fc.at.ch] = fmt.Sprintf("%s|%v|%v", fc.at.yq, fc.value, fc.removed)
	}
	want := map[string]string{
		"spec.a":                        ".spec.a|2|false",
		"spec.gone":                     ".spec.gone|<nil>|true",
		"spec.tolerations":              ".spec.tolerations|[map[key:gpu] map[key:infra]]|false",
		"spec.containers.?name=c.image": ".spec.containers[] | select(.name == \"c\") | .image|i:2|false",
		"spec.containers.?name=c.env.?name=A.value": ".spec.containers[] | select(.name == \"c\") | .env[] | select(.name == \"A\") | .value|2|false",
		"spec.labels.app~1kubernetes~1io/version":   ".spec.labels[\"app.kubernetes.io/version\"]|2|false",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("field changes:\n got %v\nwant %v", got, want)
	}
}

func TestJoiningCluster(t *testing.T) {
	base := mustPlan(t, exampleDocs(t), exampleOpts)
	docs := append(exampleDocs(t), parse(t, cluster("staging-us", "projectsveltos", "env", "staging")+cluster("prod-eu", "projectsveltos", "env", "prod", "region", "eu"))...)
	joined := mustPlan(t, docs, exampleOpts)
	orders := func(p *Plan) map[string]string {
		out := map[string]string{}
		for _, pr := range p.Profiles {
			out[pr.Name] = pr.ReleaseOrder
		}
		return out
	}
	if orders(joined)["kyverno"] == orders(base)["kyverno"] || orders(joined)["ingress-nginx"] != orders(base)["ingress-nginx"] {
		t.Errorf("a joining cluster should give its profiles a new release change order, and leave the others' unchanged")
	}
	n := 0
	for _, tg := range joined.Targets {
		if tg.Cluster == "prod-eu" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("a cluster given twice should be one cluster, the later description winning")
	}
}

func TestSavedProfilesReplanTheSameFleet(t *testing.T) {
	plan := mustPlan(t, exampleDocs(t), exampleOpts)
	dir := t.TempDir()
	if _, err := WriteApply(plan, dir); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(filepath.Join(dir, "profiles.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var clusters, maps []Doc
	for _, d := range exampleDocs(t) {
		if isClusterKind(d.Value) {
			clusters = append(clusters, d)
		}
		if str(d.Value["kind"]) == "ConfigMap" {
			maps = append(maps, d)
		}
	}
	again := mustPlan(t, append(append(parse(t, string(saved)), clusters...), maps...), exampleOpts)
	if again.Live {
		t.Errorf("the saved profiles.yaml should not read as live profiles")
	}
	for i := range plan.Profiles {
		if plan.Profiles[i].ReleaseOrder != again.Profiles[i].ReleaseOrder {
			t.Errorf("the saved profiles.yaml should plan the same fleet again")
		}
		a, _ := plan.Profiles[i].Units[0].Text()
		b, _ := again.Profiles[i].Units[0].Text()
		if !bytes.Equal(a, b) {
			t.Errorf("re-planning should render the same objects")
		}
	}
}

func TestLiveProfiles(t *testing.T) {
	list := `apiVersion: v1
kind: List
items:
- {apiVersion: lib.projectsveltos.io/v1beta1, kind: SveltosCluster, metadata: {name: mgmt, namespace: mgmt}}
- {apiVersion: lib.projectsveltos.io/v1beta1, kind: SveltosCluster, metadata: {name: a, namespace: projectsveltos, labels: {env: prod}}}
- apiVersion: config.projectsveltos.io/v1beta1
  kind: ClusterProfile
  metadata: {name: p, uid: "1", resourceVersion: "7"}
  spec:
    clusterSelector: {matchLabels: {env: prod}}
    helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/p, chartVersion: 1.0.0, releaseName: p, releaseNamespace: p}]
`
	plan := mustPlan(t, parse(t, list), Options{})
	if len(plan.Profiles) != 1 || len(plan.Profiles[0].Variants) != 1 || !plan.Live {
		t.Fatalf("a kubectl List should flatten, and a profile with a uid is live")
	}
	if !strings.Contains(RenderPlan(plan, true), "handover.sh") || !strings.Contains(RenderPlan(plan, true), "If your profiles are live") {
		t.Errorf("a live fleet's plan should point at handover.sh and its guide")
	}
	handover := HandoverScript(plan)
	if !(strings.Index(handover, `LeavePolicies`) > 0 && strings.Index(handover, "LeavePolicies") < strings.Index(handover, "k delete clusterprofile p ")) {
		t.Errorf("the handover should set LeavePolicies before deleting the live profile, or the add-ons are uninstalled first")
	}
	if !(strings.Index(handover, "k delete clusterprofile p ") < strings.Index(handover, "k apply -f management/p.yaml")) {
		t.Errorf("the handover applies the delivery profiles after the live profile has left, so no object has two profiles managing it:\n%s", handover)
	}
	if !strings.Contains(handover, "found secret -n projectsveltos confighub-sveltos-targets || fail") {
		t.Errorf("the handover checks that apply.sh has run before anything leaves")
	}
	if script := ApplyScript(plan); strings.Contains(script, "k apply -f management/p.yaml") {
		t.Errorf("apply.sh leaves a live profile's delivery profiles to handover.sh")
	}
}

func TestRecordedMatchesAndSkips(t *testing.T) {
	recorded := mgmt + cluster("a", "projectsveltos", "env", "prod") + cluster("b", "projectsveltos", "env", "prod") + `apiVersion: config.projectsveltos.io/v1beta1
kind: ClusterProfile
metadata: {name: p, uid: "1"}
spec:
  clusterSelector: {matchLabels: {env: prod}}
  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/p, chartVersion: 1.0.0, releaseName: p, releaseNamespace: p}]
status:
  matchingClusters: [{apiVersion: lib.projectsveltos.io/v1beta1, kind: SveltosCluster, namespace: projectsveltos, name: a}]
`
	plan := mustPlan(t, parse(t, recorded), Options{})
	if len(plan.Profiles[0].Variants) != 1 || plan.Profiles[0].Variants[0].Cluster != "a" || !strings.Contains(strings.Join(plan.Notes, " "), "projectsveltos/b") {
		t.Errorf("a live profile should follow Sveltos's own record of the clusters it reaches, and say where its selector disagrees")
	}

	skips := mgmt + cluster("a", "projectsveltos", "env", "prod") + `apiVersion: config.projectsveltos.io/v1beta1
kind: ClusterProfile
metadata: {name: e, ownerReferences: [{kind: EventTrigger, name: t}]}
spec: {clusterSelector: {matchLabels: {env: prod}}}
---
apiVersion: config.projectsveltos.io/v1beta1
kind: ClusterProfile
metadata: {name: s}
spec: {setRefs: [prod-set]}
---
apiVersion: config.projectsveltos.io/v1beta1
kind: ClusterProfile
metadata: {name: empty}
spec: {clusterSelector: {}}
---
apiVersion: config.projectsveltos.io/v1beta1
kind: ClusterProfile
metadata:
  name: confighub-sveltos-p-a
spec:
  clusterRefs: [{kind: SveltosCluster, namespace: mgmt, name: mgmt}]
  policyRefs: [{deploymentType: Remote, remoteURL: {url: "oci://oci.hub.confighub.com/space/sveltos-p-a:latest"}}]
---
apiVersion: config.projectsveltos.io/v1beta1
kind: ClusterProfile
metadata:
  name: p-a
  annotations: {confighub.com/origin: "{}"}
spec:
  clusterRefs: [{kind: SveltosCluster, namespace: projectsveltos, name: a}]
`
	plan = mustPlan(t, parse(t, skips), Options{})
	reasons := map[string]string{}
	for _, s := range plan.Skipped {
		reasons[s.Name] = s.Reason
	}
	if !strings.Contains(reasons["e"], "event framework") || !strings.Contains(reasons["s"], "ClusterSets") || !strings.Contains(reasons["empty"], "empty clusterSelector") {
		t.Errorf("event-made, ClusterSet and empty-selector profiles should be left out with their reasons: %v", reasons)
	}
	if len(plan.Profiles) != 0 || !strings.Contains(strings.Join(plan.Notes, " "), "confighub-sveltos-p-a, p-a") {
		t.Errorf("profiles ConfigHub already delivers should be left out, not onboarded twice: %v", plan.Notes)
	}
}

func TestProblemsAndOptions(t *testing.T) {
	onProd := "  clusterSelector: {matchLabels: {env: prod}}"
	noMgmt := mustPlan(t, parse(t, cluster("a", "projectsveltos", "env", "prod")+profile("p", onProd)), Options{})
	if !strings.Contains(strings.Join(noMgmt.Problems, " "), "no management cluster") {
		t.Errorf("a plan without a management cluster should say so")
	}
	badStage := mustPlan(t, parse(t, mgmt+cluster("a", "projectsveltos", "env", "qa")+profile("p", "  clusterSelector: {matchLabels: {env: qa}}")), Options{StageLabel: "env", Stages: []string{"prod"}})
	if !strings.Contains(strings.Join(badStage.Problems, " "), `its env label is "qa"`) {
		t.Errorf("a cluster outside the stages should be named: %v", badStage.Problems)
	}
	if _, err := WriteApply(badStage, t.TempDir()); err == nil {
		t.Errorf("apply should refuse a plan with problems")
	}
	two := mgmt + cluster("a", "projectsveltos", "env", "prod") + profile("p", onProd) + profile("q", onProd)
	only := mustPlan(t, parse(t, two), Options{Profiles: []string{"q"}})
	if len(only.Profiles) != 1 || only.Profiles[0].Name != "q" {
		t.Errorf("--profiles should onboard only the named profiles")
	}
	unknown := mustPlan(t, parse(t, two), Options{Profiles: []string{"nope"}})
	if !strings.Contains(strings.Join(unknown.Problems, " "), "--profiles names nope") {
		t.Errorf("--profiles naming a missing profile should say so")
	}
	deps := mustPlan(t, parse(t, mgmt+cluster("a", "projectsveltos", "env", "prod")+profile("cert-manager", onProd)+profile("app", onProd+"\n  dependsOn: [cert-manager]")), Options{})
	for _, p := range deps.Profiles {
		if p.Name == "app" {
			if v := p.Variants[0]; v.DependsOn[0] != "cert-manager-a" {
				t.Errorf("dependsOn should name the dependency's delivery profile for the same cluster: %v", v.DependsOn)
			}
		}
	}
	unmet := mustPlan(t, parse(t, mgmt+cluster("a", "projectsveltos", "env", "prod")+profile("app", onProd+"\n  dependsOn: [missing]")), Options{})
	if !strings.Contains(strings.Join(unmet.Problems, " "), "depends on missing") {
		t.Errorf("a dependency the input does not onboard should be named")
	}
	capi := mustPlan(t, parse(t, mgmt+"apiVersion: cluster.x-k8s.io/v1beta1\nkind: Cluster\nmetadata: {name: c1, namespace: fleet, labels: {gpu: \"true\"}}\n---\n"+profile("gpu-operator", "  clusterSelector: {matchLabels: {gpu: \"true\"}}")), Options{})
	ref := capi.Profiles[0].Variants[0].ClusterRef
	if ref.Kind != "Cluster" || ref.APIVersion != "cluster.x-k8s.io/v1beta1" || ref.Namespace != "fleet" {
		t.Errorf("a Cluster API cluster should be addressed as its Cluster: %+v", ref)
	}
	twins := mustPlan(t, parse(t, mgmt+cluster("a", "team-1", "env", "prod")+cluster("a", "team-2", "env", "prod")+profile("p", onProd)), Options{})
	var targets []string
	for _, v := range twins.Profiles[0].Variants {
		targets = append(targets, v.Target)
	}
	if strings.Join(targets, ",") != "team-1-a,team-2-a" {
		t.Errorf("two clusters of one name should keep their namespaces in their Targets: %v", targets)
	}
	clash := mustPlan(t, parse(t, mgmt+cluster("a", "projectsveltos", "env", "prod")+profile("p", onProd)+profile("p-a", "  clusterRefs: [{kind: SveltosCluster, namespace: projectsveltos, name: a}]")), Options{Profiles: []string{"p"}})
	if !strings.Contains(strings.Join(clash.Problems, " "), "would be named p-a, which is already the name of one of your profiles") {
		t.Errorf("a delivery profile must not replace a profile the fleet already has: %v", clash.Problems)
	}
}

func TestKeptHooks(t *testing.T) {
	// ingress-nginx's jobs that make its webhook certificate are hooks Helm
	// runs at install, and the chart gives them a TTL of 0: they delete
	// themselves when they finish.
	kept := func(c Chart) (Rendering, error) {
		out := "# Unit: certgen\napiVersion: batch/v1\nkind: Job\nmetadata:\n  name: certgen\n  namespace: n\n  annotations:\n    helm.sh/hook: pre-install,pre-upgrade\nspec:\n  ttlSecondsAfterFinished: 0\n  template:\n    spec:\n      containers:\n        - {name: c, image: \"i:1\"}\n"
		if strings.Contains(c.Values, "tests") {
			out += "---\napiVersion: v1\nkind: Pod\nmetadata:\n  name: smoke\n  namespace: n\n  annotations:\n    helm.sh/hook: test\n"
		}
		return Rendering{Stdout: []byte(out)}, nil
	}
	fleet := func(values string) []Doc {
		return parse(t, mgmt+cluster("a", "projectsveltos", "env", "prod")+"apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: ingress}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/ingress, chartVersion: 1.0.0, releaseName: ingress, releaseNamespace: ingress, values: \""+values+"\"}]\n")
	}
	plan := mustPlan(t, fleet("a: 1"), Options{IncludeHooks: []string{"ingress"}, Render: kept})
	text, _ := plan.Profiles[0].Units[0].Text()
	rendering, _ := kept(Chart{Values: "a: 1"})
	if len(plan.Problems) > 0 || string(text) != string(rendering.Stdout) {
		t.Errorf("a chart whose hooks are kept is held exactly as cub helm template printed it, TTL and all:\n%s\n%v", text, plan.Problems)
	}
	if script := ApplyScript(plan); !strings.Contains(script, "--include-crds -f ingress/ingress.values.yaml\n") {
		t.Errorf("apply.sh records the plain render, so the next version is rendered the same way:\n%s", script)
	}
	dp, _ := EncodeYAML(plan.Management.ByProfile[0].Profiles[0])
	if !strings.Contains(string(dp), "annotationSelector: helm.sh/hook") || !strings.Contains(string(dp), "path: /metadata/annotations/projectsveltos.io~1driftDetectionIgnore") {
		t.Errorf("the delivery profile marks the hooks as Sveltos does for Helm, so a Job that deletes itself is not recreated as drift:\n%s", dp)
	}
	without := mustPlan(t, fleet("a: 1"), Options{Render: fake})
	if dp, _ := EncodeYAML(without.Management.ByProfile[0].Profiles[0]); strings.Contains(string(dp), "patches") {
		t.Errorf("a profile with no kept hooks gets no patch:\n%s", dp)
	}
	tests := mustPlan(t, fleet("tests: true"), Options{IncludeHooks: []string{"ingress"}, Render: kept})
	if !strings.Contains(strings.Join(tests.Problems, " "), "Helm hooks that are not for install (Pod smoke)") {
		t.Errorf("a test or delete hook kept as a plain object would run at install, so it is a problem: %v", tests.Problems)
	}
}
func TestHandoverHandsDependentsOverFirst(t *testing.T) {
	live := func(name, extra string) string {
		return "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: " + name + ", uid: \"" + name + "\"}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}" + extra +
			"\n  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/" + name + ", chartVersion: 1.0.0, releaseName: " + name + ", releaseNamespace: " + name + "}]\n---\n"
	}
	fleet := mgmt + cluster("a", "projectsveltos", "env", "prod") + live("kyverno", "") + live("kyverno-policies", "\n  dependsOn: [kyverno]")
	handover := HandoverScript(mustPlan(t, parse(t, fleet), Options{}))
	if strings.Index(handover, "k delete clusterprofile kyverno-policies ") > strings.Index(handover, "k delete clusterprofile kyverno ") {
		t.Errorf("Sveltos holds a profile's deletion while another depends on it, so the dependent is handed over first:\n%s", handover)
	}
	// Going back, the dependent delivery profile goes first too.
	rollback := RollbackScript(mustPlan(t, parse(t, fleet), Options{}))
	dependent, dependency := strings.Index(rollback, "k delete clusterprofile kyverno-policies-a "), strings.Index(rollback, "k delete clusterprofile kyverno-a ")
	if dependent < 0 || dependency < 0 || dependent > dependency {
		t.Errorf("rollback.sh deletes the dependent delivery profile before the one it depends on:\n%s", rollback)
	}
}

// liveFleet is a live profile as kubectl exports it: installing one chart and
// the policies of one ConfigMap, reaching clusters a and b.
const liveFleet = `apiVersion: v1
kind: List
items:
- {apiVersion: lib.projectsveltos.io/v1beta1, kind: SveltosCluster, metadata: {name: mgmt, namespace: mgmt}}
- {apiVersion: lib.projectsveltos.io/v1beta1, kind: SveltosCluster, metadata: {name: a, namespace: projectsveltos, labels: {env: prod}}}
- {apiVersion: lib.projectsveltos.io/v1beta1, kind: SveltosCluster, metadata: {name: b, namespace: projectsveltos, labels: {env: prod}}}
- apiVersion: v1
  kind: ConfigMap
  metadata: {name: policies, namespace: default, resourceVersion: "41"}
  data: {policy.yaml: "apiVersion: kyverno.io/v1\nkind: ClusterPolicy\nmetadata: {name: no-latest}\n"}
- apiVersion: config.projectsveltos.io/v1beta1
  kind: ClusterProfile
  metadata: {name: p, uid: u-1, generation: 3}
  spec:
    clusterSelector: {matchLabels: {env: prod}}
    helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/p, chartVersion: 1.0.0, releaseName: p, releaseNamespace: p}]
    policyRefs: [{kind: ConfigMap, namespace: default, name: policies}]
  status:
    matchingClusters:
    - {apiVersion: lib.projectsveltos.io/v1beta1, kind: SveltosCluster, namespace: projectsveltos, name: a}
    - {apiVersion: lib.projectsveltos.io/v1beta1, kind: SveltosCluster, namespace: projectsveltos, name: b}
`

// The handover must not swap in what ConfigHub holds when the live profile
// or its policies changed after the export: the delivery profiles would
// change the clusters to match an older plan. This runs handover.sh itself
// against a stand-in kubectl, so it tests what the checks do, not their text.
func TestHandoverStopsWhenWhatIsLiveHasChanged(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("needs bash")
	}
	plan := mustPlan(t, parse(t, liveFleet), Options{})
	if len(plan.Problems) > 0 {
		t.Fatalf("problems: %v", plan.Problems)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	kubectl := `#!/usr/bin/env bash
args="$*"
case "$args" in
  *"get secret"*) echo secret/s ;;
  *"get clusterprofile p --ignore-not-found -o name") [ "$PROFILE_NOW" != unreadable ] || exit 1; [ -z "$PROFILE_NOW" ] || echo clusterprofile.config.projectsveltos.io/p ;;
  *"get configmap -n default policies --ignore-not-found -o name") [ -z "$POLICIES_NOW" ] || echo configmap/policies ;;
  *"get clusterprofile p -o yaml"*) [ -n "$PROFILE_NOW" ] || exit 1; printf 'apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata:\n  creationTimestamp: "2026-12-08T09:00:00Z"\n  generation: 3\n  name: p\n  resourceVersion: "77"\n  uid: u-1\nspec:\n  stopMatchingBehavior: %s\nstatus:\n  matchingClusters: []\n' "${PROFILE_NOW##* }" ;;
  *"get configmap policies -n default -o yaml"*) printf 'apiVersion: v1\ndata:\n  p.yaml: x\n  uid: a key named like a server field\nkind: ConfigMap\nmetadata:\n  name: policies\n  namespace: default\n  resourceVersion: "41"\n' ;;
  *"get clustersummary"*) printf 'Sveltos:projectsveltos/a=LeavePolicies\nSveltos:projectsveltos/b=LeavePolicies\n' ;;
  *"get clusterprofile"*'{.kind}:{.namespace}'*) printf 'SveltosCluster:projectsveltos/a\nSveltosCluster:projectsveltos/b\n' ;;
  *"get clusterprofile"*uid*) [ -n "$PROFILE_NOW" ] || exit 1; printf '%s' "$PROFILE_NOW" ;;
  *"get clusterprofile"*matchingClusters*) [ -n "$PROFILE_NOW" ] || exit 1; printf '%b' "$CLUSTERS_NOW" ;;
  *"get clusterprofile"*) [ -n "$PROFILE_NOW" ] || exit 1 ;;
  *"get configmap"*) printf '%s' "$POLICIES_NOW" ;;
  *) echo "$args" >> "$LOG" ;;
esac
`
	// cub sveltos compare, reading Helm's record on the cluster, stands in
	// too, and cub release list counts the releases that hold units.
	cub := `#!/usr/bin/env bash
if [ "$1 $2" = "release list" ]; then [ "$RELEASES" != unreadable ] || exit 1; echo "${RELEASES:-1}"; exit 0; fi
[ "$1 $2" = "sveltos compare" ] || exit 1
echo "${COMPARED:-a p: ConfigHub releases what Helm installed}"
[ -z "$COMPARED" ]
`
	for name, text := range map[string]string{"kubectl": kubectl, "sleep": "#!/bin/sh\nexit 0\n", "cub": cub} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(dir, "handover.sh")
	if err := os.WriteFile(script, []byte(HandoverScript(plan)), 0o755); err != nil {
		t.Fatal(err)
	}
	both := `SveltosCluster/projectsveltos/a\nSveltosCluster/projectsveltos/b\n`
	for _, c := range []struct {
		name, profile, clusters, policies string
		stops                             string
		compared, accept                  string
		releases                          string
	}{
		{"as exported", "u-1 3 WithdrawPolicies", both, "41", "", "", "", ""},
		{"rendering other than Helm installed", "u-1 3 WithdrawPolicies", both, "41", "is not shown to be what Helm installed", "a p: ConfigHub releases something other than what Helm installed", "", ""},
		{"differences accepted", "u-1 3 WithdrawPolicies", both, "41", "", "a p: ConfigHub releases something other than what Helm installed", "yes", ""},
		{"a run that stopped after LeavePolicies", "u-1 4 LeavePolicies", both, "41", "", "", "", ""},
		{"already handed over", "", both, "41", "", "", "", ""},
		{"changed since the export", "u-1 4 WithdrawPolicies", both, "41", "p has changed since you exported it (generation 3, now 4)", "", "", ""},
		{"deleted and made again", "u-2 1 WithdrawPolicies", both, "41", "p is not the profile you exported", "", "", ""},
		{"reaching other clusters", "u-1 3 WithdrawPolicies", `SveltosCluster/projectsveltos/a\n`, "41", "p reaches SveltosCluster/projectsveltos/a now", "", "", ""},
		{"policies edited", "u-1 3 WithdrawPolicies", both, "42", "ConfigMap default/policies has changed since you exported it", "", "", ""},
		{"policies deleted", "u-1 3 WithdrawPolicies", both, "", "ConfigMap default/policies is gone", "", "", ""},
		// A read that fails is not taken for a profile already gone.
		{"the cluster cannot be read", "unreadable", both, "41", "kubectl get clusterprofile p failed, so the script stops here", "", "", ""},
		// A variant whose only release holds no units, the one ConfigHub
		// v0.11.33 makes with the Space, would get a delivery profile that
		// delivers nothing: accepting differences does not pass over it.
		{"a variant with no release that holds units", "u-1 3 WithdrawPolicies", both, "41", "has no release that holds its units", "", "yes", "0"},
		{"releases that cannot be read", "u-1 3 WithdrawPolicies", both, "41", "could not read sveltos-p-a's releases", "", "yes", "unreadable"},
	} {
		log := filepath.Join(dir, c.name+".log")
		before, _ := os.ReadFile(filepath.Join(dir, "handover-state", "handover.log"))
		cmd := exec.Command("bash", script)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "LOG="+log,
			"PROFILE_NOW="+c.profile, "CLUSTERS_NOW="+c.clusters, "POLICIES_NOW="+c.policies, "COMPARED="+c.compared, "ACCEPT_DIFFERENCES="+c.accept, "SVELTOS=", "RELEASES="+c.releases)
		out, err := cmd.CombinedOutput()
		changed, _ := os.ReadFile(log)
		if c.stops == "" {
			if err != nil || !strings.Contains(string(changed), "apply -f management/p.yaml") {
				t.Errorf("%s: the handover should go ahead (err %v):\n%s\nkubectl changed:\n%s", c.name, err, out, changed)
			}
			logged, _ := os.ReadFile(filepath.Join(dir, "handover-state", "handover.log"))
			if !strings.Contains(string(logged[len(before):]), "applied the delivery profiles in management/p.yaml") {
				t.Errorf("%s: each step is logged:\n%s", c.name, logged)
			}
			if c.profile == "" {
				// The copies here are from earlier runs: this one saves none.
				if strings.Contains(string(changed), "delete clusterprofile") || strings.Contains(string(logged[len(before):]), "clusterprofile p: saved") {
					t.Errorf("%s: a profile already gone is neither saved nor deleted again:\n%s", c.name, logged[len(before):])
				}
				continue
			}
			// The profile and its policies are saved, as they were before
			// the first run changed anything, without what the server sets.
			saved, _ := os.ReadFile(filepath.Join(dir, "handover-state", "clusterprofile_p.yaml"))
			if !strings.Contains(string(saved), "stopMatchingBehavior: WithdrawPolicies") || strings.Contains(string(saved), "uid:") ||
				strings.Contains(string(saved), "resourceVersion") || strings.Contains(string(saved), "status:") || strings.Contains(string(saved), "generation") {
				t.Errorf("%s: the live profile is saved as it was, to apply again:\n%s", c.name, saved)
			}
			policies, _ := os.ReadFile(filepath.Join(dir, "handover-state", "configmap_default_policies.yaml"))
			if !strings.Contains(string(policies), "p.yaml: x") || !strings.Contains(string(policies), "uid: a key") || strings.Contains(string(policies), "resourceVersion") {
				t.Errorf("%s: the policies are saved too:\n%s", c.name, policies)
			}
			if from, _ := os.ReadFile(filepath.Join(dir, "handover-state", "clusterprofile_p.yaml.from")); string(from) != "u-1 3\n" {
				t.Errorf("%s: the copy says which profile, at which generation, it was made from: %q", c.name, from)
			}
			continue
		}
		if err == nil || !strings.Contains(string(out), c.stops) {
			t.Errorf("%s: the handover should stop with %q (err %v):\n%s", c.name, c.stops, err, out)
		}
		if len(changed) > 0 {
			t.Errorf("%s: the handover changed something before it stopped:\n%s", c.name, changed)
		}
	}
}

// A copy saved by an earlier handover is replaced unless it is of this very
// profile, made before a run that stopped part-way set it to LeavePolicies.
func TestHandoverKeepsOnlyACopyFromBeforeItsOwnChange(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("needs bash")
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "handover-state")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "set -euo pipefail\ncd " + dir + "\nk() { case \"$*\" in *jsonpath*) echo \"$NOW\" ;; *) printf 'kind: ClusterProfile\\nspec: {now: 1}\\n' ;; esac; }\nfail() { echo \"$*\" >&2; exit 1; }\n" + strings.Join(stateHelpers, "\n") + "\nsave_profile p\n"
	for _, c := range []struct {
		name, from, now string
		kept            bool
	}{
		{"another profile of that name", "u-1 3", "u-2 1 WithdrawPolicies", false},
		{"this profile, untouched", "u-2 1", "u-2 1 WithdrawPolicies", true},
		{"this profile, set to LeavePolicies by a run that stopped", "u-2 1", "u-2 2 LeavePolicies", true},
		{"this profile, edited since", "u-2 1", "u-2 3 WithdrawPolicies", false},
	} {
		os.WriteFile(filepath.Join(state, "clusterprofile_p.yaml"), []byte("kind: ClusterProfile\nspec: {before: 1}\n"), 0o644)
		os.WriteFile(filepath.Join(state, "clusterprofile_p.yaml.from"), []byte(c.from+"\n"), 0o644)
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = append(os.Environ(), "NOW="+c.now)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", c.name, err, out)
		}
		saved, _ := os.ReadFile(filepath.Join(state, "clusterprofile_p.yaml"))
		if kept := strings.Contains(string(saved), "before: 1"); kept != c.kept {
			t.Errorf("%s: kept %v, want %v:\n%s", c.name, kept, c.kept, saved)
		}
	}
}

// rollback.sh hands back the way handover.sh handed over: every delivery
// profile steps aside (LeavePolicies, then deleted) before any saved live
// profile is applied, so no object has two profiles managing it. It puts back
// policies that are gone. This runs it against a stand-in kubectl.
func TestRollbackHandsBackFromWhatHandoverSaved(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("needs bash")
	}
	plan := mustPlan(t, parse(t, liveFleet), Options{})
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(filepath.Join(dir, "handover-state"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	kubectl := `#!/usr/bin/env bash
args="$*"
case "$args" in
  *"get clusterprofile p-a"*matchingClusters*) [ -z "$MATCHED_FAIL" ] || exit 1; [ -n "$DELIVERING" ] && printf '%s\n' $MATCHED ;;
  *"get clusterprofile p-b"*matchingClusters*) ;;
  *"get clusterprofile p-"*"--ignore-not-found -o name") [ -z "$READ_FAILS" ] || exit 1; [ -z "$DELIVERING" ] || echo clusterprofile/x ;;
  *"get clusterprofile p --ignore-not-found -o name") [ ! -f "$LOG.p-live" ] && [ -z "$P_NOW" ] || echo clusterprofile/p ;;
  *"get clusterprofile p -o jsonpath"*) printf '%s' "$P_NOW" ;;
  *"get clustersummary"*) [ -z "$SUMMARIES_FAIL" ] || exit 1; printf '%s\n' ${SUMMARIES:-Sveltos:projectsveltos/a=LeavePolicies} ;;
  *"get -f handover-state/configmap"*) ;;
  *"apply -f handover-state/clusterprofile_p.yaml"*) echo "$args" >> "$LOG"; touch "$LOG.p-live" ;;
  *) echo "$args" >> "$LOG" ;;
esac
`
	for name, text := range map[string]string{"kubectl": kubectl, "sleep": "#!/bin/sh\nexit 0\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(dir, "rollback.sh")
	if err := os.WriteFile(script, []byte(RollbackScript(plan)), 0o755); err != nil {
		t.Fatal(err)
	}
	summaries, summariesFail, matched, matchedFail, readFails, pNow := "", "", "", "", "", ""
	run := func(delivering string) (string, string, error) {
		log := filepath.Join(dir, "kubectl.log")
		os.Remove(log)
		cmd := exec.Command("bash", script)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "LOG="+log, "DELIVERING="+delivering, "SUMMARIES="+summaries, "SUMMARIES_FAIL="+summariesFail, "MATCHED="+matched, "MATCHED_FAIL="+matchedFail, "READ_FAILS="+readFails, "P_NOW="+pNow)
		out, err := cmd.CombinedOutput()
		changed, _ := os.ReadFile(log)
		return string(out), string(changed), err
	}

	// Without the saved profile, and with the live one gone, there is
	// nothing to go back to: it stops before changing anything.
	out, changed, err := run("yes")
	if err == nil || !strings.Contains(out, "handover-state/clusterprofile_p.yaml is not here") || changed != "" {
		t.Errorf("with nothing saved, rollback.sh stops first (err %v):\n%s\nkubectl changed:\n%s", err, out, changed)
	}

	save := func() {
		for name, text := range map[string]string{"clusterprofile_p.yaml": "kind: ClusterProfile\n", "clusterprofile_p.yaml.from": "u-1 3\n", "configmap_default_policies.yaml": "kind: ConfigMap\n"} {
			if err := os.WriteFile(filepath.Join(dir, "handover-state", name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	save()
	// Until Sveltos has taken up LeavePolicies on every cluster the profile
	// matches, each in that cluster's own ClusterSummary, nothing is deleted.
	a, b := "SveltosCluster:projectsveltos/a", "SveltosCluster:projectsveltos/a "+"SveltosCluster:projectsveltos/b"
	for _, c := range []struct{ summaries, fails, matched, says string }{
		{"Sveltos:projectsveltos/a=LeavePolicies Sveltos:projectsveltos/b=WithdrawPolicies", "", b, "(still waiting on Sveltos:projectsveltos/b)"},
		{"Sveltos:projectsveltos/a=", "", a, "(still waiting on Sveltos:projectsveltos/a)"},
		{"Sveltos:projectsveltos/a=LeavePolicies", "", b, "(still waiting on Sveltos:projectsveltos/b)"},
		// As many summaries as clusters, but one is of a cluster the
		// profile no longer matches.
		{"Sveltos:projectsveltos/a=LeavePolicies Sveltos:projectsveltos/c=LeavePolicies", "", b, "(still waiting on Sveltos:projectsveltos/b)"},
		// A summary of another kind of cluster with the same name.
		{"Capi:projectsveltos/a=LeavePolicies", "", a, "(still waiting on Sveltos:projectsveltos/a)"},
		{"Sveltos:projectsveltos/a=LeavePolicies", "", "Cluster:projectsveltos/a", "(still waiting on Capi:projectsveltos/a)"},
		{"", "summaries", a, "could not read p-a's ClusterSummaries, so it is not deleted"},
		{"", "profile", a, "could not read p-a, so it is not deleted"},
		// A read that fails is not taken for a delivery profile already gone.
		{"", "read", a, "kubectl get clusterprofile p-a failed, so the script stops here"},
	} {
		summaries, matched = c.summaries, c.matched
		summariesFail, matchedFail, readFails = map[bool]string{true: "yes"}[c.fails == "summaries"], map[bool]string{true: "yes"}[c.fails == "profile"], map[bool]string{true: "yes"}[c.fails == "read"]
		out, changed, err = run("yes")
		if err == nil || !strings.Contains(out, c.says) || strings.Contains(changed, "delete") || strings.Contains(changed, "apply") {
			t.Errorf("summaries %q, matched %q, failing %q: nothing is deleted (err %v):\n%s\nkubectl changed:\n%s", c.summaries, c.matched, c.fails, err, out, changed)
		}
	}
	summaries, summariesFail, matched, matchedFail, readFails = "", "", a, "", ""
	// A live profile is overwritten with its copy only if it is the very
	// profile saved, changed by nothing but handover.sh's LeavePolicies.
	for _, c := range []struct{ now, says string }{
		{"u-1 5 WithdrawPolicies", "p is live, and has changed since handover.sh saved it (generation 3, now 5)"},
		{"u-1 4 WithdrawPolicies", "p is live, and has changed since handover.sh saved it (generation 3, now 4)"},
		{"u-2 1 WithdrawPolicies", "p is live, and is not the profile handover.sh saved"},
	} {
		pNow = c.now
		out, changed, err = run("yes")
		if err == nil || !strings.Contains(out, c.says) || changed != "" {
			t.Errorf("live profile %q: rollback.sh stops before changing anything (err %v):\n%s\nkubectl changed:\n%s", c.now, err, out, changed)
		}
	}
	pNow = ""
	// p-a reaches a CAPI cluster here: its summary says Capi where the
	// profile says Cluster. (The handover test goes through SveltosClusters.)
	summaries, matched = "Capi:projectsveltos/a=LeavePolicies", "Cluster:projectsveltos/a"
	out, changed, err = run("yes")
	want := []string{
		`patch clusterprofile p-a --type merge -p {"spec":{"stopMatchingBehavior":"LeavePolicies"}}`,
		`patch clusterprofile p-b --type merge -p {"spec":{"stopMatchingBehavior":"LeavePolicies"}}`,
		"delete clusterprofile p-a --wait=true --timeout=5m",
		"delete clusterprofile p-b --wait=true --timeout=5m",
		"create -f handover-state/configmap_default_policies.yaml",
		"apply -f handover-state/clusterprofile_p.yaml",
	}
	if err != nil || strings.TrimSpace(changed) != strings.Join(want, "\n") {
		t.Errorf("the delivery profiles step aside, then the policies and the live profile come back (err %v):\n%s\nkubectl changed:\n%s", err, out, changed)
	}
	logged, _ := os.ReadFile(filepath.Join(dir, "handover-state", "handover.log"))
	if !strings.Contains(string(logged), "rollback: p-a: deleted, leaving everything it deployed in place") || !strings.Contains(string(logged), "rollback: applied p as handover.sh saved it") {
		t.Errorf("each step is logged:\n%s", logged)
	}
	// The copies applied are set aside, so a second run neither deletes
	// nor applies anything: the live profile is live.
	if aside, _ := filepath.Glob(filepath.Join(dir, "handover-state", "rolled-back-*", "*")); len(aside) != 3 {
		t.Errorf("the profile, its .from and the ConfigMap are set aside: %v", aside)
	}
	out, changed, err = run("")
	if err != nil || changed != "" || !strings.Contains(out, "p was not handed over: it is still live") {
		t.Errorf("a second run changes nothing (err %v):\n%s\nkubectl changed:\n%s", err, out, changed)
	}

	// A handover that stopped after setting LeavePolicies leaves the live
	// profile one generation on: its copy, saved before, is applied over it.
	save()
	pNow = "u-1 4 LeavePolicies"
	out, changed, err = run("")
	pNow = ""
	if err != nil || !strings.Contains(changed, "apply -f handover-state/clusterprofile_p.yaml") {
		t.Errorf("the copy is applied over the profile handover.sh set to LeavePolicies (err %v):\n%s\nkubectl changed:\n%s", err, out, changed)
	}

	// With the management record delivered from ConfigHub, its root profile
	// would apply the delivery profiles again: rollback.sh stops first.
	record := mustPlan(t, parse(t, liveFleet), Options{ManagementRelease: true})
	if err := os.WriteFile(script, []byte(RollbackScript(record)), 0o755); err != nil {
		t.Fatal(err)
	}
	out, changed, err = run("yes")
	if err == nil || !strings.Contains(out, "its root profile would apply them again") || changed != "" {
		t.Errorf("with a management release, rollback.sh stops before changing anything (err %v):\n%s\n%s", err, out, changed)
	}
}

// A chart ConfigHub renders must be the chart Sveltos installed: an exact
// version from a Helm or OCI repository.
func TestChartVersionsMustBeExact(t *testing.T) {
	for _, c := range []struct {
		repo, version string
		problem       string
	}{
		{"https://charts.example.com", "1.0.0", ""},
		{"https://charts.example.com", "v26.3.1", ""},
		{"oci://registry.example/charts", "1.2.3-rc.1", ""},
		{"https://charts.example.com", "1.0.x", `at "1.0.x", which is not one exact version`},
		{"https://charts.example.com", "^1.0.0", `at "^1.0.0", which is not one exact version`},
		{"https://charts.example.com", "1.0", `at "1.0", which is not one exact version`},
		{"https://charts.example.com", "", `at "", which is not one exact version`},
		{"gitrepository://flux-system/flux-system/charts/p", "", "from a Flux source, gitrepository://flux-system/flux-system/charts/p"},
		{"ocirepository://flux-system/charts/p", "1.0.0", "from a Flux source"},
	} {
		fleet := mgmt + cluster("a", "projectsveltos", "env", "prod") +
			"apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: p}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n" +
			"  helmCharts: [{repositoryURL: \"" + c.repo + "\", chartName: example/p, chartVersion: \"" + c.version + "\", releaseName: p, releaseNamespace: p}]\n"
		plan := mustPlan(t, parse(t, fleet), Options{})
		got := strings.Join(plan.Problems, "\n")
		if c.problem == "" && got != "" {
			t.Errorf("%s at %q is one exact chart, but: %s", c.repo, c.version, got)
		}
		if c.problem != "" && !strings.Contains(got, c.problem) {
			t.Errorf("%s at %q should be a problem saying %q, got: %q", c.repo, c.version, c.problem, got)
		}
	}
}

// A profile something else makes or applies comes back after the handover
// deletes it, and competes with the delivery profiles.
func TestProfilesSomethingElseApplies(t *testing.T) {
	owned := mgmt + cluster("a", "projectsveltos", "env", "prod") +
		"apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata:\n  name: p-staging\n  ownerReferences: [{apiVersion: config.projectsveltos.io/v1beta1, kind: ClusterPromotion, name: p, uid: x}]\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n" +
		"  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/p, chartVersion: 1.0.0, releaseName: p, releaseNamespace: p}]\n"
	plan := mustPlan(t, parse(t, owned), Options{})
	if len(plan.Profiles) != 0 || len(plan.Skipped) != 1 || !strings.Contains(plan.Skipped[0].Reason, "owned by ClusterPromotion p") {
		t.Errorf("a profile a ClusterPromotion owns is left to it, with the reason: %+v", plan.Skipped)
	}

	gitops := strings.Replace(liveFleet, "metadata: {name: p, uid: u-1, generation: 3}",
		"metadata: {name: p, uid: u-1, generation: 3, labels: {kustomize.toolkit.fluxcd.io/name: infra, kustomize.toolkit.fluxcd.io/namespace: flux-system}}", 1)
	plan = mustPlan(t, parse(t, gitops), Options{})
	if !strings.Contains(strings.Join(plan.Notes, "\n"), "p is applied by Flux Kustomization flux-system/infra") {
		t.Errorf("the plan should say a live profile is applied by Flux, and how to hand it over: %v", plan.Notes)
	}
	handover := HandoverScript(plan)
	guard := strings.Index(handover, "! found clusterprofile p || fail")
	if guard < 0 || guard > strings.Index(handover, "k patch clusterprofile p") {
		t.Errorf("handover.sh should stop, before changing anything, while Flux still applies the profile:\n%s", handover)
	}
}

// cub helm template v0.1.1 printed a stray line at the top of some documents,
// which ConfigHub drops when a unit is created but keeps when it is updated.
// helm template prints none. Either way the base must hold the render without
// it, and every object the render has.
func TestStrayLinesAreDropped(t *testing.T) {
	plan := mustPlan(t, exampleDocs(t), exampleOpts)
	for _, p := range plan.Profiles {
		for _, u := range p.Units {
			if u.Chart == nil {
				continue
			}
			text, _ := u.Text()
			rendering, _ := recorded(*u.Chart)
			if strings.Contains(string(text), chartrender.StrayLine) {
				t.Errorf("%s: the base holds the stray line cub helm template prints", u.Slug)
			}
			want := strings.Count(string(rendering.Stdout), "\n"+chartrender.StrayLine+"\n")
			if got := strings.Count(string(rendering.Stdout), "\n") - strings.Count(string(text), "\n"); got != want {
				t.Errorf("%s: %d lines dropped, want the %d stray ones only", u.Slug, got, want)
			}
			if u.Slug == "kyverno" && len(u.Objects) != 71 {
				t.Errorf("kyverno renders 70 objects, and its Namespace goes in front: got %d", len(u.Objects))
			}
		}
	}
}

// CompareLive reaches the cluster the way Sveltos does and compares Helm's
// record there with what ConfigHub last released.
func TestCompareLive(t *testing.T) {
	record := func(manifest string) string {
		var gz bytes.Buffer
		w := gzip.NewWriter(&gz)
		json.NewEncoder(w).Encode(map[string]string{"name": "p", "manifest": manifest})
		w.Close()
		return base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString(gz.Bytes())))
	}
	const installed = "---\n# Source: p/templates/d.yaml\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: p\nspec:\n  replicas: 2\n"
	// ConfigHub holds the unit at revision 3, the one last released.
	var stored string
	hub := &fakeHub{t: t,
		unit: func(space, unit string) (HubUnit, error) {
			return HubUnit{Slug: unit, SpaceSlug: space, Head: 4, Released: 3}, nil
		},
		data: func(space, unit string, revision int) ([]byte, error) {
			if space != "s-a" || unit != "p" || revision != 3 {
				t.Errorf("the released revision is what is compared: %s/%s@%d", space, unit, revision)
			}
			return []byte(stored), nil
		}}
	world := func(pullMode bool, releases string, held string) Runner {
		stored = held
		return func(name string, args ...string) ([]byte, error) {
			all := name + " " + strings.Join(args, " ")
			switch {
			case strings.Contains(all, "get sveltoscluster -n projectsveltos a"):
				if !strings.HasPrefix(all, "kubectl --context mgmt ") {
					t.Errorf("the management cluster is read through its context: %s", all)
				}
				return []byte(fmt.Sprintf(`{"spec":{"kubeconfigKeyName":"","pullMode":%v}}`, pullMode)), nil
			case strings.Contains(all, "get secret -n projectsveltos a-sveltos-kubeconfig"):
				return []byte(`{"data":{"kubeconfig":"` + base64.StdEncoding.EncodeToString([]byte("apiVersion: v1\nkind: Config\n")) + `"}}`), nil
			case strings.Contains(all, "--kubeconfig") && strings.Contains(all, "owner=helm,name=p,status=deployed"):
				return []byte(releases), nil
			}
			t.Errorf("unexpected command: %s", all)
			return nil, errors.New("unexpected")
		}
	}
	check := LiveCheck{Context: "mgmt", ClusterKind: "SveltosCluster", ClusterNamespace: "projectsveltos", Cluster: "a", ReleaseNamespace: "p", Release: "p", Space: "s-a", Unit: "p"}
	one := `{"items":[{"data":{"release":"` + record(installed) + `"}}]}`

	r, err := CompareLive(world(false, one, "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: p\n  namespace: p\nspec:\n  replicas: 2\n"), hub, check)
	if err != nil || r.Skipped != "" || r.Comparison.Same != 1 || len(r.Comparison.Differences) != 0 {
		t.Errorf("the same Deployment compares the same: %+v %v", r, err)
	}
	r, err = CompareLive(world(false, one, "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: p\nspec:\n  replicas: 1\n"), hub, check)
	if err != nil || len(r.Comparison.Differences) != 1 || !strings.Contains(r.Comparison.Differences[0], "spec.replicas is 2 on the cluster, 1 stored") {
		t.Errorf("a different replica count is a difference: %+v %v", r, err)
	}
	r, err = CompareLive(world(false, `{"items":[]}`, ""), hub, check)
	if err != nil || !strings.Contains(r.Skipped, "no deployed record") {
		t.Errorf("with no Helm record there is nothing to compare: %+v %v", r, err)
	}
	r, err = CompareLive(world(true, "", ""), hub, check)
	if err != nil || !strings.Contains(r.Skipped, "pull mode") {
		t.Errorf("a cluster in pull mode cannot be read from the management cluster: %+v %v", r, err)
	}

	// --fields dry-run applies each released object on the cluster, as its
	// own field manager, in the release's namespace when the object names
	// none, and names each conflict's field and manager. It reads the object
	// as it is and as a forced apply would leave it, and drops a field that
	// would come out the same.
	twoObjects := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: p\nspec:\n  replicas: 2\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: other\ndata:\n  a: \"1\"\n"
	deployment := func(replicas int, mode string) []byte {
		return []byte(fmt.Sprintf(`{"kind":"Deployment","spec":{"replicas":%d,"template":{"spec":{"containers":[{"name":"web","env":[{"name":"MODE","value":%q}]}]}}}}`, replicas, mode))
	}
	var applied []string
	live, forced := deployment(3, "loud"), deployment(2, "quiet")
	fields := check
	fields.Fields = true
	fields.Apply = func(name string, args ...string) ([]byte, error) {
		all := name + " " + strings.Join(args, " ")
		applied = append(applied, all)
		// The Deployment names no namespace, so it gets the release's; the
		// ConfigMap names its own, so it gets no -n.
		deploy := strings.HasSuffix(all, " -n p")
		if !deploy && strings.Contains(all, " -n ") {
			t.Errorf("the release's namespace only for an object without one: %s", all)
		}
		switch {
		case strings.Contains(all, " get -o json -f "):
			if live == nil {
				return []byte("error: the server could not find the requested resource\n"), errors.New("exit status 1")
			}
			return live, nil
		case strings.Contains(all, " apply --server-side --dry-run=server --field-manager=cub-sveltos-compare --force-conflicts -o json -f "):
			return append([]byte("Warning: a warning kubectl printed first\n"), forced...), nil
		case !strings.Contains(all, " apply --server-side --dry-run=server --field-manager=cub-sveltos-compare -f "):
			t.Errorf("a server-side dry run, as cub-sveltos-compare: %s", all)
		case deploy:
			return []byte(scaleConflicts), errors.New("exit status 1")
		}
		return []byte("configmap/c serverside-applied (server dry run)\n"), nil
	}
	r, err = CompareLive(world(false, one, twoObjects), hub, fields)
	if err != nil || len(applied) != 4 || len(r.Owned) != 2 || len(r.Unchecked) != 0 ||
		r.Owned[0] != "Deployment p: .spec.replicas is 3, set by kubectl (scale), and would be 2" ||
		r.Owned[1] != `Deployment p: .spec.template.spec.containers[name="web"].env[name="MODE"].value differs, set by kubectl-set (env values are not shown)` {
		t.Errorf("each conflicting field is named with who set it: %q %q %v (%d calls)", r.Owned, r.Unchecked, err, len(applied))
	}
	// A conflict on a value the apply would leave as it is, such as a cpu
	// request written "0.1" that the cluster keeps as "100m", is dropped.
	applied, forced = nil, deployment(2, "loud")
	r, err = CompareLive(world(false, one, twoObjects), hub, fields)
	if err != nil || len(r.Owned) != 1 || r.Owned[0] != "Deployment p: .spec.replicas is 3, set by kubectl (scale), and would be 2" {
		t.Errorf("a field the apply leaves as it is is not named: %q %v", r.Owned, err)
	}
	// If the object cannot be read, every conflict stands, without values.
	applied, live = nil, nil
	r, err = CompareLive(world(false, one, twoObjects), hub, fields)
	if err != nil || len(r.Owned) != 2 || r.Owned[0] != "Deployment p: .spec.replicas, set by kubectl (scale)" {
		t.Errorf("an object that cannot be read keeps its conflicts: %q %v", r.Owned, err)
	}
	// A refusal that is not a conflict leaves the object unchecked, with why.
	fields.Apply = func(string, ...string) ([]byte, error) {
		return []byte("Error from server (BadRequest): admission webhook \"validate.kyverno.svc\" denied the request: no\n"), errors.New("exit status 1")
	}
	r, err = CompareLive(world(false, one, twoObjects), hub, fields)
	if err != nil || len(r.Owned) != 0 || len(r.Unchecked) != 2 || !strings.HasPrefix(r.Unchecked[0], "Deployment p: Error from server (BadRequest): admission webhook") {
		t.Errorf("an object the cluster refuses is unchecked: %q %q %v", r.Owned, r.Unchecked, err)
	}
	// Without --fields, nothing is applied.
	applied = nil
	r, err = CompareLive(world(false, one, twoObjects), hub, check)
	if err != nil || len(applied) != 0 || r.Owned != nil {
		t.Errorf("without --fields there is no dry run: %v %v", applied, err)
	}
}

// What kubectl printed, on kind with Kubernetes v1.35, for a Deployment
// scaled and given another env value by hand, and a ConfigMap edited by hand,
// each applied again as it was.
const scaleConflicts = `error: Apply failed with 2 conflicts: conflicts with "kubectl" with subresource "scale" using apps/v1:
- .spec.replicas
conflicts with "kubectl-set" using apps/v1:
- .spec.template.spec.containers[name="web"].env[name="MODE"].value
Please review the fields above--they currently have other managers. Here
are the ways you can resolve this warning:
* If you intend to manage all of these fields, please re-run the apply
  command with the ` + "`--force-conflicts`" + ` flag.
`

const editConflict = `error: Apply failed with 1 conflict: conflict with "kubectl-edit" using v1: .data.a
Please review the fields above--they currently have other managers. Here
are the ways you can resolve this warning:
`

func TestSecretChanges(t *testing.T) {
	get := func(out string, err error) func(...string) ([]byte, error) {
		return func(args ...string) ([]byte, error) {
			if strings.Join(args, " ") != "get -o json --show-managed-fields" {
				t.Errorf("the Secret is read with its managed fields: %v", args)
			}
			return []byte(out), err
		}
	}
	live := `{"data":{"a":"b25l","b":"dHdv"},"metadata":{"managedFields":[
		{"manager":"helm","fieldsV1":{"f:stringData":{"f:a":{},"f:b":{}}}},
		{"manager":"kubectl-edit","fieldsV1":{"f:data":{"f:b":{}}}}]}}`
	got, found, err := secretChanges(get(live, nil), map[string]string{"a": "one", "b": "released", "c": "new"})
	want := []string{
		".data.b differs, set by kubectl-edit (its values are not shown)",
		".data.c is not on the cluster, and would be added",
	}
	if err != nil || !found || strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("each changed key, with who set it in data, and no values: %q %v %v", got, found, err)
	}
	only := `{"data":{"a":"dHdv"},"metadata":{"managedFields":[{"manager":"helm","fieldsV1":{"f:stringData":{"f:a":{}}}}]}}`
	if got, _, _ := secretChanges(get(only, nil), map[string]string{"a": "one"}); len(got) != 1 || got[0] != ".data.a differs, set by helm (its values are not shown)" {
		t.Errorf("with no owner in data, the stringData owner: %q", got)
	}
	if got, found, err := secretChanges(get(`Error from server (NotFound): secrets "s" not found`, errors.New("exit status 1")), map[string]string{"a": "one"}); err != nil || found || len(got) != 0 {
		t.Errorf("a Secret not on the cluster yet has no changes: %q %v %v", got, found, err)
	}
	if _, _, err := secretChanges(get(`Error from server (Forbidden): secrets "s" is forbidden`, errors.New("exit status 1")), nil); err == nil || !strings.Contains(err.Error(), "Forbidden") {
		t.Errorf("a Secret that cannot be read is an error, with why: %v", err)
	}
	if v, err := secretValues(map[string]any{"data": map[string]any{"a": "b25l", "b": "b25l"}, "stringData": map[string]any{"b": "two"}}); err != nil || v["a"] != "one" || v["b"] != "two" {
		t.Errorf("data decoded, and stringData wins: %v %v", v, err)
	}
	if _, err := secretValues(map[string]any{"data": map[string]any{"a": "not base64!"}}); err == nil || strings.Contains(err.Error(), "not base64!") {
		t.Errorf("released data that is not base64 is an error that does not show it: %v", err)
	}
}

func TestFieldValue(t *testing.T) {
	var obj any
	if err := json.Unmarshal([]byte(`{
		"metadata": {"labels": {"app": "a", "app.kubernetes.io/name": "web"}},
		"spec": {
			"finalizers": ["one", "two"],
			"ports": [{"containerPort": 80, "protocol": "UDP", "name": "u"}, {"containerPort": 80, "protocol": "TCP", "name": "t"}],
			"containers": [{"name": "a]b", "args": ["x", "y"]}]
		}}`), &obj); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]any{
		".metadata.labels.app":                               "a",
		".metadata.labels.app.kubernetes.io/name":            "web",
		`.spec.finalizers[="two"]`:                           "two",
		`.spec.ports[containerPort=80,protocol="TCP"].name`:  "t",
		`.spec.containers[name="a]b"].args[1]`:               "y",
		`.spec.ports[containerPort=80,protocol="SCTP"].name`: nil,
		".spec.missing":                                      nil,
		`.spec.containers[name="a]b"].args[2]`:               nil,
	} {
		got, ok := fieldValue(obj, path)
		if want == nil {
			if ok {
				t.Errorf("%s: want nothing, got %v", path, got)
			}
		} else if !ok || got != want {
			t.Errorf("%s: got %v (%v), want %v", path, got, ok, want)
		}
	}
}

func TestApplyConflicts(t *testing.T) {
	got := applyConflicts(scaleConflicts)
	if len(got) != 2 || got[0] != (conflict{"kubectl (scale)", ".spec.replicas"}) ||
		got[1] != (conflict{"kubectl-set", `.spec.template.spec.containers[name="web"].env[name="MODE"].value`}) {
		t.Errorf("two managers, one field each: %+v", got)
	}
	if got := applyConflicts(editConflict); len(got) != 1 || got[0] != (conflict{"kubectl-edit", ".data.a"}) {
		t.Errorf("one conflict on the manager's line: %+v", got)
	}
	two := "error: Apply failed with 2 conflicts: conflicts with \"manager\" using apps/v1:\n- .spec.replicas\n- .spec.paused\n"
	if got := applyConflicts(two); len(got) != 2 || got[1] != (conflict{"manager", ".spec.paused"}) {
		t.Errorf("two fields under one manager: %+v", got)
	}
	if got := applyConflicts("deployment.apps/p serverside-applied (server dry run)\n"); len(got) != 0 {
		t.Errorf("no conflicts in a clean apply: %+v", got)
	}
}

// ConfigHub #5794: a change order over freshly cloned variants counts them as
// released, so a variant's first release cannot go through it. publish then
// stops and says how to publish a baseline at head; FIRST_RELEASE=baseline
// publishes it; PROPOSE_ONLY leaves it to a person and waits. It never does so
// for a variant that has a release, for any other refusal, or when cub fails.
// Once a variant has a release and the order lists it as released, the order
// has nothing for it (after its baseline, for one), and publish says so.
// This runs apply.sh's own helpers, under its own shell options, against a
// stand-in cub.
func TestFirstReleaseFallsBackToABaseline(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("needs bash")
	}
	script := ApplyScript(mustPlan(t, exampleDocs(t), exampleOpts))
	start := strings.Index(script, "releases() {")
	end := strings.Index(script, "\nbaseline() {")
	if start < 0 || end < 0 || !strings.Contains(script, "\nrefused_first() {") {
		t.Fatalf("apply.sh has no releases(), refused_first() or baseline():\n%s", script)
	}
	rest := script[end+1:]
	stop := strings.Index(rest, "\n}\n")
	helpers := script[start:end+1] + rest[:stop+3]
	fake := `cub() {
  echo "cub $*" >> "$LOG"
  case "$*" in
    "release list --space v "*) [ -z "$LIST_FAILS" ] || return 1; echo "$RELEASES" ;;
    "space get v -o jq=.Space.SpaceID") echo '"id-v"' ;;
    "changeorder get --space base o -o jq=.ChangeOrder.State") echo "\"$STATE\"" ;;
    "changeorder get --space base o -o jq="*ReleasedSpaceIDs*) [ -z "$ORDER_FAILS" ] || return 1; echo "\"$RELEASED_IDS\"" ;;
    "changeorder get"*) echo "BAD ARGS" >> "$LOG"; return 1 ;;
    *"--revision ChangeOrder:base/o"*) echo "Failed: HTTP 422 for req x: $REFUSAL"; return 1 ;;
  esac
}
holds() { return 0; }
sleep() { :; }
`
	baseline := "cub release publish v --annotation sveltos.confighub.com/first-release=baseline --quiet"
	noRevision := "requires approval, but no Revision was found to evaluate it on"
	noTag := "the tag marks no revision of a unit that has been released; leaving the unit out of the release would delete it from the target"
	for _, c := range []struct {
		name, env, releases, state, refusal string
		fails                               bool
		said                                []string
		published                           bool
		releasedIDs                         string
	}{
		{"by hand", "", "0", "Released", noRevision, true, []string{"refuses its first release through base/o (confighub#5794)", "no Revision was found", "FIRST_RELEASE=baseline"}, false, ""},
		{"by hand, baseline asked for", "FIRST_RELEASE=baseline", "0", "Released", noRevision, false, []string{"first release published at head as the onboarding baseline"}, true, ""},
		{"proposing", "PROPOSE_ONLY=1", "0", "Released", noRevision, false, []string{"refuses its first release through base/o", "no Revision was found", "run this script again"}, false, ""},
		{"proposing, baseline asked for", "PROPOSE_ONLY=1 FIRST_RELEASE=baseline", "0", "Released", noRevision, false, []string{"refuses its first release"}, false, ""},
		{"already released", "FIRST_RELEASE=baseline", "1", "Released", noRevision, true, []string{"no Revision was found"}, false, ""},
		{"an approval still to come", "FIRST_RELEASE=baseline", "0", "Resolved", "ApprovalRequired: the release needs an approval from another person", true, []string{"ApprovalRequired"}, false, ""},
		{"cub cannot list the releases", "FIRST_RELEASE=baseline LIST_FAILS=1", "", "Released", noRevision, true, []string{"no Revision was found"}, false, ""},
		{"released, and the order has nothing for it", "PROPOSE_ONLY=1", "1", "Released", noTag, false, []string{"v already released; base/o has nothing more for it"}, false, "id-x id-v"},
		{"the order has something for it", "PROPOSE_ONLY=1", "1", "InProgress", noTag, true, []string{"the tag marks no revision"}, false, "id-x"},
		{"no release, though the order lists it", "PROPOSE_ONLY=1", "0", "Released", noTag, true, []string{"the tag marks no revision"}, false, "id-v"},
		{"cub cannot list the releases", "PROPOSE_ONLY=1 LIST_FAILS=1", "1", "Released", noTag, true, []string{"the tag marks no revision"}, false, "id-v"},
		{"cub cannot read the order", "PROPOSE_ONLY=1 ORDER_FAILS=1", "1", "Released", noTag, true, []string{"the tag marks no revision"}, false, "id-v"},
	} {
		dir := t.TempDir()
		log := filepath.Join(dir, "cub.log")
		file := filepath.Join(dir, "run.sh")
		if err := os.WriteFile(file, []byte("set -euo pipefail\n"+helpers+"\n"+fake+"publish v base/o 1 prod\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", file)
		cmd.Env = append(os.Environ(), "LOG="+log, "RELEASES="+c.releases, "STATE="+c.state, "REFUSAL="+c.refusal, "RELEASED_IDS="+c.releasedIDs, "PROPOSE_ONLY=", "FIRST_RELEASE=", "LIST_FAILS=", "ORDER_FAILS=")
		cmd.Env = append(cmd.Env, strings.Fields(c.env)...)
		out, err := cmd.CombinedOutput()
		calls, _ := os.ReadFile(log)
		if (err != nil) != c.fails {
			t.Errorf("%s: publish should %s (err %v):\n%s", c.name, map[bool]string{true: "fail", false: "succeed"}[c.fails], err, out)
		}
		for _, said := range c.said {
			if !strings.Contains(string(out), said) {
				t.Errorf("%s: should say %q:\n%s", c.name, said, out)
			}
		}
		if got := strings.Contains(string(calls), baseline); got != c.published {
			t.Errorf("%s: baseline published %v, want %v:\n%s", c.name, got, c.published, calls)
		}
		if strings.Contains(string(calls), "BAD ARGS") {
			t.Errorf("%s: changeorder get was not asked for base/o:\n%s", c.name, calls)
		}
	}
}

// The command apply.sh records above a chart must print what the unit holds,
// Namespace included, so the next version renders the same way. This runs it
// against a stand-in helm.
func TestRecordedRenderCommandRuns(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("needs bash")
	}
	dir := t.TempDir()
	printed := "---\n# Source: c/templates/cm.yaml\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app\n  namespace: my-apps\n"
	helm := "#!/usr/bin/env bash\nprintf '%s' '" + printed + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "helm"), []byte(helm), 0o755); err != nil {
		t.Fatal(err)
	}
	chart := &Chart{Release: "app", Namespace: "my-apps", Ref: "oci://example.com/c", Version: "1.0.0", Values: "a: 1"}
	for name, raw := range map[string]string{
		"with the Namespace helm leaves out": chartrender.NamespaceDoc("my-apps") + printed,
		"as helm printed it":                 printed,
	} {
		cmd := renderCommand(Profile{Name: "p"}, Unit{Slug: "app", Chart: chart, raw: []byte(raw)})
		run := exec.Command("bash", "-c", cmd)
		run.Dir = dir
		run.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := run.Output()
		if err != nil || string(out) != raw {
			t.Errorf("%s: %s\nprinted %q (err %v)\nwant    %q", name, cmd, out, err, raw)
		}
	}
}
