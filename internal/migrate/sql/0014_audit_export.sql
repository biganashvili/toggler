-- Audit export and retention (#38, ADR-0018).

-- Where audit events are streamed to; at most one per tenant.
CREATE TABLE audit_streams (
    tenant_id         uuid PRIMARY KEY REFERENCES tenants (id),
    id                uuid NOT NULL,
    url               text NOT NULL,           -- https://…, http://…, tls://host:port or tcp://host:port
    secret            text NOT NULL,           -- signs webhook bodies; plain, as signing needs it; never returned or audited
    created_at        timestamptz NOT NULL DEFAULT now(),
    last_delivered_at timestamptz NULL,
    failures          integer NOT NULL DEFAULT 0, -- in a row
    last_error        text NULL,               -- NULL once a delivery succeeds
    retry_at          timestamptz NULL
);

-- Events still to be streamed. A row is written with its event, in the same
-- transaction, and deleted once delivered. Event ids are made before commit,
-- so remembering "the last id sent" would miss events that commit late.
CREATE TABLE audit_outbox (
    seq       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    event_id  uuid NOT NULL UNIQUE REFERENCES audit_events (id) ON DELETE CASCADE
);

-- How long audit events are kept; no row means with no time limit. The
-- minimum keeps the change to the policy itself on record for a while.
CREATE TABLE audit_retention (
    tenant_id uuid PRIMARY KEY REFERENCES tenants (id),
    id        uuid NOT NULL,
    days      integer NOT NULL CHECK (days BETWEEN 30 AND 3650)
);
