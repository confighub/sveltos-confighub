package onboard

import (
	"os"
	"strings"
	"testing"
)

// TestFieldOwnersLive runs the --fields check against a real cluster: set
// CUB_SVELTOS_LIVE_KUBECONFIG to a kubeconfig for a throwaway cluster (kind
// will do). It applies objects in a namespace of its own as field manager
// helm, changes four fields by hand, dry-run applies the objects as
// released, and expects exactly those fields, each with who set it: not a
// cpu request written another way, nor a Secret written with stringData and
// left alone, nor a TLS Secret that is not on the cluster yet. It deletes the namespace when it ends.
func TestFieldOwnersLive(t *testing.T) {
	kubeconfig := os.Getenv("CUB_SVELTOS_LIVE_KUBECONFIG")
	if kubeconfig == "" {
		t.Skip("set CUB_SVELTOS_LIVE_KUBECONFIG to a throwaway cluster's kubeconfig to run this")
	}
	const ns = "cub-sveltos-fields-test"
	k := func(input string, args ...string) string {
		t.Helper()
		f, err := os.CreateTemp(t.TempDir(), "obj-*.yaml")
		if err != nil {
			t.Fatal(err)
		}
		if input != "" {
			f.WriteString(input)
			args = append(args, "-f", f.Name())
		}
		f.Close()
		out, err := RunCombined("kubectl", append([]string{"--kubeconfig", kubeconfig}, args...)...)
		if err != nil {
			t.Fatalf("kubectl %s: %v: %s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	released := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  labels: {app: web}
spec:
  replicas: 1
  selector: {matchLabels: {app: web}}
  template:
    metadata: {labels: {app: web}}
    spec:
      containers:
      - name: web
        image: registry.k8s.io/pause:3.10
        resources: {requests: {cpu: "0.1", memory: 32Mi}}
        env: [{name: MODE, value: quiet}]
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: settings
data: {a: "1"}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: untouched
data: {b: "2"}
---
apiVersion: v1
kind: Secret
metadata:
  name: creds
stringData: {password: released-value}
---
apiVersion: v1
kind: Secret
metadata:
  name: same
stringData: {token: unchanged}
---
apiVersion: v1
kind: Secret
metadata:
  name: new-tls
type: kubernetes.io/tls
stringData: {tls.crt: not-a-real-cert, tls.key: not-a-real-key}
`
	k("", "create", "namespace", ns)
	t.Cleanup(func() { RunCombined("kubectl", "--kubeconfig", kubeconfig, "delete", "namespace", ns, "--wait=false") })
	// new-tls is released but not on the cluster yet: a typed Secret
	// needs its keys to be created, even in a dry run.
	k(strings.Split(released, "---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: new-tls")[0], "apply", "--server-side", "--field-manager=helm", "-n", ns)
	k("", "-n", ns, "scale", "deployment", "web", "--replicas=3")
	k("", "-n", ns, "set", "env", "deployment/web", "MODE=loud")
	k("", "-n", ns, "patch", "configmap", "settings", "--type", "merge", "-p", `{"data":{"a":"2"}}`, "--field-manager=kubectl-edit")
	k("", "-n", ns, "patch", "secret", "creds", "--type", "merge", "-p", `{"stringData":{"password":"set-by-hand"}}`, "--field-manager=kubectl-edit")

	owned, unchecked, err := fieldOwners(RunCombined, kubeconfig, []byte(released), ns)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Deployment web: .spec.replicas is 3, set by kubectl (scale), and would be 1",
		`Deployment web: .spec.template.spec.containers[name="web"].env[name="MODE"].value differs, set by kubectl-set (env values are not shown)`,
		"ConfigMap settings: .data.a is 2, set by kubectl-edit, and would be 1",
		"Secret creds: .data.password differs, set by kubectl-edit (its values are not shown)",
	}
	if strings.Join(owned, "\n") != strings.Join(want, "\n") || len(unchecked) != 0 {
		// The cpu request, "0.1" as released and "100m" as the server
		// stores it, is the same value, so it is not among them.
		t.Errorf("got %q and unchecked %q, want %q", owned, unchecked, want)
	}
}
