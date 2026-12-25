# Feature Flag Service — Decision Log

Outcome of a design grilling session (2026-12-21). Each decision lists the choice and the reasoning behind it.
Companion documents: [SPEC.md](SPEC.md) (technical spec), [TASKS.md](TASKS.md) (v1 build plan).
Decisions that are hard to reverse or easy to misread are also recorded as ADRs in [docs/adr/](docs/adr/), with their reasons and consequences.

---

## 1. Product

| # | Decision | Why |
|---|---|---|
| P1 | **A product for other companies**, not an internal tool or a learning project. | Sets the bar: polish, self-host story, monetization. |
| P2 | **Open-core.** Apache 2.0 core plus a commercially licensed `/ee` directory. | Developer tools in this market need a free self-host option to get adopted; companies pay for governance. Apache over AGPL/FSL because at this stage adoption matters more than protection from cloud providers. |
| P3 | **Wedge: simplicity.** "The simplest self-hosted flag service." | Unleash, Flagsmith, GrowthBook and flagd already give away targeting and rollouts. Simplicity is a believable launch for a version one with no targeting. |
| P4 | **Self-hosted first; hosted cloud later.** Every table carries a `tenant_id` from day one. | Avoids running multi-tenancy, billing and a 24/7 service before anyone uses the product, without forcing a rewrite later. |
| P5 | **Free:** unlimited projects, environments, flags and users; Admin/Member roles; audit log in the UI; **approval workflows**; UI, REST API, OFREP and all providers. | A team of 20 should never need to pay. Approvals were deliberately moved to free. A hidden audit log looks hostile to developers. |
| P6 | **Paid (`/ee`):** single sign-on (OIDC/SAML) and user provisioning (SCIM); fine-grained roles (per project or environment); audit log export (to monitoring and security tools) and retention policies. | Companies with a security or compliance team will always pay for these. |
| P7 | **Licensing:** one build for everyone; paid features unlock with a signed license file checked **offline** against a built-in public key. A warning banner from 30 days before expiry, a 30-day grace period after it, then paid features become read-only. **Flag serving is never affected.** | Regulated self-hosted customers often have no internet access. A license problem must never become a production outage. |

## 2. Flag capabilities (v1)

| # | Decision | Why |
|---|---|---|
| F1 | **One value per environment, no targeting.** | Scope set by the simplicity wedge. Targeting and rollouts are on the roadmap. |
| F2 | **Types: boolean, string, number, JSON** (all OpenFeature types). | Almost free when there is only one value per environment; makes flags usable for config too; every OpenFeature provider has to handle these types anyway. |
| F3 | **Hierarchy: Project → Environments (user-defined) → Flags.** A flag is defined once per project with a value per environment. | The standard model, and easy to explain. |
| F4 | **Flag keys can't change** (and neither can types, see SPEC). Names and descriptions can be edited. | Code depends on keys. |
| F5 | **Archive, don't delete.** Archived flags aren't served, so SDKs return the code default. They can be restored; permanent deletion is an explicit second step. | Mistakes can be undone. |
| F6 | **Unknown flag key → the code default plus `FLAG_NOT_FOUND`. Never throw.** | Rule zero: flags never break the app. |
| F7 | **Usage reporting:** providers send per-flag evaluation counts about every 60 seconds, with no user data. The UI shows "last evaluated" and marks flags as **stale**. Customers can switch it off. | Stale-flag cleanup is a real reason to pick this product over the free alternatives. |

## 3. Access & governance

| # | Decision | Why |
|---|---|---|
| A1 | **Read-only SDK key per environment.** Rotatable, with two keys valid during changeover. | Least privilege; rotation with no downtime. |
| A2 | **Local accounts (email and password) plus API tokens** in the free edition. | Zero-dependency setup. Single sign-on is a paid feature. |
| A3 | **Approvals:** an Admin marks an environment **protected**. Changes there become **change requests** (diff, comment, status). Any other user may approve; **requesters can never approve their own**. 1 approval by default, configurable per environment. **A change applies automatically once it has the required approvals**, with no separate apply step. | Governance for production without a paid tier. |
| A4 | **Out-of-date detection:** a request whose base value has since changed is marked out of date and must be redone. | Prevents silent overwrites. |
| A5 | **Emergency override:** Admins can apply without approval, but must give a reason. The audit log flags it and a webhook fires. | Without it, approvals would make kill switches useless during incidents. |
| A6 | API tokens follow the same approval rules as the user who owns them. | No back door around approvals. |
| A7 | **Creating a flag needs no approval**, even when the project has protected environments. **Archiving a flag needs a change request** when the project has any protected environment. | No code relies on a brand-new flag yet, but archiving changes what prod serves. |
| A8 | **Admins may turn protection off** on an environment. This is audited and fires the emergency webhook. | Keeps Admins able to act, while making sure turning protection off is never silent. |

## 4. Architecture

| # | Decision | Why |
|---|---|---|
| T1 | **Go server plus Postgres** (Postgres is required; no SQLite). Shipped as a Docker image and docker-compose. | One dependency, run several server copies from day one, a single code path. |
| T2 | **Admin UI: React, TypeScript, Tailwind CSS and Vite, built into the Go program.** Uses **only the public REST API**, with a TypeScript client generated from **OpenAPI**. | The OpenAPI spec also drives the docs and the future CLI and Terraform provider. |
| T3 | **Management surfaces in v1: web UI plus REST API.** CLI and Terraform come later. | Built on the same API, so adding them later is cheap. |
| T4 | **Each server copy serves SDKs from in-memory per-environment snapshots.** SDK traffic never touches Postgres. | Fast, cheap, and serving keeps working through database blips. |
| T5 | **Change propagation:** write in a transaction, bump the environment `version`, then `NOTIFY env_changed`. Every copy `LISTEN`s and reloads. A version check every 30 seconds catches missed notifications. | No Redis or message queue. Postgres is the only dependency. |
| T6 | **SDK delivery, chosen by the customer:** fetching on a schedule (`GET /sdk/v1/flags` with ETags) or **streaming over server-sent events** with automatic fallback to fetching. | Streaming gives fast kill switches; fetching works through any proxy. |
| T7 | **OFREP endpoints too.** | Generic OpenFeature remote-evaluation providers work with no custom provider, so trying the product costs almost nothing. |
| T8 | **Clients: OpenFeature providers only** for Go, Node and Java. No custom SDK interface. | A third of the SDK work; customers can switch in or out without code changes. |
| T9 | **Outages:** evaluation is always in-process; keep the last snapshot; on cold start use the bootstrap file or code defaults; report health signals; **never throw**. | Rule zero. |
| T10 | **Repositories:** one main repository (server, UI, OpenAPI spec, `/ee`, provider conformance suite) plus one repository per provider (Go, Node, Java). Each provider runs the shared conformance suite in CI. | Each package system (Go modules, npm, Maven Central) has its own release flow; the conformance suite keeps behavior identical across languages. |

## 5. Operations

| # | Decision |
|---|---|
| O1 | All configuration through environment variables. |
| O2 | Database migrations built in and run automatically on startup, with an opt-out (`AUTO_MIGRATE=false`). |
| O3 | `/healthz` (process running) and `/readyz` (database connected and snapshots loaded). |
| O4 | Prometheus metrics: SDK requests, number of streaming connections, snapshot reload time, change requests. |
| O5 | Structured JSON logs; OpenTelemetry tracing, off by default. |
| O6 | Shipped as a Docker image, docker-compose (server and Postgres) and a Helm chart. |

## 6. Security & data defaults

| # | Decision |
|---|---|
| S1 | SDK keys and API tokens are stored **hashed**; the plain value is shown once at creation. |
| S2 | Rate limiting on admin and login endpoints only; SDK endpoints are not limited in v1 because they are served from memory. |
| S3 | Usage reports are kept as daily totals per flag for **90 days**. |
| S4 | Audit log retention in the free edition is **unlimited** (stored in Postgres). Paid adds export and retention policies. |
| S5 | Passwords are hashed with **argon2id**; sessions use HTTP-only, Secure, SameSite cookies. |

## 7. Roadmap (not in v1, in priority order)

1. Webhooks and Slack notifications for flag changes and approvals. *(v1 ships only the emergency-override webhook.)*
2. CLI
3. Terraform provider
4. Targeting rules (user, org, attributes)
5. Percentage rollouts
6. Browser and mobile SDKs
7. Hosted cloud (multi-tenant)
8. Experiments and A/B testing (maybe never)
