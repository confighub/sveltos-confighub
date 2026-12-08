package cmd

import (
	"strings"
	"testing"
)

// ConfigHub removed workers in v0.10.0, and cub v0.11.33 has no --worker on
// cub function. check's --worker says so, and names --channel, before it asks
// ConfigHub anything.
func TestCheckWorkerSaysChannel(t *testing.T) {
	root := newRoot()
	root.SilenceUsage, root.SilenceErrors = true, true
	root.SetArgs([]string{"check", "--change-order", "base/order", "--stage", "prod", "--worker", "policies/kyverno-checker", "vet-kyverno-server"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "removed workers") || !strings.Contains(err.Error(), "--channel <space>/<channel>") {
		t.Fatalf("--worker should say workers are gone and name --channel: %v", err)
	}
	// --channel names where a function runs, so it cannot go with the sandbox.
	sandbox := newRoot()
	sandbox.SilenceUsage, sandbox.SilenceErrors = true, true
	sandbox.SetArgs([]string{"check", "--change-order", "base/order", "--stage", "prod", "--channel", "policies/kyverno-checker", "--sandbox-kubeconfig", "s.kubeconfig", "--policy", "p.yaml"})
	if err := sandbox.Execute(); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("--channel with the sandbox is refused: %v", err)
	}

	found := false
	for _, c := range root.Commands() {
		if c.Name() != "check" {
			continue
		}
		found = true
		if c.Flags().Lookup("channel") == nil {
			t.Error("check has --channel")
		}
		if w := c.Flags().Lookup("worker"); w == nil || !w.Hidden {
			t.Error("check keeps --worker, hidden, only to say it is gone")
		}
		if strings.Contains(c.Long, "--worker") || strings.Contains(c.Use, "--worker") {
			t.Error("check's help no longer shows --worker")
		}
	}
	if !found {
		t.Error("no check command")
	}
}
