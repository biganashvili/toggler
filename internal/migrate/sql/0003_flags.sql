-- Projects, environments, flags and SDK keys (SPEC §2).

CREATE TABLE projects (
    id          uuid PRIMARY KEY,
    tenant_id   uuid NOT NULL REFERENCES tenants (id),
    key         text NOT NULL,
    name        text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    archived_at timestamptz NULL,
    UNIQUE (tenant_id, key)
);

CREATE TABLE environments (
    id                 uuid PRIMARY KEY,
    project_id         uuid NOT NULL REFERENCES projects (id),
    key                text NOT NULL,
    name               text NOT NULL,
    sort_order         int NOT NULL,
    protected          boolean NOT NULL DEFAULT false,
    required_approvals int NOT NULL DEFAULT 1 CHECK (required_approvals >= 1),
    version            bigint NOT NULL DEFAULT 1,   -- snapshot version (PLAN T5)
    created_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, key)
);

CREATE TABLE sdk_keys (
    id             uuid PRIMARY KEY,
    environment_id uuid NOT NULL REFERENCES environments (id),
    prefix         text NOT NULL,                -- shown in the UI, e.g. "ffs_ab12"
    key_hash       bytea NOT NULL UNIQUE,        -- SHA-256 of the key (PLAN S1)
    created_at     timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NULL,             -- set when superseded by a rotation
    revoked_at     timestamptz NULL
);
CREATE INDEX sdk_keys_environment_id ON sdk_keys (environment_id);

CREATE TABLE flags (
    id          uuid PRIMARY KEY,
    project_id  uuid NOT NULL REFERENCES projects (id),
    key         text NOT NULL,                   -- can't change (PLAN F4)
    type        text NOT NULL CHECK (type IN ('boolean', 'string', 'number', 'object')),
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    archived_at timestamptz NULL,
    UNIQUE (project_id, key)
);

CREATE TABLE flag_values (
    flag_id            uuid NOT NULL REFERENCES flags (id) ON DELETE CASCADE,
    environment_id     uuid NOT NULL REFERENCES environments (id),
    value              jsonb NOT NULL,
    revision           bigint NOT NULL DEFAULT 1,
    updated_at         timestamptz NOT NULL DEFAULT now(),
    updated_by_user_id uuid NULL REFERENCES users (id),
    PRIMARY KEY (flag_id, environment_id)
);
CREATE INDEX flag_values_environment_id ON flag_values (environment_id);
