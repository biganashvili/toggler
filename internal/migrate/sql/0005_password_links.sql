-- Users set their own password through a one-time link an admin hands them
-- (#12). Until they do, or after an admin resets it, they have none.
ALTER TABLE users ALTER COLUMN password_hash DROP NOT NULL;

CREATE TABLE password_links (
    token_hash bytea PRIMARY KEY,             -- SHA-256 of the token in the link
    user_id    uuid NOT NULL UNIQUE REFERENCES users (id) ON DELETE CASCADE, -- one live link per user
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
