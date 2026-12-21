-- At most one tenant named 'default': the one created on first boot (PLAN P4).
CREATE UNIQUE INDEX tenants_one_default ON tenants (name) WHERE name = 'default';

CREATE TABLE users (
    id            uuid PRIMARY KEY,
    tenant_id     uuid NOT NULL REFERENCES tenants (id),
    email         text NOT NULL,            -- stored lower-cased
    password_hash text NOT NULL,            -- argon2id, PHC string format (PLAN S5)
    role          text NOT NULL CHECK (role IN ('admin', 'member')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    disabled_at   timestamptz NULL,
    UNIQUE (tenant_id, email)
);

CREATE TABLE sessions (
    id_hash      bytea PRIMARY KEY,         -- SHA-256 of the cookie value
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_user_id ON sessions (user_id);
