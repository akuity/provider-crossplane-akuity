# provider-crossplane-akuity

The `provider-crossplane-akuity` repository is the Crossplane infrastructure
provider for [Akuity Platform](https://akuity.io/akuity-platform/). It installs
Kubernetes CRDs and controllers that let Crossplane manage Akuity resources
from managed resource specs.

## Documentation

Start with [docs/index.md](./docs/index.md). The docs include provider setup,
resource pages, and focused guides for secrets, ConfigMaps, Config Management
Plugins, declarative resources, and reconciliation behavior.

## Quick Start

Install Crossplane, replace `REPLACE_WITH_VERSION` in
[examples/provider/provider.yaml](./examples/provider/provider.yaml), then
install the provider:

```shell
kubectl apply -f examples/provider/provider.yaml
kubectl get providers.pkg.crossplane.io
```

Create the provider credentials Secret. Either edit and apply
[examples/provider/credentials-secret.yaml](./examples/provider/credentials-secret.yaml),
or create it from a local credentials file. The `credentials` key must contain
JSON with `apiKeyId` and `apiKeySecret`:

```shell
kubectl -n crossplane-system create secret generic akuity-provider-secret \
  --from-file=credentials=./akuity-credentials.json
```

Edit [examples/provider/config.yaml](./examples/provider/config.yaml) with your
Akuity organization ID, then apply it:

```shell
kubectl apply -f examples/provider/config.yaml
```

Create an Argo CD instance:

```shell
kubectl apply -f examples/argocd/instance/basic.yaml
kubectl get instances.core.akuity.crossplane.io
```

## Managed Resources

All managed resources are cluster-scoped and live in
`core.akuity.crossplane.io/v1alpha1`.

| Resource | Purpose | Examples |
| --- | --- | --- |
| `Instance` | Akuity Argo CD instance. | [examples/argocd/instance](./examples/argocd/instance) |
| `Cluster` | Kubernetes cluster attached to an Argo CD instance. | [examples/argocd/cluster](./examples/argocd/cluster) |
| `InstanceIpAllowList` | Standalone Argo CD instance IP allow list. | [examples/argocd/instanceipallowlist](./examples/argocd/instanceipallowlist) |
| `KargoInstance` | Akuity Kargo instance. | [examples/kargo/kargoinstance](./examples/kargo/kargoinstance) |
| `KargoAgent` | Kargo agent attached to a Kargo instance. | [examples/kargo/kargoagent](./examples/kargo/kargoagent) |
| `KargoDefaultShardAgent` | Default shard agent binding for a Kargo instance. | [examples/kargo/kargodefaultshardagent](./examples/kargo/kargodefaultshardagent) |

For the full CRD schema, use
[doc.crds.dev/github.com/akuity/provider-crossplane-akuity](https://doc.crds.dev/github.com/akuity/provider-crossplane-akuity).

## Crossplane Compatibility

- Crossplane 1.19.x and 2.x are supported by the same provider artifact.
- `spec.crossplane.version: ">=v1.19.0"` is declared in
  [package/crossplane.yaml](./package/crossplane.yaml).
- The provider declares the `safe-start` capability (Crossplane 2.x); 1.x
  cores ignore it as a no-op.
- `v1alpha1` manifests remain supported. Check the upgrade notes below for
  retired settings to remove from older manifests.

## Provider Behavior

- **`managementPolicies` (beta):** every managed resource accepts the
  Crossplane `spec.managementPolicies` list, which scopes the operations the
  controller may perform on the external Akuity resource. `["*"]` (default)
  allows the full create/update/delete loop; `["Observe"]` makes the resource
  read-only — the provider syncs `.status.atProvider` and never writes to the
  Akuity API. Use it to import an existing Akuity resource without risk of
  drift-correction. See
  [Lifecycle and Reconciliation](./docs/guides/lifecycle-and-reconciliation.md)
  for the full policy matrix.
- **`deletionPolicy: Orphan`** leaves the Akuity-side resource in place when
  the Kubernetes managed resource is deleted.
- **Agent installs are one-shot.** `Cluster` and `KargoAgent` apply
  Akuity-generated install manifests during create when a kubeconfig source
  is configured. Updates do not reapply those manifests; recreate the MR or
  reapply manually.
- **External Secret Stores (ESS) is not supported.** The runtime-v2 provider
  rejects `publishConnectionDetailsTo` and `StoreConfig`. Use
  external-secrets-operator, provider-vault, or provider-sops instead.

## Upgrading from v0.3.x

- The v2 runtime does not support ESS connection publishing. Migrate any
  manifests using `publishConnectionDetailsTo` or `StoreConfig` before
  installing v2.0.0; the controller rejects them at apply.
- Reapplying existing v1alpha1 `Instance`, `Cluster`, `KargoInstance`,
  `KargoAgent`, `KargoDefaultShardAgent`, and `InstanceIpAllowList` manifests
  is sufficient; no schema changes affect the upgrade path.

## Legacy AI Assistant removal

The retired `spec.forProvider.argocd.spec.instanceSpec.assistantExtensionEnabled`
setting has been removed from the `Instance` CRD and is no longer reported in
`status.atProvider`. Remove it from managed resource manifests before upgrading.
The provider ignores this field when older platform versions return it; other
extension settings continue to be managed normally. Existing instances do not
need to be recreated.

## Local Development

### Crossplane

For general Crossplane getting started guides, installation, deployment, and administration, see
the Crossplane [Documentation](https://crossplane.io/docs).

### Generating the Akuity resource CRDs

To generate the CRDs used by Crossplane for Akuity resources:

`make generate`

The CRDs are generated from the types defined in [apis/core/v1alpha1/](./apis/core/v1alpha1/).

### Running the provider locally

To run the Crossplane provider locally using a Kind cluster and apply the CRDs generated above:

`make dev`

It creates (or reuses) the `local-dev` Kind cluster, installs Crossplane, applies the CRDs and
runs the provider out-of-cluster. `make dev-clean` deletes the cluster again.

If you need to make changes to the CRDs, you can regenerate them and apply them to the already
running cluster:

```
make generate
kubectl apply -f package/crds/
```

If you need to make changes to the provider Go code, you can Ctrl-C to quit the binary
started with `make dev` and start it again to include your changes:

`make run`

To run the provider in-cluster as a Crossplane package built from your working tree instead:

`make local-deploy`

It builds the provider package, creates (or reuses) the `local-dev` Kind cluster, installs Crossplane,
deploys the locally built package and waits for it to become healthy.

### Testing

- `make test` - unit, converter round-trip, drift-helper, and reason-classifier suites.
- `make test-envtest` - boots a real Kubernetes apiserver via `envtest` and validates the generated CRD CEL rules end-to-end (instance-id vs instance-ref, immutability, at-least-one). Requires the `envtest` assets managed by `setup-envtest`; the Makefile target installs them on first run.
- `make test-acc` - runs the controllers in the test process, with an `envtest` apiserver, against a real Akuity Platform, and checks each resource on the platform through create, update and delete. It creates and deletes Argo CD and Kargo instances in the organization. Set `AKUITY_SERVER_URL`, `AKUITY_ORG_NAME`, `AKUITY_API_KEY_ID`, `AKUITY_API_KEY_SECRET`, `AKUITY_ARGOCD_INSTANCE_VERSION` and `AKUITY_KARGO_VERSION`; `AKUITY_SKIP_TLS_VERIFY=true` accepts a self-signed certificate. The target sets `AKUITY_PROVIDER_ENABLE_VALIDATION_METRICS=true` to check for unexpected API writes; set it yourself when running the acceptance tests directly with `go test`.
- `make example-lint` - validates the manifests under `examples/` (except `examples/provider/`) against the CRDs with kubectl-validate, including the create-time CEL rules.
- `make lint` - golangci-lint (v2.14.0 pin).
- `make e2e` - runs `make local-deploy` and `make workload.up`, then [uptest](https://github.com/crossplane/uptest) against real Akuity Platform resources. Set `UPTEST_EXAMPLE_LIST` (comma-separated example files, never `examples/provider/`), `UPTEST_CLOUD_CREDENTIALS` (`{"apiKeyId":"...","apiKeySecret":"..."}`) and `UPTEST_AKUITY_ORGANIZATION_ID`, plus `UPTEST_DATASOURCE_PATH` pointing at a YAML file with `akuity_workspace: <workspace name or ID>` (used by the KargoAgent examples); optionally `UPTEST_AKUITY_SERVER_URL` (e.g. `https://eu.akuity.cloud`). `cluster/test/setup.sh` turns them into the `default` and `akuity` ProviderConfigs and runs the provider as the ServiceAccount from `examples/provider/in-cluster-rbac.yaml`, so `examples/argocd/cluster/in-cluster.yaml` can install its agent. `make workload.up` creates a second Kind cluster (`local-dev-workload`) and stores its kubeconfig in the `crossplane-system/workload-kubeconfig` Secret, which the other Cluster examples and the self-hosted KargoAgent examples install their agents into. Agents also install cluster-scoped resources such as CRDs, so run each agent-installing example in its own uptest run. Run `make uptest` alone to retest on an already deployed cluster; `make controlplane.down` deletes both clusters.

## Report a Bug

For filing bugs, suggesting improvements, or requesting new features, please
open an [issue](https://github.com/akuity/provider-crossplane-akuity/issues).
