# Load balancers

Polling works through any HTTP proxy. [Streaming](/concepts#how-changes-reach-your-app) keeps one response open per app instance, so the proxy must:

- **pass each event on immediately** instead of buffering the response, and
- **allow quiet connections for longer than 30 seconds.** Toggler sends a ping every 25 seconds. If your proxy's limit is lower, reduce `SSE_HEARTBEAT_INTERVAL`.

Send health checks to `/readyz`. You don't need sticky sessions.

## nginx

<<< ../snippets/nginx.conf{nginx}

Each open stream uses two of nginx's `worker_connections`: one to the app and one to Toggler.

With **ingress-nginx**, set these in the chart's `ingress.annotations`:

```yaml
nginx.ingress.kubernetes.io/proxy-read-timeout: "3600"
nginx.ingress.kubernetes.io/proxy-buffering: "off"
```

## AWS Application Load Balancer

An ALB doesn't buffer responses, and its default idle timeout of 60 seconds is long enough. If yours has been lowered, raise it:

```shell
aws elbv2 modify-load-balancer-attributes --load-balancer-arn "$ALB_ARN" \
  --attributes Key=idle_timeout.timeout_seconds,Value=60
```

Point the target group's health check at `/readyz`:

```shell
aws elbv2 modify-target-group --target-group-arn "$TARGET_GROUP_ARN" \
  --health-check-path /readyz
```

With the **AWS Load Balancer Controller**, set these in `ingress.annotations`:

```yaml
alb.ingress.kubernetes.io/load-balancer-attributes: idle_timeout.timeout_seconds=60
alb.ingress.kubernetes.io/healthcheck-path: /readyz
```

## Traefik

Traefik passes server-sent events on immediately, with no extra settings. This is a dynamic configuration file for two copies:

<<< ../snippets/traefik.yml{yaml}

If you set `respondingTimeouts.writeTimeout` on an entry point, streams are cut off after that long. Leave it at `0`, the default.

## What to expose

| Path | Who needs it |
|---|---|
| `/sdk/*`, `/ofrep/*` | Your applications |
| `/`, `/api/*` | People using the admin UI, and scripts |
| `/metrics` | Prometheus only. It needs no login, so block it at the proxy, as the examples here do |

::: warning Rate limits behind a proxy
Toggler limits requests to `/api/v1`, including logins, by the address they come from, and it doesn't read `X-Forwarded-For`. Behind a proxy, everyone therefore shares one limit: 600 requests at once and then 10 a second, and for logins 20 at once and then 20 a minute. The SDK and OFREP endpoints aren't limited.
:::

## Check that streaming works

```shell
curl -N https://toggler.example.com/sdk/v1/stream \
  -H "Authorization: Bearer $TOGGLER_SDK_KEY"
```

You should see a `snapshot` event at once, then a `: ping` about every 25 seconds. If nothing appears, the proxy is buffering. If the connection closes within a minute, its idle timeout is too short.
