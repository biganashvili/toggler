-- Change requests: changes to protected environments that apply once
-- approved (SPEC §2, §6; PLAN A3, A4). #23 creates set_value requests;
-- archive requests come with #24.
CREATE TABLE change_requests (
    id                   uuid PRIMARY KEY,
    kind                 text NOT NULL CHECK (kind IN ('set_value', 'archive')),
    flag_id              uuid NOT NULL REFERENCES flags (id) ON DELETE CASCADE,
    environment_id       uuid NULL REFERENCES environments (id),  -- NULL for kind = 'archive'
    requested_by_user_id uuid NOT NULL REFERENCES users (id),
    comment              text NOT NULL DEFAULT '',
    base_revision        bigint NULL,
    base_value           jsonb NULL,
    proposed_value       jsonb NULL,
    status               text NOT NULL DEFAULT 'pending'
                         CHECK (status IN ('pending', 'applied', 'rejected', 'stale', 'cancelled', 'expired')),
    created_at           timestamptz NOT NULL DEFAULT now(),
    expires_at           timestamptz NOT NULL,
    applied_at           timestamptz NULL,
    applied_by_user_id   uuid NULL REFERENCES users (id),
    CHECK ((kind = 'set_value') = (environment_id IS NOT NULL))
);
-- Applying a change marks the other pending requests for it stale.
CREATE INDEX change_requests_pending ON change_requests (flag_id, environment_id) WHERE status = 'pending';
CREATE INDEX change_requests_environment ON change_requests (environment_id, id DESC);

CREATE TABLE change_request_reviews (
    change_request_id uuid NOT NULL REFERENCES change_requests (id) ON DELETE CASCADE,
    user_id           uuid NOT NULL REFERENCES users (id),
    decision          text NOT NULL CHECK (decision IN ('approve', 'reject')),
    comment           text NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (change_request_id, user_id)
);
