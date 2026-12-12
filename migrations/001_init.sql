-- Postgres Metadata & Report Configuration Schema
-- Designed for 9k total users / 3k peak concurrent users (use with pgxpool + PgBouncer).

CREATE TABLE IF NOT EXISTS entities (
    id           TEXT PRIMARY KEY,
    code         TEXT NOT NULL UNIQUE,
    name         TEXT NOT NULL,
    currency     CHAR(3) NOT NULL,
    region       TEXT NOT NULL,
    is_active    BOOLEAN NOT NULL DEFAULT TRUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS report_configs (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL,
    level             TEXT NOT NULL CHECK (level IN ('accounting', 'contract')),
    description       TEXT NOT NULL DEFAULT '',
    default_page_size INT  NOT NULL DEFAULT 100 CHECK (default_page_size BETWEEN 10 AND 1000),
    bq_table_fqn      TEXT NOT NULL, -- e.g. `finance_prod.tb_accounting_8seg` or `finance_prod.tb_contract_10seg`
    columns_json      JSONB NOT NULL, -- drives AG Grid columnDefs dynamically
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Optional: per-user saved filters / column layouts (AG Grid columnState)
CREATE TABLE IF NOT EXISTS user_report_views (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id           TEXT NOT NULL,
    report_config_id  TEXT NOT NULL REFERENCES report_configs(id) ON DELETE CASCADE,
    view_name         TEXT NOT NULL,
    filters_json      JSONB NOT NULL DEFAULT '{}'::jsonb,
    grid_state_json   JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, report_config_id, view_name)
);

-- Audit log & async export tracker (especially useful for billion-row contract exports to GCS)
CREATE TABLE IF NOT EXISTS export_jobs (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id          TEXT NOT NULL,
    entity_code      TEXT NOT NULL REFERENCES entities(code),
    fiscal_period    TEXT NOT NULL,
    level            TEXT NOT NULL,
    format           TEXT NOT NULL CHECK (format IN ('csv', 'xls', 'xlsx')),
    filters_json     JSONB NOT NULL DEFAULT '{}'::jsonb,
    status           TEXT NOT NULL CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    row_count        BIGINT,
    gcs_uri          TEXT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at     TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_user_report_views_user ON user_report_views (user_id, report_config_id);
CREATE INDEX IF NOT EXISTS idx_export_jobs_user_created ON export_jobs (user_id, created_at DESC);
