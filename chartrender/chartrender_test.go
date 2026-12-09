package chartrender

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExactVersion(t *testing.T) {
	for v, exact := range map[string]bool{
		"1.0.0": true, "v26.3.1": true, "1.2.3-rc.1": true, "1.2.3+build.5": true,
		"": false, "1.0": false, "1.0.x": false, "^1.0.0": false, "~1.2.3": false, ">=1.0.0": false, "latest": false,
	} {
		if ExactVersion(v) != exact {
			t.Errorf("ExactVersion(%q) = %v, want %v", v, !exact, exact)
		}
	}
}

func TestDropStrayLines(t *testing.T) {
	in := "apiVersion: v1\nkind: ServiceAccount\n---\n# Source: x/templates/svc.yaml\n" + StrayLine + "\napiVersion: v1\nkind: Service\nmetadata:\n  annotations:\n    note: '" + StrayLine + "'\n"
	want := "apiVersion: v1\nkind: ServiceAccount\n---\n# Source: x/templates/svc.yaml\napiVersion: v1\nkind: Service\nmetadata:\n  annotations:\n    note: '" + StrayLine + "'\n"
	if got := string(DropStrayLines([]byte(in))); got != want {
		t.Errorf("only whole stray lines go, and the rest stays byte for byte:\n%s", got)
	}
	if !strings.Contains(Filter, "grep -vxF") || !strings.Contains(Filter, StrayLine) {
		t.Errorf("the recorded filter drops exactly the stray line: %s", Filter)
	}
}

func TestRenderRefusesWhatDoesNotRepeat(t *testing.T) {
	n := 0
	random := func(Chart) (Rendering, error) {
		n++
		return Rendering{Stdout: []byte("password: " + strings.Repeat("x", n) + "\n")}, nil
	}
	if _, err := Render(random, Chart{}); !errors.Is(err, ErrNotRepeatable) {
		t.Errorf("a chart that renders differently each time is refused, got %v", err)
	}
	steady := func(Chart) (Rendering, error) {
		return Rendering{
			Stdout: []byte("kind: Service\n" + StrayLine + "\nkind: Job\n"),
			Stderr: []byte("Dropped hook manifest: Job migrate (helm.sh/hook: post-upgrade)\nDropped hook manifest: Job certgen (helm.sh/hook: pre-install,pre-upgrade)\n"),
		}, nil
	}
	r, err := Render(steady, Chart{})
	if err != nil || string(r.Objects) != "kind: Service\nkind: Job\n" {
		t.Fatalf("a steady rendering comes back without the stray line: %q %v", r.Objects, err)
	}
	if len(r.Hooks) != 2 || r.Hooks[0].AtInstall() || !r.Hooks[1].AtInstall() || r.Hooks[1].String() != "Job certgen" {
		t.Errorf("the hooks left out are named, and which run at install: %+v", r.Hooks)
	}
}

func TestCommand(t *testing.T) {
	c := Chart{Release: "kyverno", Ref: "kyverno", Repo: "https://kyverno.github.io/kyverno", Version: "3.8.1", Namespace: "kyverno", Values: "a: 1", IncludeHooks: true}
	got := strings.Join(c.Command("values.yaml"), " ")
	want := "cub helm template kyverno kyverno --repo https://kyverno.github.io/kyverno --version 3.8.1 --namespace kyverno --create-namespace --include-hooks -f values.yaml"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if k := c.Key(); !strings.HasPrefix(k, "kyverno-3-8-1-") {
		t.Errorf("the key names the chart and version: %s", k)
	}
}

// fakeHelm puts a helm on the PATH that prints a hook only without --no-hooks,
// and a Namespace only when told to, as helm template does.
func fakeHelm(t *testing.T, withNamespace bool) {
	t.Helper()
	dir := t.TempDir()
	ns := ""
	if withNamespace {
		ns = "---\n# Source: c/templates/ns.yaml\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: apps\n"
	}
	script := "#!/usr/bin/env bash\n" +
		"printf '%s' '" + ns + "---\n# Source: c/templates/cm.yaml\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app\n  namespace: apps\n'\n" +
		"case \" $* \" in *' --no-hooks '*) ;; *) printf '%s' '---\n# Source: c/templates/job.yaml\napiVersion: batch/v1\nkind: Job\nmetadata:\n  name: migrate\n  annotations:\n    helm.sh/hook: pre-install,pre-upgrade\n' ;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "helm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestHelmLeavesHooksOutAndAddsTheNamespace(t *testing.T) {
	fakeHelm(t, false)
	c := Chart{Release: "app", Namespace: "apps", Ref: "oci://example.com/c", Version: "1.0.0"}
	r, err := Render(Helm, c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(r.Objects), NamespaceDoc("apps")+"---\n# Source: c/templates/cm.yaml") {
		t.Errorf("the Namespace goes first, then helm template's output:\n%s", r.Objects)
	}
	if strings.Contains(string(r.Objects), "kind: Job") {
		t.Errorf("the hook is left out:\n%s", r.Objects)
	}
	if len(r.Hooks) != 1 || r.Hooks[0].String() != "Job migrate" || !r.Hooks[0].AtInstall() {
		t.Errorf("hooks left out: %+v", r.Hooks)
	}
}

func TestHelmKeepsHooksWhenAskedAndTheChartsNamespace(t *testing.T) {
	fakeHelm(t, true)
	c := Chart{Release: "app", Namespace: "apps", Ref: "oci://example.com/c", Version: "1.0.0", IncludeHooks: true}
	r, err := Render(Helm, c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(string(r.Objects), NamespaceDoc("apps")) {
		t.Errorf("a chart that renders its Namespace gets no second one:\n%s", r.Objects)
	}
	if !strings.Contains(string(r.Objects), "kind: Job") || len(r.Hooks) != 0 {
		t.Errorf("kept hooks stay in the objects and are not reported as left out: %+v\n%s", r.Hooks, r.Objects)
	}
}

func TestHelmNeedsHelm(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := Helm(Chart{Release: "a", Namespace: "a", Ref: "a"}); err == nil || !strings.Contains(err.Error(), "needs Helm") {
		t.Errorf("without helm on the PATH: %v", err)
	}
}

func TestHelmShowsTheReasonHelmGives(t *testing.T) {
	dir := t.TempDir()
	script := "#!/usr/bin/env bash\necho 'Error: execution error at (c/templates/cm.yaml:3:9): host is required' >&2\necho 'Use --debug flag to render out invalid YAML' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "helm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := Helm(Chart{Release: "app", Namespace: "apps", Ref: "oci://example.com/c", Version: "1.0.0", Values: "a: 1"})
	if err == nil || !strings.Contains(err.Error(), "host is required") || strings.Contains(err.Error(), "--debug") {
		t.Errorf("the error should carry Helm's reason, not its advice: %v", err)
	}
}

// A rendering's Secrets come apart from the rest, each part byte for byte.
func TestSplitSecrets(t *testing.T) {
	in := "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: app\n" +
		"---\n# Source: app/templates/secret.yaml\napiVersion: v1\nkind: Secret\nmetadata:\n  name: creds\n  namespace: app\ndata:\n  password: aHVudGVyMg==\n" +
		"---\n# Source: app/templates/deploy.yaml\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: app\n" +
		"---\n# Source: app/templates/token.yaml\napiVersion: v1\nkind: Secret\nmetadata:\n  name: token\n  namespace: app\nstringData:\n  token: abc\n"
	rest, secrets, err := SplitSecrets([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	wantRest := "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: app\n" +
		"---\n# Source: app/templates/deploy.yaml\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: app\n"
	if string(rest) != wantRest {
		t.Errorf("the rest, as rendered:\n%s", rest)
	}
	if strings.Contains(string(rest), "aHVudGVyMg") || strings.Contains(string(rest), "abc") || !strings.Contains(string(secrets), "name: creds") || !strings.Contains(string(secrets), "name: token") {
		t.Errorf("both Secrets, and only they, are split out:\n%s", secrets)
	}
	if _, _, err := SplitSecrets([]byte("kind: Secret\nmetadata: {name: a}\n---\nkind: Secret\nmetadata: {name: b}\n")); err != nil {
		t.Errorf("Secrets only: %v", err)
	}
	if rest, secrets, _ := SplitSecrets([]byte("kind: ConfigMap\nmetadata: {name: a}\n")); len(secrets) != 0 || len(rest) == 0 {
		t.Errorf("no Secret: everything is the rest")
	}
}

// A separator with a comment after it still starts a document, and a List
// holding a Secret is refused rather than kept whole in the rest.
func TestSplitSecretsSeparatorsAndLists(t *testing.T) {
	rest, secrets, err := SplitSecrets([]byte("kind: ConfigMap\nmetadata: {name: a}\n--- # the Secret\nkind: Secret\nmetadata: {name: s}\ndata: {k: dg==}\n---\t\nkind: ConfigMap\nmetadata: {name: b}\n"))
	if err != nil || strings.Contains(string(rest), "dg==") || !strings.Contains(string(rest), "name: b") || !strings.Contains(string(secrets), "--- # the Secret\nkind: Secret") {
		t.Errorf("each separator starts a document: %v\nrest:\n%s\nsecrets:\n%s", err, rest, secrets)
	}
	if _, _, err := SplitSecrets([]byte("apiVersion: v1\nkind: List\nmetadata: {name: l}\nitems:\n- kind: Secret\n  metadata: {name: s}\n  data: {k: dg==}\n")); err == nil || !strings.Contains(err.Error(), "List l holds a Secret") {
		t.Errorf("a List holding a Secret is refused: %v", err)
	}
}
