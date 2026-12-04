# Managing HostedClusters from the Hub with `hcp from-hub`

`hcp from-hub` lets you create, edit, get, and delete HostedClusters on a hosting
ManagedCluster **from the hub**, without needing direct access to the hosting
cluster's kubeconfig.

All requests flow through the `hypershift-addon-operator` HCP proxy
(`hcp.ocm.io/v1alpha1` extension API), which forwards them to the hosting
cluster via cluster-proxy.

```text
hcp CLI → hub kube-apiserver → HCP proxy → cluster-proxy → hosting cluster
```

---

## Prerequisites


| Requirement           | Notes                                                    |
| --------------------- | -------------------------------------------------------- |
| ACM / MCE hub cluster | The `hypershift-addon-operator` must be running          |
| `cluster-proxy` addon | Enabled on the hosting ManagedCluster                    |
| Hub kubeconfig        | `$KUBECONFIG`, `~/.kube/config`, or `--hub-kubeconfig`   |
| RBAC                  | `managedcluster:admin` permission on the hosting cluster |

### KubeVirt hosted clusters

Use these checks on the **hosting** cluster (for MCE local hosting, that is the hub
/`local-cluster`). `hcp from-hub create kubevirt` does not configure OpenShift
Virtualization; workers are KubeVirt VMs on the hosting cluster (or on a separate
**infra** cluster when `--infra-kubeconfig-file` is set).

| Requirement | Notes |
| ----------- | ----- |
| HyperShift on hosting cluster | MCE **`hypershift-local-hosting`** enabled when the hub is the host; `hypershift-addon` **Available** on the hosting `ManagedCluster`; HyperShift operator pods running in `hypershift` |
| OpenShift Virtualization | **HyperConverged** instance in `openshift-cnv` (Console or CLI); **`virt-api`** and **`virt-handler`** healthy. OLM subscription alone is not enough — without a HyperConverged CR, no VM workers are created |
| Nested virtualization | Worker nodes must expose KVM (**`/dev/kvm`**). On public clouds, use instance types/SKUs with nested virt enabled |
| Storage class | A StorageClass for NodePool root volumes (**`--root-volume-storage-class`**). Match volume mode/access modes to your platform (see `hcp from-hub create kubevirt --help`) |
| `clusters` namespace | Default for `hcp from-hub`; the proxy can create it on create if missing |
| Pull secret and SSH key | **`--pull-secret`** (and optionally **`--generate-ssh`**) on the CLI, or existing Secrets in the hosting namespace referenced by the HostedCluster |
| KubeVirt CAPI provider | Shipped with the HyperShift operator on MCE (no separate install) |
| AWS OIDC / cloud creds | **Not required** for KubeVirt (unlike AWS/Azure HostedClusters) |

**Verify on the hosting cluster (examples):**

```bash
# On the hub: ManagedClusterAddOn lives in the hosting ManagedCluster namespace
oc get managedclusteraddon hypershift-addon -n <hosting-cluster-name>

# On the hosting cluster
oc get deployment -n hypershift operator

# OpenShift Virtualization
oc get hyperconverged -n openshift-cnv
oc get pods -n openshift-cnv -l kubevirt.io=virt-handler

# Nested virt: pick a worker, then confirm /dev/kvm exists (expect a character device)
NODE=$(oc get nodes -l node-role.kubernetes.io/worker -o jsonpath='{.items[0].metadata.name}')
oc debug "node/${NODE}" -- chroot /host ls -l /dev/kvm

# Storage classes for VM disks
oc get storageclass
```

For hosting setup on the hub, see
[Provision Hosted Cluster on MCE Local Cluster](../planning/provision_hosted_cluster_on_mce_local_cluster.md).
Declarative examples (same platform fields) live under
[`examples/gitops-kubevirt/01-provision/`](../../examples/gitops-kubevirt/01-provision/).
Platform behaviour and troubleshooting: [HyperShift docs](https://hypershift-docs.netlify.app/).

---

## HCP proxy API (`hcp.ocm.io/v1alpha1`)

The hub manager serves this extension API on port `9443` (Service port `443`,
APIService `v1alpha1.hcp.ocm.io`, provisioned by backplane-operator). Most
resource requests require the query parameter:

| Query parameter   | Required | Description                                      |
| ----------------- | -------- | ------------------------------------------------ |
| `hostingCluster`  | yes*     | Name of the target hosting `ManagedCluster`. *Not required for collection-level `GET` (list) or `DELETE` (deletecollection) without a spoke target — those return an empty `HostedClusterList` so namespace cleanup and `oc get hostedclusters -A` are not blocked (see list rows below). Required for create, get, put, delete, patch, validate, and any spoke-backed operation. |

Base path:

```text
/apis/hcp.ocm.io/v1alpha1
```

### Endpoints

| Method | Path | Handler | Description |
| ------ | ---- | ------- | ----------- |
| `GET` | `/healthz`, `/readyz` | health | Liveness / readiness probes |
| `GET` | `/apis/hcp.ocm.io` | discovery | APIGroup document |
| `GET` | `/apis/hcp.ocm.io/v1alpha1` | discovery | APIResourceList (`hostedclusters`, `hostedclusters/resources`, `hostedclusters/finalizers`, `version`, `hostedclusters/validate`) |
| `GET` | `/namespaces/{ns}/version?hostingCluster={cluster}` | version | Return the hosting HyperShift Operator `serverVersion` and `supportedVersions` |
| `POST` | `/namespaces/{ns}/hostedclusters?hostingCluster={cluster}` | create | Create Namespace → Secrets → ExtraObjects → HostedCluster → NodePool(s) |
| `GET` | `/namespaces/{ns}/hostedclusters` | list | Without `hostingCluster`: `200` with empty `HostedClusterList`. With `hostingCluster`: `405` — use named GET on `/{name}` instead |
| `GET` | `/hostedclusters` | list | Cluster-wide list without `hostingCluster`: `200` with empty `HostedClusterList` (`oc get hostedclusters -A` compatibility) |
| `GET` | `/namespaces/{ns}/hostedclusters/{name}?hostingCluster={cluster}` | get | Return full `ResourceBundle` |
| `GET` | `/namespaces/{ns}/hostedclusters/{name}/resources?hostingCluster={cluster}` | get | Same as GET above (explicit `/resources` alias) |
| `PUT` | `/namespaces/{ns}/hostedclusters/{name}?hostingCluster={cluster}` | put | Full-replace HostedCluster + NodePools from a `ResourceBundle` |
| `PUT` | `/namespaces/{ns}/hostedclusters/{name}/resources?hostingCluster={cluster}` | put | Same as PUT above |
| `DELETE` | `/namespaces/{ns}/hostedclusters/{name}?hostingCluster={cluster}` | delete | Delete matching NodePools, then the HostedCluster |
| `PATCH` | `/namespaces/{ns}/hostedclusters/{name}/finalizers?hostingCluster={cluster}` | patch | Add or remove the CLI destroy finalizer (`openshift.io/destroy-cluster`) on the hosting `HostedCluster` |
| `GET` | `/namespaces/{ns}/hostedclusters/{name}/validate?hostingCluster={cluster}&arch=...&releaseImage=...` | validate | Dedicated pre-create validation (duplicate name + NodePool arch) — read-only, no body, no resources are applied |

`Content-Type` for create/put bodies: `application/json`. Finalizers PATCH uses `application/json` with a `FinalizersRequest` body.

For the `version` endpoint, `{ns}` is the CLI namespace (`clusters` by default)
and is retained for API compatibility. The proxy always reads
`ConfigMap/hypershift/supported-versions` from the hosting cluster.

### Request / response types

#### `VersionInfo` (GET version response)

```json
{
  "serverVersion": "<hypershift-operator-server-version>",
  "supportedVersions": ["4.17", "4.16"]
}
```

#### `CreateRequest` (POST body)

Mirrors `hcp create cluster --render` output:

```json
{
  "hostedCluster": { "...": "HostedCluster object" },
  "nodePools": [ { "...": "NodePool object" } ],
  "secrets": [ { "...": "Secret object" } ],
  "extraObjects": [ { "...": "rbac.authorization.k8s.io/v1 Role or v1 ConfigMap" } ]
}
```

| Field | Required | Notes |
| ----- | -------- | ----- |
| `hostedCluster` | yes | Full HostedCluster; `spec.pullSecret.name` / `spec.sshKey.name` must match Secrets in the request |
| `nodePools` | no | One or more NodePools (`--render` may emit several) |
| `secrets` | no | Pull secret, SSH key, cloud credential / STS secrets |
| `extraObjects` | no | Only `rbac.authorization.k8s.io/v1` Role and `v1` ConfigMap objects from `--render`. Applied in the HostedCluster namespace after Secrets and before the HostedCluster. Create failures abort the request, roll back any extra objects created in the same request, and treat 409 AlreadyExists as already present. |

The proxy validates the entire `extraObjects` list against a fixed allowlist
before writing any resources to the hosting cluster:

- `rbac.authorization.k8s.io/v1`, kind `Role`: Agent `capi-provider-role`.
- `v1`, kind `ConfigMap`: `--additional-trust-bundle` and AWS proxy CA bundles.

Every other GVK is rejected with `400 Bad Request`; the error identifies the
entry index, kind, and `apiVersion`. This includes `RoleBinding`,
`ClusterRoleBinding`, all cluster-scoped kinds, and custom API groups or versions
using the same kind names. Secrets, HostedClusters, and NodePools must use their
dedicated request fields; they are rejected if included in `extraObjects`.
The Namespace is created automatically. Adding a new rendered resource kind
requires explicitly extending the server allowlist.

`handleCreate` itself does **not** pre-check name collisions or NodePool
architecture — callers that want that should call the dedicated `/validate`
endpoint below first (`hcp from-hub create` does). Skipping `/validate` and
posting a duplicate/mismatched request directly just gets whatever error the
spoke itself returns for the underlying `POST`.

Create order on the spoke: `Namespace` (idempotent) → `Secrets` (create-or-update) → `ExtraObjects` → `HostedCluster` → `NodePool(s)`.

**Response:** `201 Created` with a `ResourceBundle` (Namespace + HostedCluster + NodePools + ExtraObjects). Secrets are never returned.

#### `GET .../hostedclusters/{name}/validate` (dedicated pre-create validation)

A standalone, read-only endpoint that runs the hosting-cluster pre-create
checks **without applying any resources and without a body**, so
`hcp from-hub create` can validate before it even starts rendering/POSTing
infrastructure (or a caller can dry-run a request on its own). Everything the
checks need is already in the path/query string:

```text
GET .../hostedclusters/{name}/validate?hostingCluster={cluster}&arch=amd64&releaseImage={image}&releaseStream={stream}
```

| Param | Required | Notes |
| ----- | -------- | ----- |
| `hostingCluster` | yes | Same as every other endpoint |
| `arch` | no | The NodePool's CPU arch (`hcp create cluster` takes a single `--arch` flag and renders one NodePool per invocation). Omit to skip the architecture check (e.g. when only checking for a name collision). |
| `releaseImage` | no | Used to recognize a multi-arch release by naming convention (image tag suffix `-multi`, e.g. `4.16.0-multi`) and skip the arch check. No pull secret is available here, so a registry manifest lookup isn't attempted — an inconclusive image is *not* treated as multi-arch. |
| `releaseStream` | no | If the stream name ends with `-multi` (e.g. `4-stable-multi`), the arch check is skipped. Either parameter can bypass the arch check. |

Multi-arch detection on this endpoint is **naming-only** (`releaseImage` tag or
`releaseStream` ends with `-multi`). There is no pull secret on GET `/validate`,
so registry manifest lookup (`IsMultiArchManifestList`) is **not** attempted
here. `hcp from-hub create` performs that check client-side using local
`--pull-secret` before calling `/validate` (see ACM-44232).

Checks, in order:

1. **Duplicate name** — GETs the HostedCluster by namespace/name (from the
   path) on the hosting cluster; if it already exists, fails with
   `409 Conflict`.
2. **Node architecture** — if `arch` was given, reads the hosting cluster's
   CPU architecture (via `/version`) and compares it against `arch`. Skipped
   entirely when `releaseImage` or `releaseStream` names a multi-arch release.
   On mismatch, fails with `400 Bad Request` naming both architectures.

**Response:** `200 OK` with a success `Status` body on pass; a Kubernetes
`Status` error body (`409`/`400`/`502`/…) on failure — same error shape as
every other HCP proxy endpoint.

**Request:** no body. `{ns}` and `{name}` come from the path; all other inputs
are query parameters.

```bash
# Duplicate-name check only (skip arch validation)
kubectl get --raw \
  '/apis/hcp.ocm.io/v1alpha1/namespaces/clusters/hostedclusters/my-cluster/validate?hostingCluster=local-cluster'

# Duplicate-name + NodePool arch check (typical hcp from-hub create preflight)
kubectl get --raw \
  '/apis/hcp.ocm.io/v1alpha1/namespaces/clusters/hostedclusters/my-cluster/validate?hostingCluster=local-cluster&arch=amd64&releaseImage=quay.io/openshift-release-dev/ocp-release:4.17.0-x86_64'

# Arch check skipped when release stream names multi-arch
kubectl get --raw \
  '/apis/hcp.ocm.io/v1alpha1/namespaces/clusters/hostedclusters/my-cluster/validate?hostingCluster=local-cluster&arch=arm64&releaseStream=4-stable-multi'
```

**Response examples:**

`200 OK` — validation passed (no resources were applied):

```json
{
  "kind": "Status",
  "apiVersion": "v1",
  "status": "Success",
  "message": "validation passed"
}
```

`409 Conflict` — HostedCluster already exists on the hosting cluster:

```json
{
  "kind": "Status",
  "apiVersion": "v1",
  "status": "Failure",
  "message": "hostedcluster clusters/my-cluster already exists",
  "reason": "Conflict",
  "code": 409
}
```

`400 Bad Request` — NodePool `arch` does not match the hosting cluster CPU
architecture (and no multi-arch release was named):

```json
{
  "kind": "Status",
  "apiVersion": "v1",
  "status": "Failure",
  "message": "multi-arch hosted cluster is not enabled and management cluster and nodepool cpu architectures do not match; please use a multi-arch release image or a multi-arch release stream - management cluster cpu arch: amd64, nodepool cpu arch: arm64",
  "reason": "BadRequest",
  "code": 400
}
```

`502 Bad Gateway` — hosting cluster `/version` could not be read (arch check
only; returned when `arch` was supplied):

```json
{
  "kind": "Status",
  "apiVersion": "v1",
  "status": "Failure",
  "message": "failed to check hosting cluster CPU arch: GET /version: ...",
  "reason": "InternalError",
  "code": 502
}
```

#### `ResourceBundle` (GET / PUT body and response)

```json
{
  "namespace": { "...": "Namespace object" },
  "hostedCluster": { "...": "HostedCluster object" },
  "nodePools": [ { "...": "NodePool object" } ],
  "extraObjects": [ { "...": "rbac.authorization.k8s.io/v1 Role or v1 ConfigMap" } ]
}
```

Secrets are never included — the HostedCluster only carries LocalObjectReferences (names). Extra objects are included on successful create responses.

PUT workflow (same idea as `kubectl edit`):

1. `GET .../hostedclusters/{name}/resources` → receive `ResourceBundle`
2. Edit fields
3. `PUT .../hostedclusters/{name}/resources` with the modified bundle

The proxy PUTs the HostedCluster and each NodePool present in the bundle (by `metadata.name`). Objects omitted from the bundle are left untouched. The response is a fresh GET of the live bundle.

#### `FinalizersRequest` (PATCH body)

Used by `hcp from-hub delete` to add or remove the CLI destroy finalizer on the hosting cluster (same as `hcp delete cluster`):

```json
{ "operation": "add" }
```

```json
{ "operation": "remove" }
```

| Field | Required | Notes |
| ----- | -------- | ----- |
| `operation` | yes | `add` appends `openshift.io/destroy-cluster` before deletion starts; `remove` drops that finalizer after AWS infra cleanup |

**Response:** `200 OK` with `{ "hostedCluster": { ... } }` reflecting the live object on the hosting cluster. Patch failures return a clear error (not a silent success).


### Common HTTP status codes

| Status | When |
| ------ | ---- |
| `400 Bad Request` | Missing `hostingCluster`, invalid JSON, missing `hostedCluster` on create, or (via `/validate`) NodePool architecture doesn't match the hosting cluster |
| `403 Forbidden` | Caller lacks `managedcluster:admin` on the hosting cluster |
| `404 Not Found` | Unknown path, HostedCluster not found on get, or `hypershift/supported-versions` ConfigMap not found |
| `405 Method Not Allowed` | Unsupported verb on a path |
| `409 Conflict` | HostedCluster name already exists on the hosting cluster (checked by `/validate`) |
| `500 Internal Server Error` | Proxy could not build its spoke client or decode a successful spoke response |
| `503 Service Unavailable` | Hosting `ManagedCluster` is missing or not Available |
| `502 Bad Gateway` | Spoke / cluster-proxy request failed or returned an unexpected HTTP status |
| `201 Created` | Successful create (body is `ResourceBundle`) |
| `200 OK` | Successful `/validate` (body is a success `Status`) |

---

## Shared flags

These flags are available on every `hcp from-hub` subcommand:


| Flag                | Default                          | Description                                                                                        |
| ------------------- | -------------------------------- | -------------------------------------------------------------------------------------------------- |
| `--hub-kubeconfig`  | `$KUBECONFIG` / `~/.kube/config` | Path to the hub cluster kubeconfig                                                                 |
| `--hosting-cluster` | *(required)*                     | Name of the hosting ManagedCluster (`hostingCluster` query param)                                  |
| `--namespace`       | `clusters`                       | Namespace for HostedCluster resources                                                              |
| `--context`         | *(current context)*              | Kubeconfig context to use                                                                          |
| `--proxy-url`       | *(empty)*                        | Connect directly to the HCP proxy for local testing. Skips hub auth and disables TLS verification. |


---

## Create

`hcp from-hub create` renders resources with the standard `hcp create cluster`
logic and applies them to the hosting cluster through the HCP proxy
(`POST .../hostedclusters` with a `CreateRequest`).

### Platform subcommands

```
hcp from-hub create <platform> [flags]
```

Supported platforms: `aws`, `azure`, `agent`, `kubevirt`, `openstack`

Each platform subcommand accepts the **same flags** as the corresponding
`hcp create cluster <platform>` command.

### How it works internally

1. Runs `hcp create cluster <platform>` in render mode (`--render --render-sensitive`) to produce YAML.
2. Parses the YAML to extract `HostedCluster`, `NodePool(s)`, `Secret`, and extra objects (`Role` or `ConfigMap`). The proxy rejects other extra-object GVKs before any spoke writes.
3. Stamps client-side labels (see [Resource labels](#resource-labels)).
4. Calls `GET .../hostedclusters/{name}/validate` (duplicate HostedCluster name, NodePool CPU architecture) before rendering/POSTing infrastructure, then POSTs a `CreateRequest` to the HCP proxy's create endpoint, which creates the resources in dependency order:
   `Namespace → Secrets → ExtraObjects → HostedCluster → NodePool(s)`

### Examples

**AWS**

```bash
hcp from-hub create aws \
  --hosting-cluster local-cluster \
  --name my-cluster \
  --release-image quay.io/openshift-release-dev/ocp-release:4.17.0-x86_64 \
  --pull-secret ./pull-secret.json \
  --base-domain example.com \
  --aws-creds ~/.aws/credentials \
  --region us-east-1 \
  --generate-ssh
```

**Azure**

```bash
hcp from-hub create azure \
  --hosting-cluster local-cluster \
  --name my-cluster \
  --release-image quay.io/openshift-release-dev/ocp-release:4.17.0-x86_64 \
  --pull-secret ./pull-secret.json \
  --azure-creds ./azure-creds.json \
  --location eastus \
  --base-domain example.com
```

**Agent**

```bash
hcp from-hub create agent \
  --hosting-cluster local-cluster \
  --name my-cluster \
  --release-image quay.io/openshift-release-dev/ocp-release:4.17.0-x86_64 \
  --pull-secret ./pull-secret.json \
  --agent-namespace hardware-provisioning \
  --base-domain example.com
```

**KubeVirt**

Complete [KubeVirt hosted cluster](#kubevirt-hosted-clusters) prerequisites on the hosting
cluster first.

```bash
hcp from-hub create kubevirt \
  --hosting-cluster local-cluster \
  --name my-kv-cluster \
  --release-image quay.io/openshift-release-dev/ocp-release:4.17.0-x86_64 \
  --pull-secret ./pull-secret.json \
  --generate-ssh \
  --root-volume-storage-class managed-csi \
  --memory 8Gi \
  --cores 4
```

Omit `--base-domain` to use the management cluster apps domain. Use
`--infra-kubeconfig-file` and `--infra-namespace` when worker VMs run on an external
infra cluster instead of the hosting cluster. See `hcp from-hub create kubevirt --help`
for storage class mapping, Multus networks, and root volume options.

---

## Get

The proxy exposes get even if your `hcp` build does not yet wrap every verb.
You can call it with `kubectl` / `curl` against the hub APIService (or `--proxy-url` in local dev):

```bash
# Get full ResourceBundle (HostedCluster + NodePools + Namespace)
kubectl get --raw \
  '/apis/hcp.ocm.io/v1alpha1/namespaces/clusters/hostedclusters/my-cluster/resources?hostingCluster=local-cluster'
```

---

## Edit

`hcp from-hub edit` works like `kubectl edit`: it fetches the live
`ResourceBundle` (`GET .../resources`), opens it in your editor, and applies a
`PUT .../resources` when you save.

```bash
hcp from-hub edit <name> --hosting-cluster <cluster>
```

### Editor selection

The editor is resolved in this order:

1. `$VISUAL`
2. `$EDITOR`
3. `vi` (Linux / macOS) or `notepad` (Windows)

Editors with arguments are supported (e.g. `VISUAL="code --wait"`).

### Edit loop behaviour


| Situation            | What happens                                                        |
| -------------------- | ------------------------------------------------------------------- |
| File saved unchanged | Exits: `Edit cancelled, no changes made.`                           |
| Invalid YAML saved   | Error is shown; editor re-opens with your edits                     |
| Server rejects PUT   | Error is prepended in a comment; editor re-opens                    |
| Valid change saved   | Bundle applied; prints `hostedcluster/<name> edited`                |


### Example

```bash
# Uses $VISUAL or $EDITOR; falls back to vi
hcp from-hub edit my-cluster --hosting-cluster local-cluster

# Explicit editor
EDITOR=nano hcp from-hub edit my-cluster --hosting-cluster local-cluster
```

---

## Delete

```bash
hcp from-hub delete <name> --hosting-cluster <cluster>
```

Sends a `DELETE` to the HCP proxy, which deletes NodePools whose
`spec.clusterName` matches, then deletes the HostedCluster on the hosting
cluster.

### Example

```bash
hcp from-hub delete my-cluster --hosting-cluster local-cluster
```

---

## Resource labels

Every resource created through `hcp from-hub create` / `POST` carries these labels on
the hosting cluster:


| Label                      | Value          | Set by             |
| -------------------------- | -------------- | ------------------ |
| `hcp.ocm.io/created-via`   | `hcp-from-hub` | HCP proxy (server) |
| `hcp.ocm.io/created-by`    | `from-hub-cli` | `hcp` CLI (client) |
| `hcp.ocm.io/hostedcluster` | `<name>`       | both               |


This lets you find all resources belonging to a cluster:

```bash
kubectl get secrets,hostedclusters,nodepools,roles,configmaps \
  -l hcp.ocm.io/hostedcluster=my-cluster -A
```

---

## Authentication and authorization

### Production (hub cluster with ACM/MCE)

Your hub kubeconfig credentials are used to authenticate against the hub
kube-apiserver. The kube-apiserver injects your identity as
`X-Remote-User` / `X-Remote-Group` headers before forwarding to the HCP proxy.

The proxy:

1. Checks that you hold `managedcluster:admin` on the target hosting cluster
   via the `clusterview.open-cluster-management.io` API.
2. Forwards the request through cluster-proxy:
   - **`local-cluster`:** sends `Impersonate-User` / `Impersonate-Group` so the
     hub API enforces your user RBAC (the hub token is valid there).
   - **Remote hosting cluster:** does **not** send `Impersonate-*`. cluster-proxy
     service-proxy would otherwise forward the hub token unchanged and the
     spoke API returns **401 Unauthorized**. The spoke runs the request as
     `cluster:hub:system:serviceaccount:multicluster-engine:hypershift-addon-manager-sa`
     (bound to ClusterRole `acm-hcp-hosting:admin` by the hypershift-addon agent).
     Hub `managedcluster:admin` remains the user authorization gate.

### Local development (kind / non-ACM)

When `clusterview.open-cluster-management.io` is not installed (e.g. kind),
the permission check is skipped non-fatally and any authenticated user can call
the proxy.

---

## Service URL resolution

At startup the HCP proxy resolves in-cluster dependency URLs:

| Dependency | Env overrides | Namespace |
| ---------- | ------------- | --------- |
| cluster-proxy | `CLUSTER_PROXY_URL` | Operator pod NS (`POD_NAMESPACE`) — Route, else Service `cluster-proxy-addon-user` |

---

## Local development

Use `--proxy-url` to bypass the hub kube-apiserver and talk directly to the
HCP proxy. This is useful when the proxy is exposed via `kubectl port-forward`
or run as a local binary.

```bash
# 1. Port-forward the proxy from a kind cluster
kubectl port-forward -n multicluster-engine \
  svc/hypershift-addon-hcp-proxy 8443:443

# 2. Hit the API directly
curl -k "https://localhost:8443/apis/hcp.ocm.io/v1alpha1" | jq .

curl -k \
  "https://localhost:8443/apis/hcp.ocm.io/v1alpha1/namespaces/clusters/hostedclusters?hostingCluster=local-cluster"

curl -k \
  "https://localhost:8443/apis/hcp.ocm.io/v1alpha1/namespaces/clusters/hostedclusters/my-cluster/resources?hostingCluster=local-cluster"

# 3. Or use the CLI against the same proxy
hcp from-hub create agent \
  --proxy-url https://localhost:8443 \
  --hosting-cluster local-cluster \
  --name my-cluster \
  --pull-secret ./pull-secret.json \
  --agent-namespace hardware-provisioning

hcp from-hub edit my-cluster \
  --proxy-url https://localhost:8443 \
  --hosting-cluster local-cluster

hcp from-hub delete my-cluster \
  --proxy-url https://localhost:8443 \
  --hosting-cluster local-cluster
```

!!! note
    `--proxy-url` skips hub kube-apiserver authentication and disables TLS
    verification (the proxy uses a self-signed certificate in local
    environments). Do not use this flag in production.
