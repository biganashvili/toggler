-- The custom role that users created by single sign-on or provisioning get;
-- with none, they are full members (ADR-0019). At most one per tenant.
ALTER TABLE custom_roles ADD COLUMN is_default boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX custom_roles_one_default ON custom_roles (tenant_id) WHERE is_default;
