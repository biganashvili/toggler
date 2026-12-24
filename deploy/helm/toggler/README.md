# Toggler Helm chart

Runs the Toggler server on Kubernetes: a Deployment (two copies by default),
a Service, and optionally an Ingress, a PodDisruptionBudget (on by default)
and a Prometheus Operator ServiceMonitor.

**Postgres is not included.** Toggler's only dependency is Postgres (ADR-0004);
use a managed one or an operator you trust, and give the chart its URL.

## Install

```sh
helm install toggler oci://ghcr.io/biganashvili/charts/toggler --version <X.Y.Z> \
  --set publicURL=https://toggler.example.com \
  --set database.existingSecret=toggler-db   # a Secret with key DATABASE_URL
```

or `--set database.url=postgres://user:password@host:5432/toggler` to let the
chart create the Secret. Migrations run when the server starts, under an
advisory lock, so every copy can start at once; a copy is ready
(`/readyz`) once they are done and it follows changes.

Then open `publicURL` and create the first admin.

## Values

| Value | Default | |
|---|---|---|
| `publicURL` | required | The address users and SDKs reach the server at (`PUBLIC_URL`). Use https: session cookies get the Secure flag only then. |
| `database.url` / `database.existingSecret` | one required | The Postgres URL, or a Secret holding it (key `database.existingSecretKey`, default `DATABASE_URL`). |
| `emergencyWebhook.url` | unset | Emergency webhook (SPEC §6); needs `emergencyWebhook.secret` or `.existingSecret`. |
| `metrics.enabled` | `true` | Serves `/metrics` on the HTTP port. |
| `env` | `{}` | Any other setting from SPEC §8, e.g. `LOG_LEVEL`, `OTEL_EXPORTER_OTLP_ENDPOINT`. |
| `extraEnv` | `[]` | Full EnvVar entries, e.g. from your own Secrets. |
| `replicaCount` | `2` | Any number of copies can run. |
| `image.repository` / `image.tag` | `ghcr.io/biganashvili/toggler` / the chart's appVersion | |
| `ingress.*` | off | Standard Ingress. Streams need an idle timeout above 30s: see `values.yaml` for ingress-nginx annotations. |
| `podDisruptionBudget.*` | on, `minAvailable: 1` | |
| `serviceMonitor.*` | off | Needs the `monitoring.coreos.com` CRDs. |
| `resources`, `nodeSelector`, `tolerations`, `affinity`, `topologySpreadConstraints` | | Copies spread across nodes by default. |

`values.yaml` documents every value. The pods run as non-root with a
read-only root filesystem and no capabilities.

## Verify the chart and image

Both are signed by the release workflow with cosign, keylessly:

```sh
cosign verify ghcr.io/biganashvili/toggler:<X.Y.Z> \
  --certificate-identity-regexp '^https://github.com/biganashvili/toggler/.github/workflows/release.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

For the chart, run the same command on `ghcr.io/biganashvili/charts/toggler:<X.Y.Z>`.

## Test

`helm test <release>` checks, through the Service, that the server is ready
and serving the SDK endpoint.
