-- Every top-level table carries a tenant_id; v1 runs one default tenant (PLAN P4).
CREATE TABLE tenants (
    id         uuid PRIMARY KEY,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
