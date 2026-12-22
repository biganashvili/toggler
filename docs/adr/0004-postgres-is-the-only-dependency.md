# Postgres is the only dependency

The server is one Go program and needs only Postgres. There is no SQLite option, no Redis and no message queue (PLAN T1, T5). Supporting a second database doubles the code paths and tests. SQLite would also rule out running several server copies, which version 1 supports from the start. Everything that might reach for extra infrastructure uses Postgres instead: change propagation (ADR-0006), advisory locks for migrations and setup, and rate-limit state, which is kept in memory per copy.

## Considered Options

- **SQLite for small installs:** simpler to start, but single-copy only and a second code path.
- **Redis for propagation or caching:** faster fan-out, but one more thing every customer must run.
