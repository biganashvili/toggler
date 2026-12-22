-- Who changed what (SPEC §2). Kept with no time limit in the free edition (PLAN S4).
CREATE TABLE audit_events (
    id             uuid PRIMARY KEY,
    tenant_id      uuid NOT NULL REFERENCES tenants (id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    actor_type     text NOT NULL CHECK (actor_type IN ('user', 'api_token', 'system')),
    actor_id       uuid NULL,
    actor_display  text NOT NULL,
    action         text NOT NULL,             -- e.g. flag.value.updated
    target_type    text NOT NULL,
    target_id      uuid NOT NULL,
    project_id     uuid NULL,
    environment_id uuid NULL,
    before         jsonb NULL,
    after          jsonb NULL,
    emergency      boolean NOT NULL DEFAULT false,
    reason         text NULL
);
CREATE INDEX audit_events_tenant_created ON audit_events (tenant_id, created_at DESC);
CREATE INDEX audit_events_project ON audit_events (project_id, created_at DESC);

-- A flag's key and type never change (PLAN F4): code depends on the key, and
-- stored values depend on the type.
CREATE FUNCTION flags_key_and_type_are_fixed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.key IS DISTINCT FROM OLD.key OR NEW.type IS DISTINCT FROM OLD.type THEN
        RAISE EXCEPTION 'a flag''s key and type cannot change' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER flags_key_and_type_are_fixed
    BEFORE UPDATE OF key, type ON flags
    FOR EACH ROW EXECUTE FUNCTION flags_key_and_type_are_fixed();
