# SDK requests are served from in-memory snapshots, never from Postgres

Each server copy keeps a pre-serialised snapshot of every environment's flags, plus the SDK key map, in memory (PLAN T4; SPEC §3). `/sdk/v1/*` and `/ofrep/v1/*` never query Postgres. This makes flag serving fast and cheap, and keeps it working through database outages. Flags must never break the customer's app (PLAN T9).

## Consequences

- **Consistency:** the whole state sits behind one atomic pointer. Readers never lock; writers rebuild what changed and swap. Each snapshot's version and flags are read in one REPEATABLE READ transaction, so a body always matches its ETag. A snapshot is never replaced by an older version. Key reloads hold the writer lock across their read and swap, so a stale read can't bring a revoked key back.
- **Streams:** a stream subscribes to its environment. Subscriptions sit under their own small lock, which is taken only when a stream opens or closes and when a writer wakes subscribers after a swap. Lookups still never lock. A wake-up carries nothing: the stream looks up its key again, which also ends it if the key was revoked.
- **Memory:** memory grows with the number of environments and flags. That's fine at self-hosted scale; it needs revisiting for a hosted cloud.
- **Freshness:** each copy has to learn about changes made on other copies (ADR-0006). Until it does, it serves the previous snapshot.
- **Tests:** an e2e test cuts the server off from its database and checks that SDK responses are unchanged.
