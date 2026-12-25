# Paid features unlock with an offline license, and a license problem never affects flag serving

A license is a file signed with Ed25519 and checked against a public key built into the server, with no network call (PLAN P7). Regulated self-hosted customers often run with no internet access.

Around expiry, the license goes through these stages (#33):

1. **Expiring:** a warning banner shows from 30 days before `expires_at`.
2. **Grace:** for 30 days after `expires_at`, paid features keep working and the banner stays.
3. **Expired:** paid features become read-only. Reads still work; writes answer 402, except logging in (ADR-0016) and shutting users out through provisioning (ADR-0017). Limits that custom roles set stay in force (ADR-0019).

So customers get a warning before anything changes, and a month after expiry before anything stops.

Flag serving never looks at the license. A license bug or an expired license must never become a production outage.

## Consequences

The license check sits only on paid `/ee` routes and in the UI. The API gates the paid path prefixes (`/api/v1/sso`, `/api/v1/scim`, `/api/v1/roles`, `/api/v1/audit/export`, `/api/v1/audit/retention`) ahead of routing, so a paid route added later can't skip the gate. The SDK handler is never given the license store. Licenses are read from Postgres on each gated request, with no cache, so a license installed through one copy counts on every copy at once.

The license tool and the private key stay outside this repository. Tests build the server with a test public key (`-ldflags -X …/internal/license.publicKey=…`) and sign their own licenses. A test must show that SDK and OFREP responses are identical with no license, an invalid license and an expired license (#33).
