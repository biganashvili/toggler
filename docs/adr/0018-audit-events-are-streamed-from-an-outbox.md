# Audit events are streamed from an outbox, and an expired license pauses export and deletion

Audit export sends events to a webhook or syslog server, and retention deletes old ones (#38).

**An outbox.** While a stream is set, recording an event also queues it in `audit_outbox`, in the same transaction, and delivery removes it. Remembering the last event sent would be simpler but loses events: IDs are made before commit, so an event can commit after one with a later ID was sent. So every event arrives at least once, and receivers ignore an `id` they have seen.

**One destination, in order.** One server copy delivers at a time, under an advisory lock. A failing destination is retried for as long as it takes, and later events wait behind it. Dropping events or sending them out of order would leave gaps nobody notices; a queue that grows shows in the UI.

**Syslog over TCP or TLS only.** UDP loses and cuts off messages silently. TCP syslog has no acknowledgement either, so a webhook gives the stronger guarantee.

**Retention wins over the queue.** Events past their age are deleted even if they are still waiting to be streamed. A policy that a dead destination could suspend is no policy.

**Retention is at least 30 days.** An admin covering their tracks could otherwise set one day and wipe the log, including the change that did it.

## Consequences

- Once the license is read-only (ADR-0009), streaming pauses and nothing is deleted. Events queue up and are sent when a new license is installed, except those the policy then deletes. Downloads are reads and go on.
- The core's `audit.Record` writes the queue, so `/ee` never has to wrap it. It costs nothing while no stream is set.
- The audit log shows only a destination's scheme and host, because every user can read it and a webhook's URL may hold a token.
