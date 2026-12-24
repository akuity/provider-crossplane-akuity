# Cluster

`Cluster` attaches a Kubernetes cluster to an Akuity Argo CD instance.

## Basic Example

```yaml
apiVersion: core.akuity.crossplane.io/v1alpha1
kind: Cluster
metadata:
  name: my-cluster
spec:
  forProvider:
    instanceRef:
      name: my-instance
    name: my-cluster
  providerConfigRef:
    name: akuity
```

## Common Fields

| Field | Description |
| --- | --- |
| `spec.forProvider.instanceRef.name` | References an `Instance` managed by Crossplane. |
| `spec.forProvider.instanceId` | Direct Akuity instance ID. Use instead of `instanceRef`. |
| `spec.forProvider.name` | Cluster name. Immutable after create. |
| `spec.forProvider.namespace` | Namespace where the Akuity agent is installed. |
| `spec.forProvider.clusterSpec` | Gateway payload for description, namespace scope, size, autoscaling, and agent settings. |
| `spec.forProvider.kubeconfigSecretRef` | Secret containing a kubeconfig under the `kubeconfig` key. |
| `spec.forProvider.enableInClusterKubeconfig` | Use the provider pod in-cluster config to install the agent. |
| `spec.forProvider.removeAgentResourcesOnDestroy` | Remove agent manifests when deleting the cluster. |

`instanceId` and `instanceRef` are immutable. Set one in new manifests. If both exist from an older stored resource, the controller resolves `instanceRef` first.

`kubeconfigSecretRef` and `enableInClusterKubeconfig` are mutually exclusive. When either is set, generated agent manifests are applied during create. Updates to the `Cluster` managed resource do not reapply generated manifests to the target cluster.

The kubeconfig must carry its credentials inline, for example `token`, `client-certificate-data`, `client-key-data` and `certificate-authority-data`. If the cluster or user that the current context selects sets `tokenFile`, `exec`, `auth-provider`, `client-certificate`, `client-key` or `certificate-authority`, the kubeconfig is rejected, because those fields reference local files or use credential plugins in the provider pod. Other contexts in the same kubeconfig are not checked.

A rejected kubeconfig makes create fail until the Secret is corrected, and delete as well when `removeAgentResourcesOnDestroy` is set; see [Lifecycle and reconciliation](../guides/lifecycle-and-reconciliation.md). Copying a rotating token inline creates a snapshot; keeping it current requires updating the Secret. To keep using credential files mounted into the provider pod, run the provider with `--allow-local-kubeconfig-credentials`.

For `enableInClusterKubeconfig: true`, install the provider with a stable,
customer-managed ServiceAccount that has permission to apply the generated
agent resources in the same cluster. Do not bind permissions to Crossplane's
generated ProviderRevision ServiceAccount names, because those names rotate
during provider upgrades. See
[In-cluster agent install RBAC](../../examples/provider/in-cluster-rbac.yaml)
and set the Provider's `spec.runtimeConfigRef.name` to `akuity-in-cluster`.
Without this RBAC, `Cluster` create fails with Kubernetes `Forbidden` errors
and the managed resource remains `Synced=False`.

## Agent Sizing

Use `clusterSpec.data.size: small`, `medium`, `large`, or `auto` for platform-native sizes.

For `auto`, set `autoscalerConfig` and keep `autoUpgradeDisabled: false`. This is the size mode where the provider continuously reconciles user-provided autoscaler bounds.

If the parent `Instance` sets an agent version pin (`pinnedAgentVersion`), leave the cluster target version (`targetVersion`) unset or equal to the pin. An unset `targetVersion` follows the pin automatically. The platform rejects any other value and the managed resource reports `Synced=False`, retrying with backoff, until the spec is corrected. The pin changes only the cluster target version; a `kustomization` image tag override (`images[].newTag`) is a separate mechanism that the pin does not update, so keep the two consistent.

For `small`, `medium`, and `large`, the platform stamps size-profile autoscaler defaults. If `autoscalerConfig` is present for those sizes, the provider treats the platform-observed values as authoritative to avoid drift.

For custom fixed resources, set `clusterSpec.data.size: custom` with `customAgentSizeConfig`. `custom` is a provider-side convenience: the provider sends platform size `large` and generated `kustomization` patches for `argocd-application-controller`, `argocd-repo-server`, and repo-server replicas. Do not combine `custom` with `autoscalerConfig`.

## Agent Federation

Set `clusterSpec.data.federation` to let the agent authenticate to the control plane with service account tokens issued by its own cluster instead of a static token:

```yaml
spec:
  forProvider:
    clusterSpec:
      data:
        federation:
          issuer: https://oidc.eks.us-west-2.amazonaws.com/id/EXAMPLE
          jwksUrl: https://oidc.eks.us-west-2.amazonaws.com/id/EXAMPLE/keys
```

Give either `jwks` (the key set as a JSON string) or `jwksUrl`; with neither, keys are discovered from the issuer. The block itself enables federation: leave `enabled` out or set it to `true`. `false` is rejected, so leave the block out to keep federation off. The organization needs the agent federation feature.

Federation needs agent version `0.5.107` or later.

Federation is one-way. Once it is enabled the settings and the agent namespace cannot be changed, and removing the block from the manifest keeps federation on. To change either, delete the cluster and register it again.

Enabling federation on an existing cluster rotates the agent credentials once. This provider applies the agent manifests during create only, so if `clusterSpec.data.autoUpgradeDisabled` is `true`, re-apply the agent manifests yourself afterwards. Until then the agent has neither the federated configuration nor the rotated credentials.

Self-hosted Akuity Platform: federation needs a platform release that accepts the block in declarative apply. An older platform accepts the request and ignores the block. The provider detects this and reports `Synced=False`. On create it also removes the cluster it added, so that no agent is installed with a static token. After the platform is upgraded, it tries again once the spec changes.

## Examples

- [Basic cluster](../../examples/argocd/cluster/basic.yaml)
- [Detailed cluster](../../examples/argocd/cluster/detailed.yaml)
- [Auto agent size](../../examples/argocd/cluster/auto-agent-size.yaml)
- [Custom agent size](../../examples/argocd/cluster/custom-agent-size.yaml)
- [In-cluster agent install](../../examples/argocd/cluster/in-cluster.yaml)
- [In-cluster agent install RBAC](../../examples/provider/in-cluster-rbac.yaml)
- [Agent federation](../../examples/argocd/cluster/federation.yaml)

For the full schema, use [doc.crds.dev](https://doc.crds.dev/github.com/akuity/provider-crossplane-akuity).
