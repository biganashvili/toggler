# Install and configure

Toggler is one container image and a Postgres database. The image runs on `amd64` and `arm64`.

## Kubernetes

The Helm chart runs two copies by default. It doesn't include Postgres, so create a database first and put its URL in a Secret:

```shell
kubectl create secret generic toggler-db \
  --from-literal=DATABASE_URL='postgres://user:password@host:5432/toggler'

helm install toggler oci://ghcr.io/biganashvili/charts/toggler --version 0.1.1 \
  --set publicURL=https://toggler.example.com \
  --set database.existingSecret=toggler-db
```

Expose it with your own load balancer or the chart's `ingress` values; see [Load balancers](/operate/load-balancers). Then open the public URL **right away** and create the first admin: until you do, anyone who can reach it can.

[All chart values](https://github.com/biganashvili/toggler/blob/main/deploy/helm/toggler/values.yaml) are documented in the chart.

## Docker

```shell
docker run -d --name toggler -p 8080:8080 \
  -e DATABASE_URL='postgres://user:password@host:5432/toggler' \
  -e PUBLIC_URL=https://toggler.example.com \
  ghcr.io/biganashvili/toggler:0.1.1
```

## Running several copies

Point any number of copies at the same database. They need no other setup, and a change made through one reaches the rest within about a second. See [Capacity](/operate/capacity) for how much one copy handles.

Each copy listens for changes on a long-lived Postgres connection. If you use a connection pooler such as PgBouncer, use session pooling: `LISTEN` doesn't work with transaction pooling.

## Settings

Set these as environment variables. With the Helm chart, use the `env` value for those without a chart value of their own.

| Variable | Default | |
|---|---|---|
| `DATABASE_URL` | required | The Postgres URL |
| `PUBLIC_URL` | required | The address people open Toggler at, used for links and cookies. Use `https` |
| `LISTEN_ADDR` | `:8080` | |
| `AUTO_MIGRATE` | `true` | Updates the database schema at startup |
| `SESSION_TTL` | `168h` | How long a login lasts |
| `PASSWORD_LINK_TTL` | `72h` | How long a password link works |
| `CHANGE_REQUEST_TTL` | `336h` | How long a change request waits for review |
| `CHANGE_REQUEST_EXPIRY_INTERVAL` | `1m` | How often overdue change requests are closed |
| `USAGE_RETENTION_DAYS` | `90` | How long daily evaluation counts are kept |
| `EMERGENCY_WEBHOOK_URL` | none | See [below](#emergency-webhook) |
| `EMERGENCY_WEBHOOK_SECRET` | none | Required with the URL |
| `RECONCILE_INTERVAL` | `30s` | How often each copy double-checks that its flags are current |
| `SSE_HEARTBEAT_INTERVAL` | `25s` | How often idle streams send a ping |
| `GOMEMLIMIT` | 80% of the container's memory limit | How much memory Toggler tries to stay within, e.g. `400MiB` |
| `LOG_LEVEL` | `info` | |
| `METRICS_ENABLED` | `true` | Serves Prometheus metrics on `/metrics` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | none | Turns on tracing to an OTLP/HTTP collector, e.g. `http://otel-collector:4318` |

## Health and metrics

| Path | |
|---|---|
| `/healthz` | The process is running. Use it for liveness checks |
| `/readyz` | This copy is connected and its flags are current. Use it for load balancer and readiness checks |
| `/metrics` | Prometheus metrics. It needs no login, so [keep it off the public internet](/operate/load-balancers#what-to-expose) |

## Emergency webhook

When an admin overrides an approval or turns protection off, Toggler sends a `POST` to `EMERGENCY_WEBHOOK_URL`:

```json
{
  "event": "flag.emergency_override",
  "project": "shop",
  "environment": "prod",
  "flag": "new-checkout",
  "before": true,
  "after": false,
  "actor": "alice@example.com",
  "reason": "incident #123",
  "at": "2026-12-24T10:15:00Z"
}
```

Turning protection off sends `environment.protection_disabled`, without `flag`, `before` and `after`.

To check that a request came from Toggler, compute the HMAC-SHA256 of the raw body with `EMERGENCY_WEBHOOK_SECRET`. The `X-Signature` header must equal `sha256=` followed by the result in hex. Toggler tries three times, and a failing webhook never blocks the change.
