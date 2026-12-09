package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// without-secrets prints a rendering without its Secrets, names each one by
// its keys on stderr, and writes them, when asked, to a file only its owner
// can read.
func TestWithoutSecrets(t *testing.T) {
	rendering := "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: app\n---\n# Source: app/templates/secret.yaml\napiVersion: v1\nkind: Secret\nmetadata:\n  name: creds\n  namespace: app\ndata:\n  password: aHVudGVyMg==\n---\n# Source: app/templates/deploy.yaml\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: app\n"
	to := filepath.Join(t.TempDir(), "secrets.yaml")
	root := newRoot()
	var out, errs bytes.Buffer
	root.SetIn(strings.NewReader(rendering))
	root.SetOut(&out)
	root.SetErr(&errs)
	root.SetArgs([]string{"without-secrets", "--secrets-to", to})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if out.String() != "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: app\n---\n# Source: app/templates/deploy.yaml\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: app\n" {
		t.Errorf("the rest, as rendered:\n%s", out.String())
	}
	if errs.String() != "dropped Secret app/creds (keys password)\n" || strings.Contains(errs.String(), "aHVudGVyMg") {
		t.Errorf("each Secret by its keys: %q", errs.String())
	}
	data, err := os.ReadFile(to)
	info, _ := os.Stat(to)
	if err != nil || !strings.Contains(string(data), "password: aHVudGVyMg==") || info.Mode().Perm() != 0o600 {
		t.Errorf("the Secrets, readable by their owner alone: %v %v\n%s", err, info.Mode(), data)
	}
}

// Empty input, as when the rendering failed in a pipe, is an error, and a
// rendering with no Secret writes no Secrets file.
func TestWithoutSecretsRefusesNothing(t *testing.T) {
	root := newRoot()
	root.SetIn(strings.NewReader(""))
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"without-secrets"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "did the rendering fail") {
		t.Errorf("empty input: %v", err)
	}
	to := filepath.Join(t.TempDir(), "secrets.yaml")
	root = newRoot()
	var errs bytes.Buffer
	root.SetIn(strings.NewReader("kind: ConfigMap\nmetadata: {name: a}\n"))
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&errs)
	root.SetArgs([]string{"without-secrets", "--secrets-to", to})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) || !strings.Contains(errs.String(), "holds no Secret") {
		t.Errorf("no Secret, no file: %v %q", err, errs.String())
	}
}
