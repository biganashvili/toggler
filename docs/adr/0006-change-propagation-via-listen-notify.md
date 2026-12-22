# Changes reach other server copies through LISTEN/NOTIFY and a version check

Every change that affects what an environment serves runs in one transaction. That transaction bumps the environment's `version` and calls `pg_notify('env_changed', ...)`. Every copy LISTENs and reloads the environments that changed. A version check every `RECONCILE_INTERVAL` (default 30s) catches notifications lost while a copy was disconnected (PLAN T5; SPEC §3).

## Considered Options

- **Redis pub/sub or a message queue:** rejected because it adds a dependency (ADR-0004).
- **Polling only:** simpler, but kill switches would take up to the polling interval to apply.

## Consequences

NOTIFY doesn't guarantee delivery, so the version check is required, not an optimisation. Ticket #8 builds both.
