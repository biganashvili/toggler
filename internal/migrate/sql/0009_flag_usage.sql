-- Daily evaluation totals per flag and environment, from provider usage
-- reports (SPEC §2, §4.3; PLAN F7). Rows older than USAGE_RETENTION_DAYS are
-- deleted (PLAN S3).
CREATE TABLE flag_usage_daily (
    flag_id           uuid NOT NULL REFERENCES flags (id) ON DELETE CASCADE,
    environment_id    uuid NOT NULL REFERENCES environments (id),
    day               date NOT NULL,             -- UTC
    evaluations       bigint NOT NULL CHECK (evaluations >= 0),
    last_evaluated_at timestamptz NOT NULL,
    PRIMARY KEY (flag_id, environment_id, day)
);
CREATE INDEX flag_usage_daily_day ON flag_usage_daily (day);
