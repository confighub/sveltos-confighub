// The Meridian slice on kind: a management cluster running stock Sveltos
// v1.18.0 (which registers itself as mgmt/mgmt) and Meridian's four shared
// eu-central clusters that Kyverno is placed on, registered as SveltosClusters
// with Meridian's region, class and department labels. --join registers one
// more, eu-central-prod3 unless named, the way a new cluster joins.
//
//   node examples/meridian-slice/kind-fleet.mjs               build the fleet
//   node examples/meridian-slice/kind-fleet.mjs --join        register eu-central-prod3
//   node examples/meridian-slice/kind-fleet.mjs --join uat2   register eu-central-uat2
//   node examples/meridian-slice/kind-fleet.mjs --refresh     register every cluster again, with a fresh token
//   node examples/meridian-slice/kind-fleet.mjs --delete      remove it
//
// Sveltos reaches each cluster with a token that lasts 30 days; --refresh
// gives every cluster a new one without rebuilding anything.
//
// Kubeconfigs go to $MERIDIAN_SLICE_DIR (default: $TMPDIR/sveltos-meridian-slice).
import { spawnSync } from "node:child_process";
import { mkdirSync, writeFileSync, readFileSync, existsSync } from "node:fs";
import { join } from "node:path";
import { createHash } from "node:crypto";
import { tmpdir } from "node:os";
import { parseDocs } from "../../scripts/lib/proof-common.mjs";
import { manifestImages, preloadSveltosImages, withAddonController, writeDocuments } from "../../scripts/lib/per-cluster-fleet.mjs";

const W = process.env.MERIDIAN_SLICE_DIR ?? join(tmpdir(), "sveltos-meridian-slice");
const VERSION = "v1.18.0";
const MANIFEST_URL = `https://raw.githubusercontent.com/projectsveltos/sveltos/${VERSION}/manifest/manifest.yaml`;
const MANIFEST_SHA = "b168d0c0e11afe289341f6f8c7dfc34458c504dd4fd17eb6bf5583d02d6629d3";
// The manifest's own addon controller. A patch release of the addon
// controller alone, as v1.16.1 was, goes here (see withAddonController).
const ADDON_CONTROLLER = `docker.io/projectsveltos/addon-controller:${VERSION}`;
const MGMT = "mer-mgmt";
const WORKLOADS = ["test1", "uat1", "prod1", "prod2"].map((n) => ({
  kind: `mer-${n}`,
  name: `eu-central-${n}`,
  labels: { region: "eu-central", class: n.replace(/[0-9]+$/, ""), department: "shared" },
}));
const workload = (n) => ({ kind: `mer-${n}`, name: `eu-central-${n}`, labels: { region: "eu-central", class: n.replace(/[0-9]+$/, ""), department: "shared" } });
const joining = process.argv[2] === "--join" ? (process.argv[3] ?? "prod3") : "prod3";
const JOINER = workload(joining);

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
  const joined = run("kind", ["get", "clusters"]).split("\n").filter((n) => /^mer-/.test(n));
  for (const name of new Set([MGMT, ...WORKLOADS.map((w) => w.kind), ...joined])) spawnSync("kind", ["delete", "cluster", "--name", name]);
  console.log("deleted the fleet's kind clusters");
  process.exit(0);
}
const refresh = process.argv[2] === "--refresh";
const registerOnly = process.argv[2] === "--join" || refresh;
const existing = run("kind", ["get", "clusters"]).split("\n");
// --refresh registers every workload cluster there is, those that joined too.
const registered = refresh ? existing.filter((n) => /^mer-/.test(n) && n !== MGMT).map((n) => workload(n.slice(4))) : [JOINER];
for (const name of refresh ? [] : registerOnly ? [JOINER.kind] : [MGMT, ...WORKLOADS.map((w) => w.kind)]) {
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
