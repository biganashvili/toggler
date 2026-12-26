# Changelog

Notable changes to the Toggler server, its image and its Helm chart. The
format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and
versions follow [Semantic Versioning](https://semver.org/). The release
workflow publishes a tag only if this file has a section for it, and uses
that section as the release notes (docs/releasing.md).

## [Unreleased]

### Added

- **Single sign-on (paid):** users log in through an OpenID Connect or
  SAML 2.0 provider that an admin sets under *Single sign-on*. A first login
  is matched to a user by the email the provider has verified, or creates a
  member. Needs a license that covers `sso`.
- **User provisioning (paid):** an identity provider creates, updates and
  disables users through SCIM 2.0, with a token an admin creates under
  *Provisioning*. Disabling a user ends their sessions at once. Needs a
  license that covers `scim`.
- **Audit export and retention (paid):** stream audit events to a signed
  webhook or a syslog server, download them as CSV or JSON, and delete those
  older than a set number of days. Needs a license that covers
  `audit_export`. Without a retention policy, events are still kept with no
  time limit.
- **Custom roles (paid):** limit what a member can change, by project and
  environment: for example, everything but production. A default role limits
  users that single sign-on or provisioning creates. Needs a license that
  covers `roles`; limits stay in force if it lapses.

- **Change your own password** from the bottom of the menu. It logs you
  out everywhere else.

### Changed

- The admin UI has a new design: a sidebar, clearer tables and forms, and a
  layout that works on phones. It follows the system's light or dark setting.
- The code samples for Node.js and Java use Toggler's own providers, now on
  npm and Maven Central.

### Fixed

- The server keeps within its container's memory limit. It ignored the limit
  before, and could be killed when serving many flag fetches with thousands of
  streams open. `GOMEMLIMIT` overrides it.
- A login that overlaps a password reset, or the user being disabled, no
  longer gets a session with the old password.

## [0.1.1] - 2026-12-24

The server is the same as in 0.1.0, whose release didn't finish: its chart
is unsigned and it has no GitHub release. Use this version instead.

### Fixed

- The Helm chart is signed with cosign, like the image.

## [0.1.0] - 2026-12-24

The first release.

### Added

- **Flags:** projects, environments and typed flags (boolean, string,
  number, JSON), with per-environment values, archiving and restoring.
- **SDK serving:** `GET /sdk/v1/flags` with ETags, server-sent events on
  `/sdk/v1/stream`, and OFREP. Every answer comes from in-memory snapshots;
  changes reach every server copy within a second through Postgres
  LISTEN/NOTIFY, with a periodic version check as a safety net.
- **SDK keys** per environment, with rotation and expiry.
- **Approvals:** protected environments turn changes into change requests
  that need a set number of approvals, go stale when their base changes, and
  expire. Admins can override in an emergency, with a reason and a signed
  webhook.
- **Users and access:** a first-admin setup, roles, password links, and API
  tokens.
- **Audit log** of every change, queryable by project, environment, actor
  and action.
- **Usage:** providers report evaluation counts; flags that haven't been
  evaluated recently are marked stale.
- **Admin UI** for all of the above, embedded in the server.
- **Operations:** `/healthz` and `/readyz`, Prometheus metrics on
  `/metrics`, OpenTelemetry tracing over OTLP/HTTP, JSON logs, embedded
  migrations under an advisory lock, and rate limiting on the API.
- **Packaging:** a multi-arch (amd64, arm64) distroless image and a Helm
  chart (Deployment, Service, optional Ingress, PodDisruptionBudget,
  ServiceMonitor; Postgres not included), both signed with cosign.
- **Providers** (separate repositories): Go, Node.js and Java, all passing
  the conformance suite.

[Unreleased]: https://github.com/biganashvili/toggler/compare/v0.1.1...main
[0.1.1]: https://github.com/biganashvili/toggler/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/biganashvili/toggler/releases/tag/v0.1.0
