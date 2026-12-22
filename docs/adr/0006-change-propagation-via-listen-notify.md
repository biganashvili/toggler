# Changes reach other server copies through LISTEN/NOTIFY and a version check

Every change that affects what an environment serves runs in one transaction. That transaction bumps the environment's `version` and calls `pg_notify('env_changed', ...)`. Every copy LISTENs and reloads the environments that changed. A version check every `RECONCILE_INTERVAL` (default 30s) catches notifications lost while a copy was disconnected (PLAN T5; SPEC §3).

## Considered Options

- **Redis pub/sub or a message queue:** rejected because it adds a dependency (ADR-0004).
- **Polling only:** simpler, but kill switches would take up to the polling interval to apply.

## Consequences

NOTIFY doesn't guarantee delivery, so the version check is required, not an optimisation. Ticket #8 builds both.

SDK keys carry no version, so a key change notifies a second channel, `sdk_keys_changed`, with no payload. Each copy then rereads every key, and the version check rereads them too. A revoked key therefore stops working on every copy within about a second, not after the next check.

A copy whose reload fails after a notification drops its listening connection. Reconnecting runs a full version check within moments, so the copy doesn't serve stale flags until the next interval.
