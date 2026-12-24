-- Installed license files (SPEC §2). Every install is kept; the most recently
-- installed one whose signature checks out wins (PLAN P7).
CREATE TABLE licenses (
    id           uuid PRIMARY KEY,
    tenant_id    uuid NOT NULL REFERENCES tenants (id),
    raw          text NOT NULL,
    installed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX licenses_tenant_installed ON licenses (tenant_id, installed_at DESC, id DESC);
