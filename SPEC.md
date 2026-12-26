# Feature Flag Service — Technical Spec (v1)

Implements the decisions in [PLAN.md](PLAN.md); decision IDs (e.g. `T5`) are cited where relevant.
Items this spec had to decide that the grilling session did not cover are marked **[spec decision]**, and unresolved items are listed in §9.

---

## 1. System overview

```
                 ┌───────────────────────── server copy (Go, N instances) ─────────────────────────┐
 Admin UI  ───►  │  /api/v1  (REST, OpenAPI)  ──►  service layer  ──►  Postgres (transaction)       │
 (React, built   │                                     │                    │                     │
  into server)   │                                     └── NOTIFY env_changed(env_id, version)    │
                 │                                                          │                     │
                 │  LISTEN loop ◄───────────────────────────────────────────┘                     │
                 │      │ reload env snapshot                                                     │
                 │      ▼                                                                         │
                 │  SnapshotStore (in memory, map env_id → Snapshot)                              │
                 │      │                                                                         │
 Providers ◄──── │  /sdk/v1/flags (ETag)   /sdk/v1/stream (server-sent events)                    │
 (Go/Node/Java)  │  /ofrep/v1/...          /sdk/v1/usage                                          │
                 └─────────────────────────────────────────────────────────────────────────────────┘
```

- One Go program serves the UI (embedded static files), the REST API, the SDK and OFREP endpoints, and `/healthz`, `/readyz` and `/metrics`.
- Copies don't share state; Postgres is the only shared dependency (T1, T5).

## 2. Data model (Postgres)

Every top-level table has a `tenant_id`; v1 creates one default tenant on first boot (P4). Child tables inherit the tenant through their parent. IDs are UUIDv7. Timestamps are `timestamptz`.

```sql
tenants(id, name, created_at)

users(id, tenant_id, email UNIQUE per tenant, password_hash NULL,     -- argon2id (S5); NULL until set through a password link
      role TEXT CHECK (role IN ('admin','member')),
      custom_role_id NULL,                        -- limits a member; references custom_roles
      created_at, disabled_at NULL)

sessions(id_hash PK, user_id, created_at, expires_at, last_seen_at)
password_links(token_hash PK, user_id UNIQUE, created_at, expires_at)  -- one live one-time link per user

user_identities(id, tenant_id, user_id, issuer, subject, created_at,   -- an identity provider's account that signs in as this user
                UNIQUE (tenant_id, issuer, subject), UNIQUE (user_id, issuer))
oidc_providers(id, tenant_id UNIQUE, name, issuer, client_id,          -- paid; at most one
               client_secret,                                          -- plain, as it is sent to the provider; never returned or audited
               created_at, updated_at)
saml_providers(id, tenant_id UNIQUE, name, metadata,                   -- paid; at most one; the provider's own XML
               subject_attribute, trust_emails, created_at, updated_at)
saml_used_assertions(tenant_id, assertion_id, expires_at,              -- each logs someone in once, whichever copy it reaches
                     PRIMARY KEY (tenant_id, assertion_id))

provisioned_users(user_id PK, tenant_id, user_name, external_id,       -- paid; what SCIM knows a user by
                  deleted_at NULL)                                     -- deleted by the provider: disabled here, gone to it
scim_tokens(id, tenant_id UNIQUE, prefix, token_hash,                  -- paid; at most one
            created_at, last_used_at)

api_tokens(id, tenant_id, user_id,             -- acts as this user (A6)
           name, prefix,                        -- e.g. "fft_ab12" shown in the UI
           token_hash,                          -- SHA-256 of the high-entropy secret (S1)
           created_at, last_used_at, expires_at NULL, revoked_at NULL)

projects(id, tenant_id, key UNIQUE per tenant, name, created_at, archived_at NULL)

environments(id, project_id, key UNIQUE per project, name, sort_order,
             protected BOOL DEFAULT false,
             required_approvals INT DEFAULT 1 CHECK (>= 1),
             version BIGINT NOT NULL DEFAULT 1,   -- snapshot version (T5)
             created_at)

sdk_keys(id, environment_id, prefix, key_hash,  -- SHA-256 (S1)
         created_at, expires_at NULL,           -- set when superseded: changeover period
         revoked_at NULL)

flags(id, project_id, key UNIQUE per project,   -- can't change (F4)
      type TEXT CHECK (type IN ('boolean','string','number','object')),  -- can't change [spec decision]
      name, description,
      created_at, archived_at NULL)

flag_values(flag_id, environment_id, value JSONB NOT NULL,
            revision BIGINT NOT NULL DEFAULT 1, -- bumped on every change; used for out-of-date detection (A4)
            updated_at, updated_by_user_id,
            PRIMARY KEY (flag_id, environment_id))

change_requests(id, kind TEXT CHECK (kind IN ('set_value','archive')),
                environment_id NULL,             -- NULL for kind = 'archive' (applies to the whole flag)
                flag_id,
                requested_by_user_id, comment,
                base_revision BIGINT NULL, base_value JSONB NULL, proposed_value JSONB NULL,  -- for 'archive': {"archived": bool}, base_revision NULL
                status TEXT CHECK (status IN ('pending','applied','rejected','stale','cancelled','expired')),
                created_at, expires_at,          -- default created_at + 14 days [spec decision]
                applied_at NULL, applied_by_user_id NULL)

change_request_reviews(change_request_id, user_id,
                       decision TEXT CHECK (decision IN ('approve','reject')),
                       comment, created_at,
                       PRIMARY KEY (change_request_id, user_id))

audit_events(id, tenant_id, created_at,
             actor_type TEXT CHECK (actor_type IN ('user','api_token','system')),
             actor_id, actor_display,
             action TEXT,                       -- e.g. flag.value.updated, cr.approved, env.protected.changed
             target_type, target_id, project_id NULL, environment_id NULL,
             before JSONB NULL, after JSONB NULL,
             emergency BOOL DEFAULT false, reason TEXT NULL)  -- kept with no time limit in the free edition (S4)

audit_streams(tenant_id PRIMARY KEY, id, url, secret,       -- where events are streamed to; secret plain, never returned or audited
              created_at, last_delivered_at NULL, failures, last_error NULL, retry_at NULL)

audit_outbox(seq PRIMARY KEY, tenant_id, event_id UNIQUE)   -- events still to be streamed

audit_retention(tenant_id PRIMARY KEY, id, days)            -- no row: no time limit

flag_usage_daily(flag_id, environment_id, day DATE,
                 evaluations BIGINT, last_evaluated_at timestamptz,
                 PRIMARY KEY (flag_id, environment_id, day))  -- deleted after 90 days (S3)

licenses(id, tenant_id, raw TEXT, installed_at)   -- the most recent valid one wins
```

**Rules**
- Flag values must match the flag type: `boolean`, `string`, `number` (JSON number, float64) or `object` (JSON object). Validated on write.
- Creating a flag requires an initial value, which is written to every environment of the project, including protected ones, with **no approval** (A7). **[spec decision]**
- **Archiving** a flag in a project with any protected environment creates a change request of kind `archive` (A7). **Restoring** follows the same rule, since it also changes what prod serves. **[spec decision]** Permanently deleting an already-archived flag changes nothing that's served, so it needs no approval.
- Creating an environment copies each flag's value from a chosen source environment (default: the first by `sort_order`).
- Every change that affects what an environment serves (value change, flag create, archive or restore, environment create) runs in **one transaction** that also: bumps `environments.version`, inserts an `audit_events` row, and runs `pg_notify('env_changed', '<env_id>:<version>')`.

## 3. Snapshots and propagation (T4, T5)

```go
type Snapshot struct {
    EnvironmentID string
    Version       int64
    ETag          string            // `"<env_id>-<version>"`
    Body          []byte            // pre-serialized JSON for /sdk/v1/flags
    Flags         map[string]Flag   // for OFREP evaluation
}
```

- **Boot:** load every non-archived environment's snapshot, then mark `/readyz` ready.
- **LISTEN loop:** a dedicated connection runs `LISTEN env_changed`. On each notification, reload the environment if `version > current`. On reconnect, run a full version check immediately.
- **Version check:** every 30 seconds, `SELECT id, version FROM environments`; reload any that differ from memory.
- **Swap:** each snapshot is replaced as a whole through an atomic pointer swap. Readers never lock.
- **Fan-out:** after a swap, the store tells the server-sent-events hub, which pushes the new snapshot to every subscriber of that environment.
- **Archived flags** are left out of snapshots (F5).

## 4. SDK protocol

Auth: `Authorization: Bearer <sdk_key>`. The server hashes the key and looks it up in an in-memory key→environment map, refreshed along with snapshots. Keys that are revoked, or past their `expires_at`, get `401`.

### 4.1 `GET /sdk/v1/flags`
- Request header `If-None-Match: <etag>` → `304` when unchanged.
- `200` response:
```json
{
  "environment": "prod",
  "version": 42,
  "flags": {
    "new-checkout":   { "type": "boolean", "value": true },
    "max-upload-mb":  { "type": "number",  "value": 50 },
    "banner-text":    { "type": "string",  "value": "Hello" },
    "pricing-config": { "type": "object",  "value": { "tier": "pro" } }
  }
}
```
- Headers: `ETag`, `Cache-Control: no-cache`.

### 4.2 `GET /sdk/v1/stream` (server-sent events)
- On connect: one `event: snapshot` with the full body from 4.1 (`id: <version>`).
- On every change: another `event: snapshot` with the full body. Version one always sends the full snapshot, never partial updates. **[spec decision]**
- A heartbeat comment line (`: ping`) every 25 seconds so proxies keep the connection open.
- `Last-Event-ID` on reconnect: if it equals the current version, skip the initial snapshot.
- The server sets `X-Accel-Buffering: no` and flushes after each event.

### 4.3 `POST /sdk/v1/usage` (F7)
```json
{ "window_start": "2026-12-21T10:00:00Z", "window_end": "2026-12-21T10:01:00Z",
  "flags": { "new-checkout": 1834, "max-upload-mb": 12 } }
```
- `202` response. The server adds the counts to `flag_usage_daily` and updates `last_evaluated_at`, buffering in memory and writing to the database every 10 seconds. Unknown keys are ignored. The body can be at most 1 MB.

### 4.4 OFREP (T7)
Implements the OpenFeature Remote Evaluation Protocol against the in-memory snapshot:
- `POST /ofrep/v1/evaluate/flags/{key}` → `200 {key, value, reason: "STATIC", variant: "<env_key>", metadata: {}}`; `404 {key, errorCode: "FLAG_NOT_FOUND"}`.
- `POST /ofrep/v1/evaluate/flags` (bulk) → all flags, with `ETag` / `If-None-Match` → `304`.
- The evaluation context in the request body is accepted and ignored (there is no targeting in version one).
- Auth: `Authorization: Bearer <sdk_key>` or `X-API-Key: <sdk_key>`.

## 5. Admin REST API (`/api/v1`, OpenAPI 3.1)

Auth: session cookie (UI) or `Authorization: Bearer <api_token>`. Errors use RFC 9457 problem+json. Lists are paginated by cursor.

| Area | Endpoints |
|---|---|
| Auth | `POST /auth/login`, `POST /auth/logout`, `GET /me`, `GET /setup` (`{needed}`: true while there are no users, so the UI shows its setup wizard), `POST /setup` (first admin, only when there are no users), `POST /auth/set-password` `{token, password}` (with a password link; no session), `POST /me/password` `{current_password, new_password}` (session only; ends all the user's sessions and sets a cookie for a new one; its own limit per user, at login's rate) |
| Users (admin) | `GET/POST /users` (`{email, role}`; returns a password link), `PATCH /users/{id}` (role, disable/enable; the last enabled admin can't be demoted or disabled), `POST /users/{id}/reset-password` (returns a new password link; the old password, any earlier link and the user's sessions stop at once) |
| API tokens | `GET/POST /tokens`, `DELETE /tokens/{id}` |
| Projects | `GET/POST /projects`, `GET/PATCH /projects/{p}`, `POST /projects/{p}/archive` |
| Environments | `GET/POST /projects/{p}/environments`, `PATCH /projects/{p}/environments/{e}` (name, order, `protected`, `required_approvals` — admin only; turning `protected` off needs a `reason` and fires the emergency webhook, A8) |
| SDK keys (admin) | `GET/POST /projects/{p}/environments/{e}/sdk-keys`, `POST .../sdk-keys/{id}/rotate` (new key; old key gets `expires_at = now + 24h` by default, configurable), `DELETE .../sdk-keys/{id}` |
| Flags | `GET/POST /projects/{p}/flags` (filters: `archived`, `stale`, `search` on key or name in any case), `GET/PATCH /projects/{p}/flags/{f}` (name, description), `POST .../archive`, `POST .../restore` (each returns `202` with a change request when the project has a protected environment), `DELETE .../flags/{f}` (only when already archived; permanent) |
| Flag values | Every flag response carries `revisions` (each value's revision by environment key). `PUT /projects/{p}/flags/{f}/values/{e}` `{value, expected_revision}` → `200` applied (unprotected environment) **or** `202` with a created change request (protected environment). `409` if `expected_revision` doesn't match. |
| Emergency | `PUT .../values/{e}?emergency=true` `{value, expected_revision, reason}`, admin only, `reason` required (A5) |
| Change requests | `GET /change-requests?status=&project=&env=`, `GET /change-requests/{id}`, `POST /change-requests/{id}/approve` (applies automatically on the final required approval), `POST .../reject`, `POST .../cancel` (requester only) |
| Usage | `GET /projects/{p}/flags/{f}/usage?days=30` |
| Audit | `GET /audit?project=&env=&flag=&actor=&action=&from=&to=`, newest first, paged by cursor; any signed-in user. `flag` (a key; needs `project`) selects the events of every flag that had that key in the project, deleted ones included, for its history; `actor` matches `actor.display` (a user's email) in any case; `from` is inclusive, `to` exclusive (RFC 3339) |
| Custom roles (paid) | `GET/POST /roles` `{name, grants: [{project, environment, permissions}]}`, `PUT/DELETE /roles/{id}` (409 while in use), `PUT /roles/{id}/users/{user}`, `PUT /roles/default` `{role_id}` (null for none); all admin only. `PATCH /users/{id}` with a `role` takes a custom role away |
| Audit export (paid) | `GET /audit/export?format=csv\|json` with the filters of `GET /audit`, `GET/PUT/DELETE /audit/export/stream` `{url, secret}` (the secret is never returned), `GET/PUT/DELETE /audit/retention` `{days}` (30 to 3650); all admin only |
| License | `GET /license` (any signed-in user: status `none`/`active`/`expiring`/`grace`/`expired`, the license, and each paid feature's access `locked`/`available`/`read_only`), `PUT /license` `{license}` (admin; 422 unless correctly signed; audited as `license.installed`). License file: `toggler-license-v1.<base64url JSON payload>.<base64url Ed25519 signature>`, payload `{id, licensee, issued_at, expires_at, features}` with features from `sso`, `scim`, `roles`, `audit_export` |
| Single sign-on (paid) | `GET /sso` (public; what the login page offers), `GET/PUT/DELETE /sso/oidc` (admin; the client secret is never returned), `GET /sso/oidc/login` and `GET /sso/oidc/callback` (for browsers: they redirect, with `?sso_error=<reason>` to the login page on failure), `GET/PUT/DELETE /sso/saml` (admin), `GET /sso/saml/login`, `POST /sso/saml/acs` (likewise for browsers) |
| User provisioning (paid) | `GET/POST/DELETE /scim/token` (admin; the plain token is shown once), and SCIM v2 with that token as bearer: `GET/POST /scim/v2/Users`, `GET/PUT/PATCH/DELETE /scim/v2/Users/{id}`, `GET /scim/v2/ServiceProviderConfig`, `/ResourceTypes`, `/Schemas`. Errors after the license check are SCIM errors (`application/scim+json`) |
| Paid (`/ee`) | `/sso/*`, `/scim/*`, `/roles/*`, `/audit/export/*`, `/audit/retention`, all returning `402` unless the license covers the feature, and `402` to writes, except logging in and disabling or deleting users through SCIM, once the license is read-only (30 days after expiry) |

**Password links:** the server sends no email (Postgres is the only dependency), so an admin hands a new or reset user a one-time link, `PUBLIC_URL/set-password#token=…`, with which they set their own password. The token sits in the fragment so it stays out of server and proxy logs; only its hash is stored. A link works once, until `PASSWORD_LINK_TTL`, and is replaced by any newer link for the same user; a disabled user's link is refused.

**Single sign-on accounts (ADR-0015):** a provider account's first login is linked to the user with its email, only if the provider reports the email as verified; with no such user, a member is created. Later logins go by issuer and subject alone. A user has at most one account per issuer, so an email that passes to someone else at the provider opens nothing; `reset-password` unlinks. Disabled users are refused. Passwords keep working. While the license is read-only, linked users still log in and nothing new is linked or created. SAML follows the same rules (ADR-0016): an email counts as verified if the admin vouches for the provider or the assertion says so, and the account ID must be a persistent NameID or a chosen attribute, never the email.

**User provisioning (ADR-0017):** the provider sees every user, matching those already here by email. Users it creates are members without a password; it can never set a role. Making a user inactive disables them and ends their sessions. Deleting also removes their password, API tokens, single sign-on accounts and admin role, and keeps the row for the audit log. The last enabled admin can't be disabled.

**Audit export (ADR-0018):** each event is queued in the transaction that records it and leaves the queue once delivered, so it is streamed at least once, in order. One server copy delivers at a time. A failing destination is retried after 2 seconds, doubling up to 5 minutes, for as long as it takes. Retention deletes events older than the policy at startup, when the policy changes and every hour, whether or not they were streamed. While the license is read-only nothing is deleted and events wait in the queue.

**Permissions (free edition):** Admin can do everything. Member can manage flags and values, create and review change requests, and manage their own API tokens. Member **cannot** manage users, environment protection settings, SDK keys or the license.

**Custom roles (ADR-0019):** a member may have one custom role, and then changes only what its grants allow, in the projects and environments they name (null: every one). `manage`: the project's name and environments, and creating, describing and deleting flags; creating a project needs it for every project. `edit`: values, or requesting them where protected. `review`: approving and rejecting. Archiving and restoring need `manage`, and `edit` in every environment of the project; reviewing that needs `review` in every protected one. Everything else answers 403. Reading is open to all. Users that single sign-on or provisioning creates get the default role, if one is set. Enforcement, the default included, never looks at the license.

## 6. Change request lifecycle (A3–A8)

```
   PUT value on protected env  /  archive or restore in a project with a protected env
                    │
                    ▼
               ┌─────────┐  reject (any non-requester)   ┌──────────┐
               │ pending │ ─────────────────────────────►│ rejected │
               └─────────┘                               └──────────┘
                 │     │  base changed (other change applied)  ┌───────┐
                 │     └──────────────────────────────────────►│ stale │
                 │                                             └───────┘
                 │  final required approval (requester excluded)
                 │  → applied automatically, same transaction   ┌─────────┐
                 └─────────────────────────────────────────────►│ applied │
                                                                └─────────┘
     cancel (requester) → cancelled        expires_at passed → expired
```

- **Automatic apply (A3):** the approval that reaches `required_approvals` applies the change **in the same transaction**: value write or archive, version bump, audit event, `pg_notify`. There is no separate apply step and no `approved` status. The audit event records the requester and all approvers.
- **Required approvals for `archive`:** the highest `required_approvals` among the project's protected environments. **[spec decision]**
- **Out-of-date check (A4):** when a change is applied to `(flag, env)`, every *other* pending request for it is marked `stale` in the same transaction. The final approval re-checks `base_revision = current revision` (for `archive`: that the flag's archived state hasn't changed). If the check fails, the request becomes `stale` and the approve call returns `409`.
- **Self-approval:** `approve` by `requested_by_user_id` → `403`. An API token counts as its owning user (A6).
- **One reject** moves the request to `rejected`. **[spec decision]**
- **Turning protection off (A8):** needs a `reason` **[spec decision]**; an audit event with `emergency=true` and the reason, and a webhook with `"event":"environment.protection_disabled"` (no `flag`, `before` or `after`). Pending requests for that environment stay open and can still be approved, or cancelled. **[spec decision]**
- **Emergency override (A5):** writes the value directly, marks every open request for that `(flag, env)` `stale`, writes an audit event with `emergency=true` and `reason`, and POSTs to `EMERGENCY_WEBHOOK_URL` if it is set:
  ```json
  {"event":"flag.emergency_override","project":"shop","environment":"prod","flag":"new-checkout",
   "before":true,"after":false,"actor":"alice@example.com","reason":"incident #123","at":"..."}
  ```
  Webhook delivery: 3 tries, 1 s then 2 s apart **[spec decision]**, each with a 5-second timeout, in the background after commit. Failures are logged and counted in metrics and **never** block the override. The webhook is signed with `X-Signature: sha256=HMAC(EMERGENCY_WEBHOOK_SECRET, body)`.
- A background job expires requests past `expires_at`.

## 7. Provider behavior contract (Go, Node, Java)

Every provider implements the OpenFeature provider interface and **must** pass the conformance suite (§7.3).

### 7.1 Configuration
| Option | Default |
|---|---|
| `baseUrl`, `sdkKey` | required |
| `mode` | `polling` (or `streaming`) |
| `pollInterval` | 30s (min 5s) |
| `bootstrap` | none: a snapshot JSON (file path or object, same format as §4.1) |
| `usageReporting` | `true`; flush interval 60s |
| `requestTimeout` | 10s |
| `staleAfter` | 5m: how long without a successful fetch before `PROVIDER_STALE` (§7.2.5) |

### 7.2 Behavior
1. **Init:** load the bootstrap if given, which makes the provider READY immediately, then start fetching. Without a bootstrap, READY comes on the first successful snapshot. A network outage never stops the app from starting. `initialize()` makes one attempt, bounded by `requestTimeout`, and if it fails reports that the OpenFeature way: the provider is in `ERROR` with a `PROVIDER_ERROR` event, evaluations return `PROVIDER_NOT_READY`, and it keeps retrying in the background until its first snapshot brings `PROVIDER_READY`. Apps should register the provider without waiting on it, or treat a failed wait as non-fatal.
2. **Evaluation is always in-process**, from the current snapshot, with no I/O:
   - found and the type matches → value, reason `STATIC`
   - found and the type doesn't match → code default, `TYPE_MISMATCH`
   - not found → code default, `FLAG_NOT_FOUND`
   - no snapshot yet → code default, reason `ERROR`, code `PROVIDER_NOT_READY`
   - **Evaluation never throws** (T9).
3. **Polling:** send `If-None-Match`; on `304` do nothing. On failure, keep the last snapshot and retry with exponential backoff and jitter (1s → 60s max), then return to the normal interval after a success.
4. **Streaming:** connect to `/sdk/v1/stream` and send `Last-Event-ID` on reconnect. If no event or heartbeat arrives for 60s, reconnect. After 3 failed reconnects in a row, **fall back to polling** while retrying the stream every 5 minutes.
5. **Staleness:** if there has been no successful fetch for 5 minutes (configurable), emit `PROVIDER_STALE`; emit `PROVIDER_READY` again on recovery. Keep serving the last snapshot.
6. **Change events:** emit `PROVIDER_CONFIGURATION_CHANGED` with the changed flag keys when a new snapshot differs.
7. **Usage:** count evaluations per key in a bounded map (at most 10k keys) and flush every 60s. On failure, drop that window's counts. Never retry them or grow memory. Flush on `shutdown()`.
8. **`401` from the server:** log an error, emit `PROVIDER_ERROR`, keep the last snapshot, and retry every 5 minutes.
9. **Logging:** through the language's standard logging hook; never to stdout by default.

### 7.3 Conformance suite
A fake server (in the main repository, shipped as a Docker image) controlled through an HTTP API, plus language-neutral scenario definitions. Each provider repository runs the suite in CI. Scenarios include:
- cold start with no server → defaults and `PROVIDER_NOT_READY`; server appears → READY
- cold start with a bootstrap file and no server → bootstrap values
- polling: `200` then `304` repeatedly → one change event
- value changed → new value within one poll interval / within 2s when streaming
- server goes down mid-run → last values kept, `PROVIDER_STALE` after the threshold, recovery
- stream drops → reconnect with `Last-Event-ID`; 3 failures → polling fallback
- archived flag disappears from the snapshot → `FLAG_NOT_FOUND` and code default
- type mismatch → `TYPE_MISMATCH`
- `401` → `PROVIDER_ERROR`, last values kept
- usage payload format and counts; reporting switched off → no usage calls
- slow or hanging server → evaluation latency unaffected

## 8. Operations (O1–O6)

| Env var | Default | |
|---|---|---|
| `DATABASE_URL` | required | |
| `LISTEN_ADDR` | `:8080` | |
| `PUBLIC_URL` | required | used for cookies and links |
| `AUTO_MIGRATE` | `true` | |
| `SESSION_TTL` | `168h` | |
| `PASSWORD_LINK_TTL` | `72h` | How long a password link for a new or reset user works |
| `EMERGENCY_WEBHOOK_URL`, `EMERGENCY_WEBHOOK_SECRET` | unset | |
| `RECONCILE_INTERVAL` | `30s` | version-check interval |
| `SSE_HEARTBEAT_INTERVAL` | `25s` | `: ping` interval on streams; lower it for proxies that drop idle connections sooner |
| `USAGE_RETENTION_DAYS` | `90` | |
| `CHANGE_REQUEST_TTL` | `336h` | How long a change request waits for review before it expires (14 days) |
| `CHANGE_REQUEST_EXPIRY_INTERVAL` | `1m` | How often pending requests past their expiry are moved to `expired` |
| `GOMEMLIMIT` | 80% of the container's memory limit (cgroup), if it has one | Go's soft memory limit |
| `LOG_LEVEL` | `info` | |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset → tracing off | Base URL of an OTLP/HTTP collector, e.g. `http://otel-collector:4318`; spans go to `<url>/v1/traces`. The other standard `OTEL_*` variables (`OTEL_SERVICE_NAME`, `OTEL_EXPORTER_OTLP_HEADERS`, …) apply |
| `METRICS_ENABLED` | `true` | `false` makes `/metrics` a 404 |

- **Metrics:** `ff_sdk_requests_total{endpoint,status}`, `ff_sse_connections`, `ff_snapshot_reload_seconds`, `ff_snapshot_version{env}`, `ff_change_requests_total{status}`, `ff_webhook_failures_total`, `ff_notify_reconnects_total`, plus the Go runtime's and the process's.
  - `endpoint` is the route, e.g. `/ofrep/v1/evaluate/flags/{key}`, never the raw path; a stream is counted when it ends. `env` is `<project>/<environment>`. `ff_change_requests_total` counts requests reaching each status once its transaction commits, `pending` at creation. `ff_webhook_failures_total` counts deliveries that failed after all three tries.
  - `/metrics` is unauthenticated and served on the main listener from startup: keep it off the public internet.
- **Tracing:** one server span per request, named by route (`GET /sdk/v1/flags`), joining a caller's W3C `traceparent`; the Postgres queries a request makes are its child spans. Background work (version checks, usage writes) is not traced. Buffered spans are sent at shutdown.
- **Rate limiting (S2):** per-IP and per-account token buckets on `/api/v1/auth/*` and `/api/v1/*`; none on `/sdk/*` or `/ofrep/*`.
- **Migrations:** embedded SQL, applied in order, with a Postgres advisory lock so only one copy migrates.
- **Shipping:** multi-arch Docker image (distroless), `docker-compose.yml`, Helm chart (Deployment, Service, optional Ingress, PodDisruptionBudget, ServiceMonitor). The Helm chart does not bundle Postgres.
- **Load balancers:** server-sent events need idle timeouts above 30s; documented for nginx, ALB and Traefik.

## 9. Open questions

None.

Resolved 2026-12-25: 10,000 server-sent-events connections per copy, within the Helm chart's default memory limit. `loadtest/run.sh` measures it; results are in `docs/site/operate/capacity.md`.

Resolved 2026-12-21: flag create and archive under protection (A7), turning protection off (A8), automatic apply on approval (A3).
