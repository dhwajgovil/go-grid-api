-- Migration 002: User Access Profiles, Enhanced ReportConfig, and ReportRun (Async & Scheduled Exports)
-- Supports BigQuery (GCP), MaxCompute (Alibaba), S3/GCS/OSS object storage, and Airflow/Cloud Composer EOD triggers.

-- 1. User identity & row-level data entitlements (entities & cost centers)
CREATE TABLE IF NOT EXISTS user_profiles (
    user_id              TEXT PRIMARY KEY,
    display_name         TEXT NOT NULL,
    role                 TEXT NOT NULL DEFAULT 'analyst', -- 'admin' | 'manager' | 'analyst'
    allowed_entities     TEXT[] NOT NULL DEFAULT ARRAY[]::TEXT[],
    allowed_cost_centers TEXT[] NOT NULL DEFAULT ARRAY[]::TEXT[], -- ARRAY['*'] for unrestricted
    is_active            BOOLEAN NOT NULL DEFAULT TRUE,
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 2. Enhanced ReportConfig supporting up to 100 columns, provider routing, schedule, and retention
ALTER TABLE report_configs
    ADD COLUMN IF NOT EXISTS owner_user_id  TEXT NOT NULL DEFAULT '*',
    ADD COLUMN IF NOT EXISTS report_type    TEXT NOT NULL DEFAULT 'trial_balance_accounting',
    ADD COLUMN IF NOT EXISTS provider       TEXT NOT NULL DEFAULT 'bigquery',
    ADD COLUMN IF NOT EXISTS filters_json   JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS file_format    TEXT NOT NULL DEFAULT 'csv' CHECK (file_format IN ('csv')),
    ADD COLUMN IF NOT EXISTS schedule_json  JSONB NOT NULL DEFAULT '{"enabled":false,"triggerType":"manual"}'::jsonb,
    ADD COLUMN IF NOT EXISTS retention_json JSONB NOT NULL DEFAULT '{"days":30,"maxRuns":10}'::jsonb,
    ADD COLUMN IF NOT EXISTS is_system      BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW();

CREATE INDEX IF NOT EXISTS idx_report_configs_owner ON report_configs (owner_user_id);
CREATE INDEX IF NOT EXISTS idx_report_configs_eod_enabled
    ON report_configs ((schedule_json ->> 'triggerType'), (schedule_json ->> 'batchName'))
    WHERE (schedule_json ->> 'enabled')::boolean = TRUE;

-- 3. ReportRun table tracking on-demand (Journey 2) and post-EOD scheduled runs (Journey 3)
CREATE TABLE IF NOT EXISTS report_runs (
    run_id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    report_id       TEXT NOT NULL REFERENCES report_configs(id) ON DELETE CASCADE,
    report_name     TEXT NOT NULL,
    owner_user_id   TEXT NOT NULL REFERENCES user_profiles(user_id),
    provider        TEXT NOT NULL CHECK (provider IN ('bigquery', 'maxcompute', 'mock')),
    report_type     TEXT NOT NULL,
    file_format     TEXT NOT NULL DEFAULT 'csv' CHECK (file_format IN ('csv')),
    trigger_source  TEXT NOT NULL CHECK (trigger_source IN ('user_request', 'airflow_eod', 'manual_schedule')),
    status          TEXT NOT NULL CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    reporting_date  DATE NOT NULL,
    file_uri        TEXT,                 -- e.g. s3://trial-balance-exports/2026-12-12/<report_id>/<run_id>.csv
    row_count       BIGINT NOT NULL DEFAULT 0,
    size_bytes      BIGINT NOT NULL DEFAULT 0,
    started_at      TIMESTAMPTZ,
    completed_at    TIMESTAMPTZ,
    expires_at      TIMESTAMPTZ,
    error           TEXT,
    idempotency_key TEXT,                 -- prevents duplicate runs on Airflow retry
    filters_json    JSONB NOT NULL DEFAULT '{}'::jsonb,
    columns_json    JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_report_runs_owner_created ON report_runs (owner_user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_report_runs_report_date   ON report_runs (report_id, reporting_date DESC);
CREATE INDEX IF NOT EXISTS idx_report_runs_queued        ON report_runs (created_at ASC) WHERE status = 'queued';
CREATE INDEX IF NOT EXISTS idx_report_runs_retention     ON report_runs (expires_at ASC) WHERE status = 'completed' AND expires_at IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_report_runs_idempotency
    ON report_runs (report_id, reporting_date, idempotency_key)
    WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';
