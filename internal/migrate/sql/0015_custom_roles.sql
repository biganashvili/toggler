-- Fine-grained roles (#37, ADR-0019). A member with a custom role may change
-- only what its grants say; one without may change what members can.
CREATE TABLE custom_roles (
    id         uuid PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants (id),
    name       text NOT NULL,
    grants     jsonb NOT NULL,   -- [{project, environment, permissions}], keys or null for every one
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX custom_roles_name ON custom_roles (tenant_id, lower(name));

-- No ON DELETE: deleting a role must never lift its users' limits.
ALTER TABLE users
    ADD COLUMN custom_role_id uuid NULL REFERENCES custom_roles (id),
    ADD CONSTRAINT users_admins_are_not_limited CHECK (custom_role_id IS NULL OR role = 'member');
CREATE INDEX users_custom_role_id ON users (custom_role_id);
