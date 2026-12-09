package onboard

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// password is the value the chart's Secret holds, and encoded, as a Secret's
// data holds it.
const password = "hunter2"

var encoded = base64.StdEncoding.EncodeToString([]byte(password))

// withSecrets renders a chart as fake does, and a Secret holding the
// password, from data, and one from stringData.
func withSecrets(c Chart) (Rendering, error) {
	r, err := fake(c)
	if err != nil {
		return r, err
	}
	r.Stdout = append(r.Stdout, fmt.Sprintf("---\n# Source: app/templates/secret.yaml\napiVersion: v1\nkind: Secret\nmetadata:\n  name: creds\n  namespace: %[1]s\ntype: Opaque\ndata:\n  password: %[2]s\n---\n# Source: app/templates/token.yaml\napiVersion: v1\nkind: Secret\nmetadata:\n  name: token\n  namespace: %[1]s\nstringData:\n  token: %[3]s\n", c.Namespace, encoded, password)...)
	return r, nil
}

// A chart's Secrets stay out of ConfigHub: its unit, the delivery profiles
// and the management record hold none of their values. The delivery profiles
// read them from a Secret on the management cluster, which apply.sh writes
// from a file only its owner can read, and handover.sh compares them too.
func TestChartSecretsStayOutOfConfigHub(t *testing.T) {
	fleet := mgmt + cluster("a", "projectsveltos", "env", "prod") +
		"apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: app, uid: \"1\", generation: 2}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n" +
		"  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/app, chartVersion: 1.0.0, releaseName: app, releaseNamespace: app, values: \"mode: quiet\"}]\n"
	plan := mustPlan(t, parse(t, fleet), Options{Render: withSecrets, ManagementRelease: true})
	if len(plan.Problems) > 0 {
		t.Fatal(plan.Problems)
	}
	p := plan.Profiles[0]
	u := p.Units[0]
	text, _ := u.Text()
	if strings.Contains(string(text), "kind: Secret") || strings.Contains(string(text), encoded) || len(u.Objects) != 2 || len(u.Secrets) != 2 {
		t.Errorf("the unit holds the chart without its Secrets (%d objects, %d Secrets):\n%s", len(u.Objects), len(u.Secrets), text)
	}
	if !strings.Contains(string(text), "kind: Deployment") || !strings.Contains(string(text), "name: MODE") {
		t.Errorf("and the rest as rendered:\n%s", text)
	}
	secrets := p.Members[0].ChartSecrets
	if len(secrets) != 1 || secrets[0].Name != "confighub-app-app" || secrets[0].Unit != "app" {
		t.Fatalf("the profile's chart Secrets: %+v", secrets)
	}

	shown := RenderPlan(plan, true)
	if !strings.Contains(shown, "secrets  projectsveltos/confighub-app-app  on the management cluster, not in ConfigHub: what chart app renders, Secret app/creds (keys password); Secret app/token (keys token)") {
		t.Errorf("the plan names the Secrets and their keys:\n%s", shown)
	}
	if !strings.Contains(strings.Join(plan.Notes, " "), "app's chart app renders Secret app/creds, Secret app/token. ConfigHub holds the rest of the chart and no Secret value") {
		t.Errorf("and says what it did with them: %q", plan.Notes)
	}

	dp, _ := EncodeYAML(plan.Management.ByProfile[0].Profiles[0])
	var profile struct {
		Spec struct {
			PolicyRefs []map[string]any `yaml:"policyRefs"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal(dp, &profile); err != nil {
		t.Fatal(err)
	}
	refs := profile.Spec.PolicyRefs
	if len(refs) != 2 || refs[0]["remoteURL"] == nil || refs[1]["kind"] != "Secret" || refs[1]["namespace"] != "projectsveltos" || refs[1]["name"] != "confighub-app-app" {
		t.Errorf("the delivery profile reads the release, then the chart's Secrets:\n%s", dp)
	}

	dir := t.TempDir()
	if _, err := WriteApply(plan, dir); err != nil {
		t.Fatal(err)
	}
	// Only secrets/ holds the Secrets' values, encoded once more as the
	// management cluster's Secret holds them. (Values a profile sets for a
	// chart are in profiles.yaml and the chart's values file, as before.)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		data, _ := os.ReadFile(path)
		switch rel {
		case "secrets/app.yaml":
			return nil
		}
		if bytes.Contains(data, []byte(password)) || bytes.Contains(data, []byte(encoded)) {
			t.Errorf("%s holds the Secret's value", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "secrets/app.yaml"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("secrets/app.yaml is readable by its owner alone: %v %v", info, err)
	}
	if ignore, _ := os.ReadFile(filepath.Join(dir, "secrets/.gitignore")); !strings.Contains(string(ignore), "*") {
		t.Errorf("and kept out of git: %q", ignore)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "secrets/app.yaml"))
	var held struct {
		Kind     string            `yaml:"kind"`
		Type     string            `yaml:"type"`
		Metadata map[string]string `yaml:"metadata"`
		Data     map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal(data, &held); err != nil {
		t.Fatal(err)
	}
	content, _ := base64.StdEncoding.DecodeString(held.Data["app.yaml"])
	if held.Kind != "Secret" || held.Type != "addons.projectsveltos.io/cluster-profile" || held.Metadata["name"] != "confighub-app-app" || held.Metadata["namespace"] != "projectsveltos" ||
		strings.HasPrefix(string(content), "---") || !strings.Contains(string(content), "password: "+encoded) || !strings.Contains(string(content), "token: "+password) || strings.Contains(string(content), "Deployment") {
		t.Errorf("the management cluster's Secret holds the chart's Secrets alone, for Sveltos to deploy:\n%s\n%s", data, content)
	}

	script := ApplyScript(plan)
	write := "k apply --server-side --force-conflicts --field-manager cub-sveltos -f secrets/app.yaml"
	if i, j := strings.Index(script, write), strings.Index(script, "Done. Sveltos delivers"); i < 0 || j < i || i < strings.Index(script, "6/6") {
		t.Errorf("apply.sh writes the Secret before the delivery profiles can read it:\n%s", script)
	}
	if !strings.Contains(script, "# app is rendered with: helm template app app --repo https://charts.example.com --version 1.0.0 --namespace app --include-crds --no-hooks -f app/app.values.yaml | cub sveltos without-secrets") {
		t.Errorf("the next version is rendered the same way, without its Secrets:\n%s", script)
	}
	handover := HandoverScript(plan)
	if !strings.Contains(handover, "compare SveltosCluster/projectsveltos/a app/app sveltos-app-a app projectsveltos/confighub-app-app\n") {
		t.Errorf("handover.sh compares the chart's Secrets too:\n%s", handover)
	}
	if i, j := strings.Index(handover, write), strings.Index(handover, "k apply -f management/app.yaml"); i < 0 || j < i {
		t.Errorf("and writes them before the delivery profiles:\n%s", handover)
	}

	// A chart with no Secret is as before.
	without := mustPlan(t, parse(t, fleet), Options{})
	if dp, _ := EncodeYAML(without.Management.ByProfile[0].Profiles[0]); strings.Contains(string(dp), "kind: Secret") || strings.Contains(ApplyScript(without), "secrets/") {
		t.Errorf("no chart Secrets, nothing more:\n%s", dp)
	}
}

// A policy ConfigMap that carries a Secret would put its values in
// ConfigHub, so it is a problem.
func TestPolicyConfigMapWithASecret(t *testing.T) {
	fleet := mgmt + cluster("a", "projectsveltos", "env", "prod") +
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: pols, namespace: default}\ndata: {s.yaml: \"apiVersion: v1\\nkind: Secret\\nmetadata: {name: s, namespace: x}\\ndata: {k: " + encoded + "}\"}\n---\n" +
		"apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: p}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n  policyRefs: [{kind: ConfigMap, namespace: default, name: pols}]\n"
	plan := mustPlan(t, parse(t, fleet), Options{})
	if !strings.Contains(strings.Join(plan.Problems, " "), "p: ConfigMap default/pols holds Secret x/s, and ConfigHub would hold its values") {
		t.Errorf("a problem: %q", plan.Problems)
	}
}

// compare reads the chart's Secrets from the management cluster's Secret
// handover.sh names, and compares them with what Helm installed, never
// showing a value.
func TestCompareLiveReadsTheChartSecrets(t *testing.T) {
	const deployment = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: p\n  namespace: p\nspec:\n  replicas: 2\n"
	secret := func(value string) string {
		return "apiVersion: v1\nkind: Secret\nmetadata:\n  name: creds\n  namespace: p\ndata:\n  password: " + base64.StdEncoding.EncodeToString([]byte(value)) + "\n"
	}
	record := func(manifest string) string {
		var gz bytes.Buffer
		w := gzip.NewWriter(&gz)
		json.NewEncoder(w).Encode(map[string]string{"name": "p", "manifest": manifest})
		w.Close()
		return base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString(gz.Bytes())))
	}
	installed := `{"items":[{"data":{"release":"` + record("---\n"+deployment+"---\n"+secret(password)) + `"}}]}`
	hub := &fakeHub{t: t,
		unit: func(space, unit string) (HubUnit, error) {
			return HubUnit{Slug: unit, SpaceSlug: space, Head: 1, Released: 1}, nil
		},
		data: func(string, string, int) ([]byte, error) { return []byte(deployment), nil }}
	world := func(held string, missing bool) Runner {
		return func(name string, args ...string) ([]byte, error) {
			all := name + " " + strings.Join(args, " ")
			switch {
			case strings.Contains(all, "get sveltoscluster -n projectsveltos a"):
				return []byte(`{"spec":{"kubeconfigKeyName":"","pullMode":false}}`), nil
			case strings.Contains(all, "get secret -n projectsveltos a-sveltos-kubeconfig"):
				return []byte(`{"data":{"kubeconfig":"` + base64.StdEncoding.EncodeToString([]byte("apiVersion: v1\nkind: Config\n")) + `"}}`), nil
			case strings.Contains(all, "owner=helm,name=p,status=deployed"):
				return []byte(installed), nil
			case all == "kubectl --context mgmt get secret -n projectsveltos confighub-p-p -o json":
				if missing {
					return nil, errors.New(`kubectl get secret: Error from server (NotFound): secrets "confighub-p-p" not found`)
				}
				return []byte(`{"data":{"p.yaml":"` + base64.StdEncoding.EncodeToString([]byte(held)) + `"}}`), nil
			}
			t.Errorf("unexpected command: %s", all)
			return nil, errors.New("unexpected")
		}
	}
	check := LiveCheck{Context: "mgmt", ClusterKind: "SveltosCluster", ClusterNamespace: "projectsveltos", Cluster: "a", ReleaseNamespace: "p", Release: "p", Space: "s-a", Unit: "p"}

	r, err := CompareLive(world("", false), hub, check)
	if err != nil || len(r.Comparison.Differences) != 1 || !strings.Contains(r.Comparison.Differences[0], "Secret p/creds: Helm installed it, and what is stored lacks it") {
		t.Errorf("without the chart's Secrets, the Secret Helm installed is missing: %+v %v", r, err)
	}
	check.ChartSecrets = "projectsveltos/confighub-p-p"
	r, err = CompareLive(world(secret(password), false), hub, check)
	if err != nil || r.Comparison.Same != 2 || len(r.Comparison.Differences) != 0 {
		t.Errorf("with them, the same: %+v %v", r, err)
	}
	r, err = CompareLive(world(secret("swordfish"), false), hub, check)
	if err != nil || len(r.Comparison.Differences) != 1 || !strings.Contains(r.Comparison.Differences[0], "data.password differs on the cluster from what is stored (values not shown)") ||
		strings.Contains(r.Comparison.Differences[0], base64.StdEncoding.EncodeToString([]byte("swordfish"))) || strings.Contains(r.Comparison.Differences[0], encoded) {
		t.Errorf("a different value is a difference, never shown: %+v %v", r, err)
	}
	if _, err := CompareLive(world("", true), hub, check); err == nil || !strings.Contains(err.Error(), "run apply.sh first") {
		t.Errorf("a Secret apply.sh has not written yet: %v", err)
	}
}

// A conflict on a field absent before and after the apply changes nothing,
// as when a chart renders an unset probe delay as null: measured on kind with
// oauth2-proxy 7.12.0, whose initialDelaySeconds Helm's manager owned.
func TestChangedFieldsDropsAFieldAbsentBeforeAndAfter(t *testing.T) {
	object := []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"p","livenessProbe":{"httpGet":{"path":"/ping"}}}]}}}}`)
	kubectl := func(args ...string) ([]byte, error) { return object, nil }
	path := `.spec.template.spec.containers[name="p"].livenessProbe.initialDelaySeconds`
	if got := changedFields(kubectl, []string{"apply"}, []conflict{{path: path, manager: "manager"}}); len(got) != 0 {
		t.Errorf("absent before and after: %q", got)
	}
	gone := []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"p","livenessProbe":{"initialDelaySeconds":5}}]}}}}`)
	before := true
	kubectl = func(args ...string) ([]byte, error) {
		if before {
			before = false
			return gone, nil
		}
		return object, nil
	}
	if got := changedFields(kubectl, []string{"apply"}, []conflict{{path: path, manager: "manager"}}); len(got) != 1 || got[0] != path+" is 5, set by manager, and would be absent" {
		t.Errorf("set before, absent after: %q", got)
	}
}

// Two management Secrets named the same would overwrite each other: profile
// a-b with chart c and profile a with chart b-c both come out as
// confighub-a-b-c.
func TestChartSecretNamesDoNotCollide(t *testing.T) {
	app := func(profile, release string) string {
		return "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: " + profile + ", uid: \"" + profile + "\", generation: 2}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n" +
			"  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/app, chartVersion: 1.0.0, releaseName: " + release + ", releaseNamespace: " + release + ", values: \"mode: quiet\"}]\n---\n"
	}
	fleet := mgmt + cluster("a", "projectsveltos", "env", "prod") + app("a-b", "c") + app("a", "b-c")
	plan := mustPlan(t, parse(t, fleet), Options{Render: withSecrets, ManagementRelease: true})
	if !strings.Contains(strings.Join(plan.Problems, "\n"), "Secret projectsveltos/confighub-a-b-c would hold both what a-b's chart c renders and what a's chart b-c renders") &&
		!strings.Contains(strings.Join(plan.Problems, "\n"), "Secret projectsveltos/confighub-a-b-c would hold both what a's chart b-c renders and what a-b's chart c renders") {
		t.Errorf("the clash is a problem: %q", plan.Problems)
	}
	fine := mustPlan(t, parse(t, mgmt+cluster("a", "projectsveltos", "env", "prod")+app("a-b", "c")+app("a", "d")), Options{Render: withSecrets, ManagementRelease: true})
	if len(fine.Problems) > 0 {
		t.Errorf("no clash, no problem: %q", fine.Problems)
	}
}

// --include-hooks keeps a chart's install hooks as plain objects, and a hook
// for delete or test is a problem, as it would run at install too; a Secret
// that is such a hook is one all the same, kept apart from the rest.
func TestChartSecretHooksAreChecked(t *testing.T) {
	render := func(c Chart) (Rendering, error) {
		r, err := fake(c)
		if err != nil {
			return r, err
		}
		r.Stdout = append(r.Stdout, fmt.Sprintf("---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: cleanup\n  namespace: %s\n  annotations:\n    helm.sh/hook: pre-delete\nstringData:\n  token: %s\n", c.Namespace, password)...)
		return r, nil
	}
	fleet := mgmt + cluster("a", "projectsveltos", "env", "prod") +
		"apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata: {name: app, uid: \"1\", generation: 2}\nspec:\n  clusterSelector: {matchLabels: {env: prod}}\n" +
		"  helmCharts: [{repositoryURL: https://charts.example.com, chartName: example/app, chartVersion: 1.0.0, releaseName: app, releaseNamespace: app, values: \"mode: quiet\"}]\n"
	plan := mustPlan(t, parse(t, fleet), Options{Render: render, IncludeHooks: []string{"app"}})
	if !strings.Contains(strings.Join(plan.Problems, "\n"), "Helm hooks that are not for install (Secret cleanup)") {
		t.Errorf("a Secret hook for delete is a problem: %q", plan.Problems)
	}
}
