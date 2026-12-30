# ProviderConfig

`ProviderConfig` configures Akuity API access for every managed resource that references it.

```yaml
apiVersion: akuity.crossplane.io/v1alpha1
kind: ProviderConfig
metadata:
  name: akuity
spec:
  organizationId: REPLACE_ME
  credentialsSecretRef:
    namespace: crossplane-system
    name: akuity-provider-secret
    key: credentials
```

## Fields

| Field | Required | Description |
| --- | --- | --- |
| `spec.organizationId` | Yes | Akuity organization ID used for all API calls. |
| `spec.credentialsSecretRef` | Yes | Secret key containing JSON with `apiKeyId` and `apiKeySecret`. |
| `spec.serverUrl` | No | Akuity API URL. Defaults to `https://akuity.cloud` (US region). For the EU region, set `https://eu.akuity.cloud`. |
| `spec.skipTlsVerify` | No | Disables TLS certificate verification. Defaults to `false`. Use only for local or test environments. |

## Connection warnings

Use HTTPS with certificate verification enabled to protect API credentials. The provider records an `InsecureConnection` warning event on the ProviderConfig when:

- `serverUrl` uses `http://`, which sends API credentials without encryption.
- `skipTlsVerify` is `true`, which disables server certificate verification.

Both settings remain supported. View the warning with `kubectl describe providerconfig <name>`.

## Examples

- [Provider install](../../examples/provider/provider.yaml)
- [Credentials Secret](../../examples/provider/credentials-secret.yaml)
- [ProviderConfig](../../examples/provider/config.yaml)
