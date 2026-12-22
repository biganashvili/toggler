# The server listens before it migrates, and retries startup instead of exiting

The HTTP listener starts first, so `/healthz` answers as soon as the process runs (PLAN O3). Startup work happens after that: migrations, the default tenant and loading snapshots. If any of it fails, the server retries with backoff, starting at 1s and capping at 30s, instead of exiting. `/api/v1` and `/sdk/v1` return a 503 problem with `Retry-After` until startup succeeds. "started" is logged when it does.

A copy waiting on another copy's migration lock, or on a database that is briefly down at boot, is healthy and should not be killed by a liveness probe. It also must not exit and crash-loop.

## Consequences

- A permanently broken startup, such as a bad migration or `AUTO_MIGRATE=false` against an empty database, retries forever with `/healthz` green and logs an error on each attempt.
- `/readyz` (#8) must report not-ready in that state, so load balancers stop routing to it.
- Invalid configuration is the one startup failure that still exits (code 2), because retrying can't fix it.
