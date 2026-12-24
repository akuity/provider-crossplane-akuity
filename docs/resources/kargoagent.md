# KargoAgent

`KargoAgent` manages a Kargo agent attached to a Kargo instance.

## Basic Example

```yaml
apiVersion: core.akuity.crossplane.io/v1alpha1
kind: KargoAgent
metadata:
  name: my-kargo-agent
spec:
  forProvider:
    kargoInstanceRef:
      name: my-kargo
    name: my-kargo-agent
  providerConfigRef:
    name: akuity
```

## Common Fields

| Field | Description |
| --- | --- |
| `spec.forProvider.kargoInstanceRef.name` | References a `KargoInstance` managed by Crossplane. |
| `spec.forProvider.kargoInstanceId` | Direct Akuity Kargo instance ID. Use instead of `kargoInstanceRef`. |
| `spec.forProvider.workspace` | Workspace ID or name. Inherits from the referenced Kargo instance when omitted with `kargoInstanceRef`. |
| `spec.forProvider.name` | Agent name. Immutable after create. |
| `spec.forProvider.namespace` | Namespace where the agent is installed. |
| `spec.forProvider.kargoAgentSpec` | Agent payload for description, size, mode, autoscaling, remote Argo CD, and install customizations. |
| `spec.forProvider.remoteArgocdRef.name` | References an `Instance` managed by Crossplane. Fills `kargoAgentSpec.data.remoteArgocd` with its Akuity Argo CD instance ID. Immutable once set. |
| `spec.forProvider.kubeconfigSecretRef` | Secret containing a kubeconfig under the `kubeconfig` key. |
| `spec.forProvider.enableInClusterKubeconfig` | Use provider pod in-cluster config to install manifests. |
| `spec.forProvider.removeAgentResourcesOnDestroy` | Remove installed agent manifests during delete. |

`kargoInstanceId` and `kargoInstanceRef` are immutable. Set one in new manifests. Existing both-set resources are accepted for upgrade compatibility and the controller resolves the reference first.

`kubeconfigSecretRef` and `enableInClusterKubeconfig` are mutually exclusive. When either is set, generated agent manifests are applied during create. Updates to the `KargoAgent` managed resource do not reapply generated manifests to the target cluster.

The kubeconfig must carry its credentials inline, for example `token`, `client-certificate-data`, `client-key-data` and `certificate-authority-data`. If the cluster or user that the current context selects sets `tokenFile`, `exec`, `auth-provider`, `client-certificate`, `client-key` or `certificate-authority`, the kubeconfig is rejected, because those fields reference local files or use credential plugins in the provider pod. Other contexts in the same kubeconfig are not checked.

A rejected kubeconfig makes create fail until the Secret is corrected, and delete as well when `removeAgentResourcesOnDestroy` is set; see [Lifecycle and reconciliation](../guides/lifecycle-and-reconciliation.md). Copying a rotating token inline creates a snapshot; keeping it current requires updating the Secret. To keep using credential files mounted into the provider pod, run the provider with `--allow-local-kubeconfig-credentials`.

`kargoAgentSpec.data.akuityManaged` is immutable after create because the Akuity API ignores updates to that field.

## Akuity-Managed And Self-Hosted Agents

For Akuity-managed agents, set `akuityManaged: true` and either `remoteArgocdRef` to an `Instance` managed by Crossplane, or `kargoAgentSpec.data.remoteArgocd` to the Akuity Argo CD instance ID from `Instance.status.atProvider.id`, not the Crossplane `Instance` managed resource name. `remoteArgocd` wins when both are set. Do not set self-hosted customization fields such as `size`, `targetVersion`, `kustomization`, `argocdNamespace`, `selfManagedArgocdUrl`, `allowedJobSa`, or `autoscalerConfig`; the platform owns or rejects those fields for Akuity-managed agents.

For self-hosted agents, set `akuityManaged: false`, provide the self-managed Argo CD connection details, and use agent versions such as `0.5.88` without a leading `v`. Autoscaler bounds are intended for `size: auto`.

If the parent `KargoInstance` sets an agent version pin (`pinnedAgentVersion`), leave the agent target version (`targetVersion`) unset or equal to the pin for self-hosted agents. An unset `targetVersion` follows the pin automatically; any other value is rejected and the managed resource reports `Synced=False`, retrying with backoff, until the spec is corrected. Akuity-managed agents always run the latest agent and are not pinned.

For custom fixed controller resources on a self-hosted agent, set `kargoAgentSpec.data.size: custom` with `customAgentSizeConfig.kargoController`. `custom` is a provider-side convenience: the provider sends platform size `large` and generated `kustomization` patches for `Deployment/kargo-controller-<agent-name>`. Do not combine `custom` with `autoscalerConfig`, and do not use it with `akuityManaged: true`.

## Agent Federation

Set `kargoAgentSpec.data.federation` to let the agent authenticate to the control plane with service account tokens issued by its own cluster instead of a static token:

```yaml
spec:
  forProvider:
    kargoAgentSpec:
      data:
        federation:
          issuer: https://oidc.eks.us-west-2.amazonaws.com/id/EXAMPLE
          jwksUrl: https://oidc.eks.us-west-2.amazonaws.com/id/EXAMPLE/keys
          promotionServiceAccounts:
            - kargo-promoter
```

Give either `jwks` (the key set as a JSON string) or `jwksUrl`; with neither, keys are discovered from the issuer. `promotionServiceAccounts` lists extra service accounts, besides the default one, that promotion pods may run as. The block itself enables federation: leave `enabled` out or set it to `true`. `false` is rejected, so leave the block out to keep federation off. The organization needs the agent federation feature.

Federation needs agent version `0.5.107` or later, and a Kargo version at or above the minimum for its minor version:

| Kargo | Minimum |
| --- | --- |
| 1.9 | `1.9.17-ak.1` |
| 1.10 | `1.10.17-ak.1` |
| 1.11 | `1.11.10-ak.1` |
| 1.12 | `1.12.6-ak.1` |

Federation is one-way. Once it is enabled the settings and the agent namespace cannot be changed, and removing the block from the manifest keeps federation on. To change either, delete the agent and register it again.

Enabling federation on an existing agent rotates the agent credentials once. This provider applies the agent manifests during create only, so if `kargoAgentSpec.data.autoUpgradeDisabled` is `true`, re-apply the agent manifests yourself afterwards. Until then the agent has neither the federated configuration nor the rotated credentials.

Self-hosted Akuity Platform: federation needs a platform release that accepts the block in declarative apply. An older platform accepts the request and ignores the block. The provider detects this and reports `Synced=False`. On create it also removes the agent it added, so that no agent is installed with a static token. After the platform is upgraded, it tries again once the spec changes.

## Examples

- [Basic agent](../../examples/kargo/kargoagent/basic.yaml)
- [Detailed agent](../../examples/kargo/kargoagent/detailed.yaml)
- [Autoscaled agent](../../examples/kargo/kargoagent/autoscaler.yaml)
- [Custom agent size](../../examples/kargo/kargoagent/custom-agent-size.yaml)
- [Akuity-managed agent](../../examples/kargo/kargoagent/akuity-managed.yaml)
- [Self-hosted agent](../../examples/kargo/kargoagent/self-hosted.yaml)
- [Agent federation](../../examples/kargo/kargoagent/federation.yaml)

For the full schema, use [doc.crds.dev](https://doc.crds.dev/github.com/akuity/provider-crossplane-akuity).
