package onboard

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/confighub/sveltos-confighub/chartrender"
	"gopkg.in/yaml.v3"
)

// Runner runs a command and returns what it printed; tests stand in for
// kubectl and cub with one.
type Runner func(name string, args ...string) ([]byte, error)

// Run runs a command on this machine.
func Run(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		text := strings.TrimSpace(stderr.String())
		if i := strings.LastIndex(text, "\n"); i >= 0 {
			text = text[i+1:]
		}
		return nil, fmt.Errorf("%s %s: %s", name, strings.Join(args[:min(len(args), 3)], " "), text)
	}
	return out, nil
}

// RunCombined runs a command and returns everything it printed, standard
// output and error together, with its error: a server-side apply names its
// conflicts over several lines, which Run keeps only the last of.
func RunCombined(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// LiveCheck names one chart on one cluster: the Helm release a live profile
// installed there, and the variant unit whose releases replace it.
type LiveCheck struct {
	// Context is the management cluster's kubectl context; empty for the
	// current one.
	Context string
	// KubeconfigDir, when set, holds a <cluster>.kubeconfig for a cluster
	// whose Sveltos kubeconfig names an address only the management cluster
	// can reach.
	KubeconfigDir                          string
	ClusterKind, ClusterNamespace, Cluster string
	ReleaseNamespace, Release              string
	Space, Unit                            string
	// ChartSecrets, when set, names the management cluster's Secret, as
	// <namespace>/<name>, that holds the Secrets the chart renders, which
	// ConfigHub does not hold; they are compared with the rest.
	ChartSecrets string
	// Fields, when set, also dry-run applies each released object on the
	// cluster, and names who set each field the handover would change.
	Fields bool
	// Apply runs the dry-run applies and returns all they print; nil for
	// RunCombined.
	Apply Runner
}

// LiveResult is what the check found: a comparison, or why there was nothing
// to compare.
type LiveResult struct {
	Comparison chartrender.Comparison
	Skipped    string
	// Owned, with Fields, are the fields on the cluster that the handover
	// would change, each with who set them there.
	Owned []string
	// Unchecked, with Fields, are the objects the cluster refused to dry-run
	// apply, and why.
	Unchecked []string
}

// CompareLive compares what ConfigHub last released for a variant's unit with
// the manifest Helm recorded for the release on the cluster, reaching the
// cluster the way Sveltos does, through its kubeconfig Secret on the
// management cluster.
func CompareLive(run Runner, hub Hub, c LiveCheck) (LiveResult, error) {
	kubectl := func(args ...string) ([]byte, error) {
		if c.Context != "" {
			args = append([]string{"--context", c.Context}, args...)
		}
		return run("kubectl", args...)
	}
	path := ""
	if c.KubeconfigDir != "" {
		if p := filepath.Join(c.KubeconfigDir, c.Cluster+".kubeconfig"); fileExists(p) {
			path = p
		}
	}
	if path == "" {
		p, done, err := sveltosKubeconfig(kubectl, c)
		if err != nil || done.Skipped != "" {
			return done, err
		}
		defer os.Remove(p)
		path = p
	}

	out, err := run("kubectl", "--kubeconfig", path, "get", "secret", "-n", c.ReleaseNamespace, "-l", "owner=helm,name="+c.Release+",status=deployed", "-o", "json")
	if err != nil {
		return LiveResult{}, fmt.Errorf("reading Helm's record on the cluster: %w. If the cluster's API server is at an address only the management cluster reaches, put a kubeconfig that reaches it at <dir>/%s.kubeconfig and set CLUSTER_KUBECONFIGS=<dir>", err, c.Cluster)
	}
	secrets, err := chartSecrets(kubectl, c.ChartSecrets)
	if err != nil {
		return LiveResult{}, err
	}
	r, stored, err := compareRelease(hub, c, out, secrets)
	if err != nil || r.Skipped != "" || !c.Fields {
		return r, err
	}
	apply := c.Apply
	if apply == nil {
		apply = RunCombined
	}
	r.Owned, r.Unchecked, err = fieldOwners(apply, path, stored, c.ReleaseNamespace)
	return r, err
}

// compareManager is the field manager the dry-run applies use. It owns
// nothing on any cluster, so every field the release would change and someone
// else set is a conflict, which the API server names with its manager.
const compareManager = "cub-sveltos-compare"

// fieldOwners dry-run applies each released object on the cluster, server
// side, as compareManager, and returns each field the apply would change,
// with who set it there. The server compares values after its own defaulting
// and normalising, so a field the release states as the cluster holds it is
// not a conflict, and nor is one the release does not state. An object the
// server refuses for another reason is unchecked, with the reason.
func fieldOwners(apply Runner, kubeconfig string, stored []byte, releaseNamespace string) (owned, unchecked []string, err error) {
	dec := yaml.NewDecoder(bytes.NewReader(stored))
	for {
		var v map[string]any
		if err := dec.Decode(&v); errors.Is(err, io.EOF) {
			return owned, unchecked, nil
		} else if err != nil {
			return nil, nil, err
		}
		meta, _ := v["metadata"].(map[string]any)
		kind, _ := v["kind"].(string)
		name, _ := meta["name"].(string)
		if kind == "" || name == "" {
			continue
		}
		namespace, _ := meta["namespace"].(string)
		label := kind + " " + name
		if namespace != "" {
			label = kind + " " + namespace + "/" + name
		}
		changed, refused, err := checkObject(apply, kubeconfig, v, namespace, releaseNamespace)
		if err != nil {
			return nil, nil, fmt.Errorf("dry-run applying %s: %w", label, err)
		}
		if refused != "" {
			unchecked = append(unchecked, label+": "+refused)
			continue
		}
		for _, c := range changed {
			owned = append(owned, label+": "+c)
		}
	}
}

// checkObject dry-runs one released object on the cluster, and names each
// field the apply would take from someone else, or why the cluster refused
// it. A Secret's values are compared key by key instead: the server never
// stores stringData, so an apply that states it conflicts with whoever wrote
// it first, changed or not. A Secret not on the cluster yet is dry-run
// whole, as its type may require keys.
func checkObject(apply Runner, kubeconfig string, v map[string]any, namespace, releaseNamespace string) (changed []string, refused string, err error) {
	whole := v
	var secret map[string]string
	if v["kind"] == "Secret" {
		if secret, err = secretValues(v); err != nil {
			return nil, err.Error(), nil
		}
		v = maps.Clone(v)
		delete(v, "data")
		delete(v, "stringData")
	}
	f, err := os.CreateTemp("", "released-object-*.yaml")
	if err != nil {
		return nil, "", err
	}
	f.Close()
	defer os.Remove(f.Name())
	if err := writeYAML(f.Name(), v); err != nil {
		return nil, "", err
	}
	kubectl := func(args ...string) ([]byte, error) {
		args = append([]string{"--kubeconfig", kubeconfig}, args...)
		args = append(args, "-f", f.Name())
		if namespace == "" {
			// Helm installed it in the release's namespace; kubectl
			// leaves a cluster-scoped object's namespace alone.
			args = append(args, "-n", releaseNamespace)
		}
		return apply("kubectl", args...)
	}
	if secret != nil {
		diffs, found, err := secretChanges(kubectl, secret)
		if err != nil {
			return nil, err.Error(), nil
		}
		if !found {
			if err := writeYAML(f.Name(), whole); err != nil {
				return nil, "", err
			}
		}
		changed = diffs
	}
	dryRun := []string{"apply", "--server-side", "--dry-run=server", "--field-manager=" + compareManager}
	out, runErr := kubectl(dryRun...)
	if runErr == nil {
		return changed, "", nil
	}
	conflicts := applyConflicts(string(out))
	if len(conflicts) == 0 {
		if len(out) == 0 {
			return nil, "", runErr
		}
		return nil, firstLine(string(out)), nil
	}
	return append(changedFields(kubectl, dryRun, conflicts), changed...), "", nil
}

func writeYAML(path string, v any) error {
	doc, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	return os.WriteFile(path, doc, 0o600)
}

// changedFields names each conflicting field the apply would change, with
// who set it, its value on the cluster and the value it would get. The
// server reports a conflict whenever the released value is written
// differently from the stored one, so a cpu request of "0.1", which the
// cluster holds as "100m", conflicts with whoever set it. changedFields
// drops those: it reads the object, dry-runs the apply again forcing the
// conflicts, and drops each field that would come out as it is. If either
// cannot be read, it names every field, without values.
func changedFields(kubectl func(...string) ([]byte, error), dryRun []string, conflicts []conflict) []string {
	var before, after any
	live, err := kubectl("get", "-o", "json")
	if err == nil {
		err = decodeObject(live, &before)
	}
	if err == nil {
		var forced []byte
		forced, err = kubectl(append(dryRun, "--force-conflicts", "-o", "json")...)
		if err == nil {
			err = decodeObject(forced, &after)
		}
	}
	var changed []string
	for _, c := range conflicts {
		if err != nil {
			changed = append(changed, fmt.Sprintf("%s, set by %s", c.path, c.manager))
			continue
		}
		was, ok1 := fieldValue(before, c.path)
		would, ok2 := fieldValue(after, c.path)
		// The same value, or absent before and after: a release that states a
		// field as null, as a chart can render an unset value, conflicts with
		// whoever owns it and changes nothing.
		if ok1 == ok2 && (!ok1 || reflect.DeepEqual(was, would)) {
			continue
		}
		if strings.Contains(c.path, ".env[") {
			// An env value may be a credential.
			changed = append(changed, fmt.Sprintf("%s differs, set by %s (env values are not shown)", c.path, c.manager))
			continue
		}
		changed = append(changed, fmt.Sprintf("%s is %s, set by %s, and would be %s", c.path, fieldShown(was, ok1), c.manager, fieldShown(would, ok2)))
	}
	return changed
}

// secretValues are the values a released Secret states, by key: data
// decoded, and stringData, which wins, as the server merges them.
func secretValues(v map[string]any) (map[string]string, error) {
	values := map[string]string{}
	data, _ := v["data"].(map[string]any)
	for k, d := range data {
		s, ok := d.(string)
		b, err := base64.StdEncoding.DecodeString(s)
		if !ok || err != nil {
			return nil, fmt.Errorf("the released data.%s is not base64", k)
		}
		values[k] = string(b)
	}
	stringData, _ := v["stringData"].(map[string]any)
	for k, d := range stringData {
		values[k] = fmt.Sprint(d)
	}
	return values, nil
}

// secretChanges names each key of the Secret whose value on the cluster
// differs from the released one, with who set it, and never the values. It
// says whether the Secret is on the cluster at all.
func secretChanges(kubectl func(...string) ([]byte, error), released map[string]string) ([]string, bool, error) {
	out, err := kubectl("get", "-o", "json", "--show-managed-fields")
	if err != nil {
		if bytes.Contains(out, []byte("NotFound")) {
			return nil, false, nil
		}
		return nil, false, errors.New(firstLine(string(out)))
	}
	var live struct {
		Data     map[string]string `json:"data"`
		Metadata struct {
			ManagedFields []struct {
				Manager  string                    `json:"manager"`
				FieldsV1 map[string]map[string]any `json:"fieldsV1"`
			} `json:"managedFields"`
		} `json:"metadata"`
	}
	if err := decodeObject(out, &live); err != nil {
		return nil, true, err
	}
	keys := make([]string, 0, len(released))
	for k := range released {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var changes []string
	for _, k := range keys {
		b, ok := live.Data[k]
		value, err := base64.StdEncoding.DecodeString(b)
		if ok && err == nil && string(value) == released[k] {
			continue
		}
		if !ok {
			changes = append(changes, fmt.Sprintf(".data.%s is not on the cluster, and would be added", k))
			continue
		}
		// Whoever owns the key in data set the value there; an owner of it
		// in stringData, which the server never stores, only if none does.
		var by, viaStringData []string
		for _, m := range live.Metadata.ManagedFields {
			if _, d := m.FieldsV1["f:data"]["f:"+k]; d {
				by = append(by, m.Manager)
			} else if _, s := m.FieldsV1["f:stringData"]["f:"+k]; s {
				viaStringData = append(viaStringData, m.Manager)
			}
		}
		if len(by) == 0 {
			by = viaStringData
		}
		line := fmt.Sprintf(".data.%s differs", k)
		if len(by) > 0 {
			line += ", set by " + strings.Join(by, " or ")
		}
		changes = append(changes, line+" (its values are not shown)")
	}
	return changes, true, nil
}

// fieldShown shows a field's value in a line: a string or number as it is,
// a map or list as JSON, either cut to 40 characters.
func fieldShown(v any, found bool) string {
	if !found {
		return "absent"
	}
	s := fmt.Sprint(v)
	switch v.(type) {
	case map[string]any, []any:
		b, _ := json.Marshal(v)
		s = string(b)
	}
	if len(s) > 40 {
		s = s[:37] + "..."
	}
	return s
}

// decodeObject decodes the JSON object kubectl printed, past any warning
// printed before it: the object starts on a line of its own.
func decodeObject(out []byte, v any) error {
	i := 0
	if !bytes.HasPrefix(out, []byte("{")) {
		i = bytes.Index(out, []byte("\n{")) + 1
	}
	if i == 0 && !bytes.HasPrefix(out, []byte("{")) {
		return errors.New("no object")
	}
	return json.NewDecoder(bytes.NewReader(out[i:])).Decode(v)
}

// fieldValue finds the value at a field path as the server names it, such as
// .spec.template.spec.containers[name="web"].env[name="MODE"].value, in an
// object decoded from JSON. A map key may hold dots itself (a label such as
// app.kubernetes.io/name), so it tries each key the path could go on with.
func fieldValue(v any, path string) (any, bool) {
	if path == "" {
		return v, true
	}
	switch path[0] {
	case '.':
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		rest := path[1:]
		for k, child := range m {
			after, found := strings.CutPrefix(rest, k)
			if !found || (after != "" && after[0] != '.' && after[0] != '[') {
				continue
			}
			if got, ok := fieldValue(child, after); ok {
				return got, true
			}
		}
		return nil, false
	case '[':
		end := selectorEnd(path)
		list, ok := v.([]any)
		if end < 0 || !ok {
			return nil, false
		}
		sel, rest := path[1:end], path[end+1:]
		if i, err := strconv.Atoi(sel); err == nil {
			if i < 0 || i >= len(list) {
				return nil, false
			}
			return fieldValue(list[i], rest)
		}
		for _, item := range list {
			if matchesSelector(item, sel) {
				return fieldValue(item, rest)
			}
		}
	}
	return nil, false
}

// selectorEnd finds the "]" that closes the selector path starts with,
// skipping any in a quoted value.
func selectorEnd(path string) int {
	quoted := false
	for i := 1; i < len(path); i++ {
		switch {
		case quoted && path[i] == '\\':
			i++
		case path[i] == '"':
			quoted = !quoted
		case !quoted && path[i] == ']':
			return i
		}
	}
	return -1
}

// matchesSelector reports whether a list item is the one a selector names:
// ="value" for an item of a set, or name="web",port=80 for the item whose
// keys hold those values.
func matchesSelector(item any, sel string) bool {
	if value, ok := strings.CutPrefix(sel, "="); ok {
		var want any
		return json.Unmarshal([]byte(value), &want) == nil && reflect.DeepEqual(item, want)
	}
	m, ok := item.(map[string]any)
	if !ok {
		return false
	}
	for sel != "" {
		key, rest, ok := strings.Cut(sel, "=")
		if !ok {
			return false
		}
		// The value runs to the next comma outside quotes.
		end, quoted := len(rest), false
		for i := 0; i < len(rest); i++ {
			if rest[i] == '\\' && quoted {
				i++
			} else if rest[i] == '"' {
				quoted = !quoted
			} else if rest[i] == ',' && !quoted {
				end = i
				break
			}
		}
		var want any
		if json.Unmarshal([]byte(rest[:end]), &want) != nil || !reflect.DeepEqual(m[key], want) {
			return false
		}
		sel = strings.TrimPrefix(rest[end:], ",")
	}
	return true
}

type conflict struct{ manager, path string }

// A conflict's manager line, as kubectl prints it: conflict with "kubectl-edit"
// using v1: .data.a, or conflicts with "kubectl" with subresource "scale" using
// apps/v1:, followed by one "- <path>" line per field.
var conflictLine = regexp.MustCompile(`conflicts? with "([^"]+)"(?: with subresource "([^"]+)")?(?: using [^:\s]+)?:\s*(\.\S.*)?$`)

// applyConflicts reads the fields a server-side apply conflicts on, and their
// managers, from what kubectl printed.
func applyConflicts(out string) []conflict {
	var found []conflict
	manager := ""
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if m := conflictLine.FindStringSubmatch(l); m != nil {
			manager = m[1]
			if m[2] != "" {
				manager += " (" + m[2] + ")"
			}
			if m[3] != "" {
				found = append(found, conflict{manager, strings.TrimSpace(m[3])})
			}
			continue
		}
		if manager != "" && strings.HasPrefix(l, "- .") {
			found = append(found, conflict{manager, strings.TrimPrefix(l, "- ")})
			continue
		}
		if strings.HasPrefix(l, "Please review") {
			break
		}
	}
	return found
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimPrefix(s, "error: ")
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// sveltosKubeconfig writes, to a file only this user reads, the kubeconfig
// Sveltos reaches the cluster with: the SveltosCluster's kubeconfigName, or
// <name>-sveltos-kubeconfig, under its kubeconfigKeyName or its one key; a
// Cluster API cluster's <name>-kubeconfig, under value.
func sveltosKubeconfig(kubectl func(...string) ([]byte, error), c LiveCheck) (string, LiveResult, error) {
	secret, key := c.Cluster+"-kubeconfig", "value"
	if c.ClusterKind == "SveltosCluster" {
		out, err := kubectl("get", "sveltoscluster", "-n", c.ClusterNamespace, c.Cluster, "-o", "json")
		if err != nil {
			return "", LiveResult{}, err
		}
		var sc struct {
			Spec struct {
				KubeconfigName    string `json:"kubeconfigName"`
				KubeconfigKeyName string `json:"kubeconfigKeyName"`
				PullMode          bool   `json:"pullMode"`
			} `json:"spec"`
		}
		if err := json.Unmarshal(out, &sc); err != nil {
			return "", LiveResult{}, err
		}
		if sc.Spec.PullMode {
			return "", LiveResult{Skipped: "the cluster is in pull mode: Sveltos reaches it through its agent, so its Helm record cannot be read from the management cluster"}, nil
		}
		secret, key = c.Cluster+"-sveltos-kubeconfig", sc.Spec.KubeconfigKeyName
		if sc.Spec.KubeconfigName != "" {
			secret = sc.Spec.KubeconfigName
		}
	}
	out, err := kubectl("get", "secret", "-n", c.ClusterNamespace, secret, "-o", "json")
	if err != nil {
		return "", LiveResult{}, err
	}
	var s struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(out, &s); err != nil {
		return "", LiveResult{}, err
	}
	encoded := s.Data[key]
	if key == "" {
		for _, v := range s.Data {
			encoded = v
			break
		}
	}
	kubeconfig, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(kubeconfig) == 0 {
		return "", LiveResult{}, fmt.Errorf("no kubeconfig in Secret %s/%s", c.ClusterNamespace, secret)
	}
	f, err := os.CreateTemp("", "cluster-kubeconfig-*")
	if err != nil {
		return "", LiveResult{}, err
	}
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(kubeconfig)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", LiveResult{}, err
	}
	return f.Name(), LiveResult{}, nil
}

// compareRelease compares Helm's deployed record of the release with what
// ConfigHub last released for the variant's unit.
func compareRelease(hub Hub, c LiveCheck, out, secrets []byte) (LiveResult, []byte, error) {
	var releases struct {
		Items []struct {
			Data map[string]string `json:"data"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &releases); err != nil {
		return LiveResult{}, nil, err
	}
	if len(releases.Items) == 0 {
		return LiveResult{Skipped: "Helm has no deployed record of the release there: it was handed over already, or Helm did not install it"}, nil, nil
	}
	manifest, err := chartrender.ReleaseManifest(releases.Items[0].Data["release"])
	if err != nil {
		return LiveResult{}, nil, err
	}

	unit, err := hub.Unit(c.Space, c.Unit)
	if err != nil {
		return LiveResult{}, nil, err
	}
	if unit.Released == 0 {
		return LiveResult{}, nil, errors.New(c.Space + "/" + c.Unit + " has not been released yet: run apply.sh first")
	}
	stored, err := hub.RevisionData(c.Space, c.Unit, unit.Released)
	if err != nil {
		return LiveResult{}, nil, err
	}
	if len(secrets) > 0 {
		if len(stored) > 0 && !bytes.HasSuffix(stored, []byte("\n")) {
			stored = append(stored, '\n')
		}
		stored = append(append(stored, "---\n"...), secrets...)
	}
	cmp, err := chartrender.Compare([]byte(manifest), stored, c.ReleaseNamespace)
	if err != nil {
		return LiveResult{}, nil, err
	}
	return LiveResult{Comparison: cmp}, stored, nil
}

// chartSecrets reads the Secrets a chart renders from the management
// cluster's Secret that holds them for its delivery profiles, every key's
// content in turn; nothing when ref is empty.
func chartSecrets(kubectl func(...string) ([]byte, error), ref string) ([]byte, error) {
	if ref == "" {
		return nil, nil
	}
	ns, name, ok := strings.Cut(ref, "/")
	if !ok || ns == "" || name == "" {
		return nil, fmt.Errorf("--chart-secrets names a Secret as <namespace>/<name>, not %q", ref)
	}
	out, err := kubectl("get", "secret", "-n", ns, name, "-o", "json")
	if err != nil {
		return nil, fmt.Errorf("reading Secret %s, which holds the Secrets the chart renders, on the management cluster: %w. apply.sh writes it: run apply.sh first", ref, err)
	}
	var s struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(out, &s); err != nil {
		return nil, fmt.Errorf("reading Secret %s: %w", ref, err)
	}
	keys := make([]string, 0, len(s.Data))
	for k := range s.Data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var all []byte
	for _, k := range keys {
		b, err := base64.StdEncoding.DecodeString(s.Data[k])
		if err != nil {
			return nil, fmt.Errorf("Secret %s key %s is not base64", ref, k)
		}
		if len(all) > 0 {
			if !bytes.HasSuffix(all, []byte("\n")) {
				all = append(all, '\n')
			}
			all = append(all, "---\n"...)
		}
		all = append(all, b...)
	}
	return all, nil
}
