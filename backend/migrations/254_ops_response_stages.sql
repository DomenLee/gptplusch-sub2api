-- Stage retention is independent of the billing history and Ops error settings.
CREATE TABLE IF NOT EXISTS ops_response_stages (
    usage_id BIGINT PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL,
    sample JSONB NOT NULL
);
CREATE INDEX IF NOT EXISTS ops_response_stages_created_at_idx ON ops_response_stages (created_at);
