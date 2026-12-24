-- Accounts at an identity provider that sign in as a user (#34). The first
-- sign-in finds the user by verified email; after that only issuer and
-- subject count, as emails can change hands.
CREATE TABLE user_identities (
    id         uuid PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants (id),
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    issuer     text NOT NULL,
    subject    text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, issuer, subject),
    UNIQUE (user_id, issuer)                -- one account per provider
);

-- The OpenID Connect provider users may log in through: at most one.
CREATE TABLE oidc_providers (
    id            uuid PRIMARY KEY,
    tenant_id     uuid NOT NULL UNIQUE REFERENCES tenants (id),
    name          text NOT NULL,            -- shown on the login button
    issuer        text NOT NULL,
    client_id     text NOT NULL,
    client_secret text NOT NULL,            -- sent to the provider, so it can't be a hash
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
