-- GET /audit pages newest first by ID (UUIDv7, so time order), and a flag's
-- history filters by target (SPEC §5).
CREATE INDEX audit_events_tenant_id ON audit_events (tenant_id, id DESC);
CREATE INDEX audit_events_target ON audit_events (target_id, id DESC);
