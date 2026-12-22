# Paid features unlock with an offline license, and a license problem never affects flag serving

A license is a file signed with Ed25519 and checked against a public key built into the server, with no network call (PLAN P7). Regulated self-hosted customers often run with no internet access. When a license expires, a warning banner shows for 30 days, then paid features become read-only.

Flag serving never looks at the license. A license bug or an expired license must never become a production outage.

## Consequences

The license check sits only on paid `/ee` routes and in the UI. A test must show that SDK and OFREP responses are identical with no license, an invalid license and an expired license (#33).
