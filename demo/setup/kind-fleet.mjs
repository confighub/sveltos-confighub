// The fleet for "AI chaos in production" on kind, standing in for production:
// a management cluster running Sveltos v1.16.1 (which registers itself
// as mgmt/mgmt) and four workload clusters registered as SveltosClusters with
// env and region labels. region=us covers two of the four: half the fleet.
//
//   node demo/setup/kind-fleet.mjs               build the fleet
//   node demo/setup/kind-fleet.mjs --refresh     register every cluster again, with a fresh token
//   node demo/setup/kind-fleet.mjs --repave [--as-new] prod-eu prod-us-1 ...
//                                                rebuild those clusters from nothing, and register them again
//   node demo/setup/kind-fleet.mjs --delete      remove it
//
// Sveltos reaches each cluster with a token that lasts 30 days; --refresh
// gives every cluster a new one without rebuilding anything.
//
// Kubeconfigs go to $AI_CHAOS_DIR (default: ~/ai-chaos, as demo/env.sh sets it).
import { spawnSync } from "node:child_process";
import { mkdirSync, writeFileSync, readFileSync, existsSync } from "node:fs";
import { join } from "node:path";
import { createHash } from "node:crypto";
import { homedir } from "node:os";
import { parseDocs } from "../../scripts/lib/proof-common.mjs";
import { manifestImages, preloadSveltosImages, withAddonController, writeDocuments } from "../../scripts/lib/per-cluster-fleet.mjs";

const W = process.env.AI_CHAOS_DIR ?? join(homedir(), "ai-chaos");
const VERSION = "v1.16.0";
const MANIFEST_URL = `https://raw.githubusercontent.com/projectsveltos/sveltos/${VERSION}/manifest/manifest.yaml`;
const MANIFEST_SHA = "5381af32cf8d0ee7c9cf2d86f17d30826ae1344b9a65208fb614f94fd55fc303";
// Sveltos v1.16.1: v1.16.0's manifest with the addon controller's security
// fix, as its Helm chart installs it (see withAddonController).
const ADDON_CONTROLLER = "docker.io/projectsveltos/addon-controller:v1.16.1";
const MGMT = "chaos-mgmt";
// name: [env, region]
const FLEET = { staging: ["staging", "eu"], "prod-eu": ["prod", "eu"], "prod-us-1": ["prod", "us"], "prod-us-2": ["prod", "us"] };
const workload = (n) => ({ kind: `chaos-${n}`, name: n, labels: { env: FLEET[n][0], region: FLEET[n][1] } });
const WORKLOADS = Object.keys(FLEET).map(workload);

function run(cmd, args, { timeout = 900_000, input } = {}) {
  const r = spawnSync(cmd, args, { encoding: "utf8", timeout, input, maxBuffer: 1 << 28 });
  if (r.status !== 0) throw new Error(`${cmd} ${args.slice(0, 6).join(" ")} failed: ${(r.stderr || r.stdout || "").slice(-800)}`);
  return r.stdout;
}
const kc = (name) => join(W, `${name}.kubeconfig`);
const k = (name, args, opts) => run("kubectl", ["--kubeconfig", kc(name), ...args], opts);
const sleep = (ms) => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
const log = (m) => console.log(`[${new Date().toISOString().slice(11, 19)}] ${m}`);

function waitReady(ns, name) {
  for (let i = 0; i < 120; i += 1) {
    const r = spawnSync("kubectl", ["--kubeconfig", kc(MGMT), "-n", ns, "get", "sveltoscluster", name, "-o", "json"], { encoding: "utf8" });
    if (r.status === 0) {
      const s = JSON.parse(r.stdout).status ?? {};
      if (s.ready === true || s.connectionStatus === "Healthy") return s;
    }
    sleep(3000);
  }
  throw new Error(`${ns}/${name} never became ready`);
}
mkdirSync(W, { recursive: true });
if (process.argv[2] === "--delete") {
  const joined = run("kind", ["get", "clusters"]).split("\n").filter((n) => /^chaos-/.test(n));
  for (const name of new Set([MGMT, ...WORKLOADS.map((w) => w.kind), ...joined])) spawnSync("kind", ["delete", "cluster", "--name", name]);
  console.log("deleted the fleet's kind clusters");
  process.exit(0);
}
const refresh = process.argv[2] === "--refresh";
const repave = process.argv[2] === "--repave";
const registerOnly = refresh || repave;
const existing = run("kind", ["get", "clusters"]).split("\n");
// --refresh registers every workload cluster of the fleet there is. The policy
// sandbox is not part of the fleet, and a cluster this script does not define
// has labels it does not know, so both are left as they are.
let registered = existing.filter((n) => /^chaos-/.test(n) && n !== MGMT && FLEET[n.slice(6)]).map((n) => workload(n.slice(6)));
// --repave deletes each named workload cluster and creates it again, empty: a
// new node, a new API server and certificate authority, nothing installed.
// Registering it again gives Sveltos the new address's credentials; what
// Sveltos then delivers is all the cluster gets back. Sveltos (measured on
// v1.16.0) keeps its
// record that every profile was delivered, and delivers nothing, unless the
// cluster is registered as a new one: --as-new deletes its SveltosCluster
// first, so that record fails and Sveltos delivers again once the cluster is
// back. No delivery profile is written.
if (repave) {
  let names = process.argv.slice(3);
  const asNew = names[0] === "--as-new";
  if (asNew) names = names.slice(1);
  if (!names.length || names.some((n) => !FLEET[n])) {
    console.error(`name the clusters to repave: ${Object.keys(FLEET).join(", ")}`);
    process.exit(2);
  }
  for (const n of names) {
    log(`repaving ${n}: deleting chaos-${n}`);
    spawnSync("kind", ["delete", "cluster", "--name", `chaos-${n}`]);
    log(`repaving ${n}: creating chaos-${n}, empty`);
    run("kind", ["create", "cluster", "--name", `chaos-${n}`, "--kubeconfig", kc(`chaos-${n}`), "--wait", "180s"]);
    if (asNew) {
      // Sveltos ignores a SveltosCluster that is back before it noticed it was
      // gone, so the job waits until it has marked the cluster's deliveries
      // failed, which takes it up to a minute or so.
      log(`repaving ${n}: registering it as a new cluster`);
      try {
        k(MGMT, ["-n", "projectsveltos", "delete", "sveltoscluster", n, "--ignore-not-found", "--wait=true", "--timeout=120s"]);
      } catch (e) {
        log(`repaving ${n}: its SveltosCluster is still going after two minutes; registering it anyway`);
      }
      const delivered = () => JSON.parse(k(MGMT, ["get", "clustersummaries", "-A", "-o", "json"])).items
        .filter((c) => c.spec?.clusterName === n)
        .some((c) => (c.status?.featureSummaries ?? []).some((f) => f.status === "Provisioned"));
      for (let i = 0; i < 40 && delivered(); i++) sleep(3000);
      if (delivered()) log(`repaving ${n}: Sveltos still holds deliveries to it as done; it may not deliver again`);
    }
  }
  registered = names.map(workload);
}
for (const name of registerOnly ? [] : [MGMT, ...WORKLOADS.map((w) => w.kind)]) {
  if (existing.includes(name)) { log(`${name} exists`); continue; }
  log(`creating ${name}`);
  run("kind", ["create", "cluster", "--name", name, "--kubeconfig", kc(name), "--wait", "180s"]);
}

if (!registerOnly) {
log("fetching the Sveltos manifest");
const fetched = run("curl", ["-fsSL", MANIFEST_URL]);
const sha = createHash("sha256").update(fetched).digest("hex");
if (sha !== MANIFEST_SHA) throw new Error(`manifest sha ${sha} differs from the lock`);
const manifest = withAddonController(fetched, VERSION, ADDON_CONTROLLER);

log("preloading Sveltos images");
preloadSveltosImages({
  clusters: [MGMT, ...WORKLOADS.map((w) => w.kind)],
  version: VERSION,
  addonControllerImage: ADDON_CONTROLLER,
  images: manifestImages(fetched),
});

log("installing Sveltos");
const docs = parseDocs(manifest);
const crds = docs.filter((d) => d.kind === "CustomResourceDefinition");
const rest = docs.filter((d) => d.kind !== "CustomResourceDefinition" && d.kind !== "ServiceMonitor");
writeDocuments(join(W, "sveltos-crds.json"), crds);
writeDocuments(join(W, "sveltos-rest.json"), rest);
k(MGMT, ["apply", "--server-side", "-f", join(W, "sveltos-crds.json")]);
for (const crd of crds) k(MGMT, ["wait", "--for=condition=Established", `crd/${crd.metadata.name}`, "--timeout=180s"]);
k(MGMT, ["apply", "--server-side", "-f", join(W, "sveltos-rest.json")]);
k(MGMT, ["-n", "projectsveltos", "wait", "--for=condition=Available", "deployment", "--all", "--timeout=900s"]);

log("waiting for mgmt/mgmt");
waitReady("mgmt", "mgmt");
}

for (const w of registerOnly ? registered : WORKLOADS) {
  log(`registering ${w.name}`);
  k(w.kind, ["apply", "-f", "-"], { input: `apiVersion: v1
kind: Namespace
metadata: {name: projectsveltos}
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: sveltos-manager, namespace: projectsveltos}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: sveltos-manager}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects: [{kind: ServiceAccount, name: sveltos-manager, namespace: projectsveltos}]
` });
  const token = k(w.kind, ["-n", "projectsveltos", "create", "token", "sveltos-manager", "--duration=720h"]).trim();
  const ca = JSON.parse(k(w.kind, ["config", "view", "--raw", "-o", "json"])).clusters[0].cluster["certificate-authority-data"];
  const kubeconfig = `apiVersion: v1
kind: Config
clusters: [{name: workload, cluster: {server: "https://${w.kind}-control-plane:6443", certificate-authority-data: ${ca}}}]
users: [{name: sveltos-manager, user: {token: ${token}}}]
contexts: [{name: workload, context: {cluster: workload, user: sveltos-manager}}]
current-context: workload
`;
  const labels = Object.entries(w.labels).map(([key, v]) => `    ${key}: ${v}`).join("\n");
  k(MGMT, ["apply", "-f", "-"], { input: `apiVersion: v1
kind: Secret
metadata: {name: ${w.name}-sveltos-kubeconfig, namespace: projectsveltos}
type: Opaque
data:
  kubeconfig: ${Buffer.from(kubeconfig).toString("base64")}
---
apiVersion: lib.projectsveltos.io/v1beta1
kind: SveltosCluster
metadata:
  name: ${w.name}
  namespace: projectsveltos
  labels:
${labels}
spec: {}
` });
  waitReady("projectsveltos", w.name);
}
log(`fleet ready; kubeconfigs in ${W}`);
