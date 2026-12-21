# Feature Flag Service — v1 Build Plan

Milestones in build order, based on [SPEC.md](SPEC.md). Each milestone ends with something you can demo.
Decide the streaming load target (SPEC §9) before the M2 load test.

---

## M0 — Foundations
- [ ] Create the main repository layout: `/cmd/server`, `/internal/...`, `/ee`, `/web` (UI), `/api/openapi.yaml`, `/conformance`, `/deploy` (compose, Helm)
- [ ] Add LICENSE (Apache 2.0) at the root and a commercial `LICENSE` inside `/ee`
- [ ] Set up CI: Go lint and tests, UI build, Postgres service for integration tests, Docker image build
- [ ] Load configuration from environment variables (SPEC §8) and validate it on startup
- [ ] Set up structured JSON logging
- [ ] Add an embedded migration runner with an advisory lock and `AUTO_MIGRATE`
- [ ] Add `docker-compose.yml` (server and Postgres) for local development
- [ ] Add `/healthz`

**Demo:** `docker compose up` gives a running server with an empty, migrated database.

## M1 — Core domain & admin API
- [ ] Write the schema migrations: tenants, users, sessions, api_tokens, projects, environments, flags, flag_values, audit_events
- [ ] Create the default tenant on first boot; add `POST /setup` for the first admin
- [ ] Auth: argon2id passwords, cookie sessions, login and logout, rate limiting on auth endpoints
- [ ] API tokens: create (shown once), hash, revoke, track `last_used_at`
- [ ] Users: CRUD, roles, disabling
- [ ] Projects and environments: CRUD; copy values from a source environment when creating an environment
- [ ] Flags: create (typed initial value written to every environment), edit metadata, archive, restore, permanent delete
- [ ] Flag values: `PUT` with type validation and `expected_revision` (optimistic locking, `409` on conflict)
- [ ] Single-transaction rule: every serving-affecting change bumps the version, writes an audit event and sends `pg_notify`
- [ ] Audit log query endpoint with filters
- [ ] Enforce Admin and Member permissions
- [ ] OpenAPI 3.1 spec covering all of the above, checked in CI against the handlers

**Demo:** manage projects, environments and flags with curl; every change appears in the audit log.

## M2 — Flag delivery
- [ ] SDK keys: create, hash, rotate with an expiry window, revoke; in-memory key→environment map
- [ ] SnapshotStore: load everything on boot, swap atomically, `/readyz` reflects whether it's loaded
- [ ] LISTEN loop with reconnect, plus a version check every `RECONCILE_INTERVAL`
- [ ] `GET /sdk/v1/flags` with ETags and `304`
- [ ] Server-sent-events hub and `GET /sdk/v1/stream`: initial snapshot, push on change, heartbeat, `Last-Event-ID`
- [ ] OFREP single and bulk evaluation endpoints
- [ ] Integration test: change a value on copy A and see it on copy B's stream within 1s
- [ ] Load test: number of streaming connections per copy (target TBD, SPEC §9) and flag-fetch requests per second

**Demo:** two server copies; `curl -N` on `/sdk/v1/stream` against copy B updates live after a change through copy A.

## M3 — Conformance suite & Go provider
- [ ] Fake server (Go, Docker image) controlled through an HTTP API (set snapshot, go down, return 401, slow down, drop stream)
- [ ] Language-neutral scenario definitions (SPEC §7.3) and a test runner
- [ ] **Go provider** (separate repository): configuration, bootstrap, polling with ETags and backoff, streaming with fallback, staleness, change events, never-throw evaluation
- [ ] Go provider passes the conformance suite in CI
- [ ] Example application plus README quickstart

**Demo:** a Go app flips behavior within 2s of a UI or API change and keeps working when the server is stopped.

## M4 — Admin UI
- [ ] Set up Vite, React and TypeScript in `/web`; generate the API client from OpenAPI; build the files into the Go program
- [ ] Setup wizard (first admin), login, logout
- [ ] Projects list and environments management (order, protection settings)
- [ ] Flag list: a column of values per environment, filters (archived, stale), search
- [ ] Flag detail: per-environment value editors by type (toggle, text, number, JSON editor with validation), history taken from the audit log
- [ ] SDK keys page (create, rotate, revoke, show once) with code snippets for Go, Node, Java and OFREP
- [ ] Users and API tokens pages
- [ ] Audit log page with filters and before/after diffs

**Demo:** the full flag workflow in the browser, end to end, starting from `docker compose up`.

## M5 — Approvals & emergency override
- [ ] Schema: change_requests (with `kind`: `set_value` | `archive`), change_request_reviews
- [ ] `PUT value` on a protected environment creates a change request (`202`)
- [ ] Archive and restore in projects with a protected environment create an `archive` change request
- [ ] Approve and reject, block self-approval, `required_approvals`
- [ ] Automatic apply on the final approval, with the out-of-date check; mark other open requests stale in the same transaction
- [ ] Turning protection off writes an audit event and fires the webhook
- [ ] Cancel and expiry background job
- [ ] Emergency override: admin only, required reason, audit flag, signed webhook with retries
- [ ] UI: "pending changes" inbox, request detail with diff, approve and reject buttons, emergency override dialog
- [ ] Metrics: `ff_change_requests_total`, `ff_webhook_failures_total`

**Demo:** a prod change needs a second person; an emergency override in an incident fires the webhook.

## M6 — Usage reporting & stale flags
- [ ] `POST /sdk/v1/usage` with an in-memory buffer written to `flag_usage_daily` every 10s
- [ ] 90-day retention cleanup job
- [ ] Usage reporting in the Go provider (bounded map, 60s flush, drop on failure, flush on shutdown), with conformance scenarios
- [ ] "Last evaluated" and a usage chart in the UI; "stale" filter and badge (threshold configurable, default 30 days)

**Demo:** flags unused for N days show up as stale.

## M7 — Node & Java providers
- [ ] **Node provider** (separate repository, TypeScript, published to npm), passing the conformance suite
- [ ] **Java provider** (separate repository, published to Maven Central), passing the conformance suite
- [ ] Example application and quickstart for each

**Demo:** the same scenario suite passes for all three languages.

## M8 — Paid edition (`/ee`)
- [ ] License: signed format (Ed25519), offline check, upload API and UI, expiry banner, read-only after the 30-day grace period, **never touches flag serving**
- [ ] Unlock mechanism: paid routes return `402` without a license; the UI shows locked features
- [ ] Single sign-on: OIDC (first), then SAML
- [ ] SCIM v2 user provisioning
- [ ] Fine-grained roles: per-project and per-environment permissions on top of Admin and Member
- [ ] Audit log export (streaming to monitoring tools via webhook or syslog, plus a CSV/JSON download) and retention policies
- [ ] Internal tool to generate license keys (kept out of the public repository)

**Demo:** upload a license, log in with OIDC, restrict a user from prod.

## M9 — Production readiness & launch
- [ ] Full set of Prometheus metrics (SPEC §8); OpenTelemetry tracing
- [ ] Helm chart (Deployment, Service, Ingress, PodDisruptionBudget, ServiceMonitor) plus chart CI
- [ ] Multi-arch distroless image; signed releases; changelog
- [ ] Docs site: quickstart (5 minutes from download to first flag), concepts, provider guides, OFREP guide, load balancer setup for streaming, upgrade and backup guide, API reference generated from OpenAPI
- [ ] Security review: auth, hashing of keys and tokens, CSRF, rate limits, dependency scan
- [ ] Load-test report published
- [ ] Launch: GitHub release, Show HN or Product Hunt, OpenFeature ecosystem listing

---

## Dependencies

```
M0 → M1 → M2 → M3 ─┬─→ M6 → M7
           │       │
           └─→ M4 ─┴─→ M5 → M8 → M9
```
- M4 (UI) can start in parallel with M2 once the OpenAPI spec for M1 is stable.
- M7 can start once M3's conformance suite is stable; it isn't blocked by M6 except for usage reporting.
