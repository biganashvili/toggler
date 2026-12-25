-- What an identity provider's user provisioning (SCIM, #36) knows a user by.
-- A user without a row was never touched by it, and goes by their email.
CREATE TABLE provisioned_users (
    user_id     uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    tenant_id   uuid NOT NULL REFERENCES tenants (id),
    user_name   text NOT NULL,
    external_id text NOT NULL,              -- the provider's own ID; '' for none
    deleted_at  timestamptz NULL            -- the provider deleted them: disabled here, gone to it
);
CREATE UNIQUE INDEX provisioned_users_name ON provisioned_users (tenant_id, lower(user_name)) WHERE deleted_at IS NULL;

-- The token the provider calls the SCIM API with: at most one.
CREATE TABLE scim_tokens (
    id           uuid PRIMARY KEY,
    tenant_id    uuid NOT NULL UNIQUE REFERENCES tenants (id),
    prefix       text NOT NULL,             -- e.g. ffp_ab12, shown in the UI
    token_hash   bytea NOT NULL,            -- SHA-256 of the token
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NULL
);
