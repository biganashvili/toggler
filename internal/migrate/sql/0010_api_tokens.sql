-- Personal API tokens: each acts as the user who owns it (PLAN A2, A6, S1).
CREATE TABLE api_tokens (
    id           uuid PRIMARY KEY,
    tenant_id    uuid NOT NULL REFERENCES tenants (id),
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         text NOT NULL,
    prefix       text NOT NULL,               -- e.g. fft_ab12, shown in the UI
    token_hash   bytea NOT NULL UNIQUE,       -- SHA-256 of the token
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NULL,
    expires_at   timestamptz NULL,            -- NULL: never expires
    revoked_at   timestamptz NULL
);
CREATE INDEX api_tokens_user ON api_tokens (user_id, created_at DESC);
