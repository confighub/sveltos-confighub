package onboard

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// A cluster rebuilt under the same name, and registered again before Sveltos
// marks it down, gets nothing from Sveltos: its ClusterSummaries still read
// Provisioned, for the cluster that was there before (docs/user/known-behaviours.md;
// demo/proof/repave-v1.18.0-2026-12-08.log). The watcher tells one cluster from
// another by the UID of its kube-system Namespace, which a cluster keeps all
// its life and a new cluster does not share. When it changes, the watcher sets
// the redeploy mark on the cluster's delivery profiles, and Sveltos delivers
// everything again within seconds.

// ClusterUIDAnnotation, on each variant Space, is the kube-system UID of the
// variant's cluster when the watcher last read it.
const ClusterUIDAnnotation = "sveltos.confighub.com/cluster-uid"

// RebuiltAnnotation, on each variant Space, is the last rebuild of its
// cluster the watcher found, and what it marked.
const RebuiltAnnotation = "sveltos.confighub.com/rebuilt"

// RedeployAnnotation is Sveltos's mark: a new value on a ClusterProfile makes
// Sveltos deploy it again to all its clusters.
const RedeployAnnotation = "profile.projectsveltos.io/redeploy"

// Rebuild is a variant whose cluster the watcher found rebuilt.
type Rebuild struct {
	Cluster string `json:"cluster"`
	Space   string `json:"space"`
	// Was and Now are the cluster's kube-system UIDs, before and now.
	Was string `json:"was"`
	Now string `json:"now"`
	// Profiles are the delivery profiles marked, with Mark; none when the
	// variant has no delivery profile on the management cluster yet.
	Profiles []string `json:"profiles"`
	Mark     string   `json:"mark,omitempty"`
	At       string   `json:"foundAt"`
	// Error says why the profiles could not be marked; the watcher tries
	// again at its next look.
	Error string `json:"error,omitempty"`
}

// readers is how many clusters the watcher reads at once: a cluster that does
// not answer costs a look up to readTimeout.
const readers = 8

const readTimeout = "10s"

// rebuilt reads the kube-system UID of each cluster with a variant Space, and
// marks the delivery profiles of each variant whose cluster's UID changed
// since the watcher last read it. A variant read for the first time has its
// UID recorded, and nothing marked.
func (w *Watcher) rebuilt(plan *Plan, clusters map[string]Cluster, spaces map[string]HubSpace, now string, report *WatchReport) {
	variants := map[string][]string{}
	for _, p := range plan.Profiles {
		for _, v := range p.Variants {
			if _, ok := spaces[v.Space]; ok {
				variants[v.ClusterKey] = append(variants[v.ClusterKey], v.Space)
			}
		}
	}
	keys := make([]string, 0, len(variants))
	for k := range variants {
		if _, ok := clusters[k]; ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	type read struct{ uid, why string }
	reads := make([]read, len(keys))
	var wg sync.WaitGroup
	slots := make(chan struct{}, readers)
	for i, key := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			uid, why := w.clusterUID(clusters[key])
			reads[i] = read{uid, why}
		}()
	}
	wg.Wait()

	for i, key := range keys {
		c, uid, why := clusters[key], reads[i].uid, reads[i].why
		if why != "" {
			if w.unreached[key] != why {
				report.Unreached = append(report.Unreached, Unreached{Cluster: c.Name, Why: why})
			}
			w.unreached[key] = why
			continue
		}
		delete(w.unreached, key)
		for _, space := range variants[key] {
			was := spaces[space].Annotations[ClusterUIDAnnotation]
			if was == uid {
				continue
			}
			annotations := map[string]string{ClusterUIDAnnotation: uid}
			if was != "" {
				r := Rebuild{Cluster: c.Name, Space: space, Was: was, Now: uid, At: now}
				r.Profiles, r.Mark, r.Error = w.markRedeploy(space, uid)
				if r.Error != "" {
					// The UID stays as it was, so the next look marks again;
					// the same failure is said once.
					if failed := uid + " " + r.Error; w.unmarked[space] != failed {
						w.unmarked[space] = failed
						report.Rebuilt = append(report.Rebuilt, r)
					}
					continue
				}
				delete(w.unmarked, space)
				report.Rebuilt = append(report.Rebuilt, r)
				doc, _ := json.Marshal(r)
				annotations[RebuiltAnnotation] = string(doc)
			}
			patch, _ := json.Marshal(map[string]any{"Annotations": annotations})
			if err := w.hub.PatchSpace(space, patch); err != nil {
				report.Recorded = append(report.Recorded, fmt.Sprintf("%s: its cluster's kube-system UID: %v", space, err))
			}
		}
	}
}

// clusterUID reads the cluster's kube-system UID through the kubeconfig
// Sveltos reaches it with, or through <KubeconfigDir>/<name>.kubeconfig when
// there is one. It says why when it cannot.
func (w *Watcher) clusterUID(c Cluster) (string, string) {
	path := ""
	if w.opts.KubeconfigDir != "" {
		if p := filepath.Join(w.opts.KubeconfigDir, c.Name+".kubeconfig"); fileExists(p) {
			path = p
		}
	}
	if path == "" {
		p, done, err := sveltosKubeconfig(w.kubectl, LiveCheck{Context: w.opts.Context, Cluster: c.Name, ClusterNamespace: c.Namespace, ClusterKind: c.Kind})
		if err != nil {
			return "", err.Error()
		}
		if done.Skipped != "" {
			// The one reason is pull mode.
			return "", "it is in pull mode, so the management cluster does not reach it: put a kubeconfig that does at <dir>/" + c.Name + ".kubeconfig and pass --kubeconfigs <dir>"
		}
		defer os.Remove(p)
		path = p
	}
	// The command comes first, so a failure names it and not the file, and
	// reads the same at each look.
	out, err := w.run("kubectl", "get", "namespace", "kube-system", "--kubeconfig", path, "--request-timeout", readTimeout, "-o", "jsonpath={.metadata.uid}")
	if err != nil {
		return "", err.Error()
	}
	uid := strings.TrimSpace(string(out))
	if uid == "" {
		return "", "its kube-system Namespace has no UID"
	}
	return uid, ""
}

// markRedeploy sets the redeploy mark on the variant's delivery profiles, so
// Sveltos delivers the variant's release to its cluster again.
func (w *Watcher) markRedeploy(space, uid string) ([]string, string, string) {
	out, err := w.kubectl("get", "clusterprofiles", "-l", VariantLabel+"="+space, "-o", "name")
	if err != nil {
		return nil, "", err.Error()
	}
	var names []string
	for _, line := range strings.Fields(string(out)) {
		names = append(names, strings.TrimPrefix(line, "clusterprofile.config.projectsveltos.io/"))
	}
	if len(names) == 0 {
		return nil, "", ""
	}
	mark := "rebuilt-" + uid
	args := append([]string{"annotate", "clusterprofile"}, names...)
	if _, err := w.kubectl(append(args, RedeployAnnotation+"="+mark, "--overwrite")...); err != nil {
		return names, mark, err.Error()
	}
	return names, mark, ""
}
