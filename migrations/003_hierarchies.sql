-- Migration 003: Per-Segment Hierarchies & Flattened Bridge Model for Pivot Drill-Down
-- Supports HSBC-style Account Statement hierarchies (Balance Sheet / Income Statement -> Reporting Lines -> GL Accounts)
-- and multi-segment hierarchies (Cost Center Org Rollup, etc.), synced to BigQuery / MaxCompute as flattened bridge tables.

CREATE TABLE IF NOT EXISTS segment_hierarchies (
    id            TEXT PRIMARY KEY,              -- e.g. 'acct_ifrs_std', 'cc_org_tree'
    name          TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    segment_field TEXT NOT NULL,                 -- e.g. 'seg2Account', 'seg3CostCenter'
    levels_json   JSONB NOT NULL,                -- ordered [{depth, key, label}]
    is_active     BOOLEAN NOT NULL DEFAULT TRUE,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Flattened level-bridge table (1 row per leaf segment value per hierarchy).
-- Synced directly to BigQuery / MaxCompute as a small broadcast-join dimension table
-- so multi-level pivot drill-down uses simple indexed WHERE + GROUP BY (never recursive CTEs).
CREATE TABLE IF NOT EXISTS segment_hierarchy_bridge (
    hierarchy_id  TEXT NOT NULL REFERENCES segment_hierarchies(id) ON DELETE CASCADE,
    leaf_code     TEXT NOT NULL,                 -- e.g. '100100-Cash', 'CC100'
    l0_code       TEXT NOT NULL,
    l0_name       TEXT NOT NULL,
    l1_code       TEXT NOT NULL,
    l1_name       TEXT NOT NULL,
    l2_code       TEXT,
    l2_name       TEXT,
    l3_code       TEXT,
    l3_name       TEXT,
    sort_order    INT  NOT NULL DEFAULT 0,
    PRIMARY KEY (hierarchy_id, leaf_code)
);

CREATE INDEX IF NOT EXISTS idx_hier_bridge_l0 ON segment_hierarchy_bridge (hierarchy_id, l0_code);
CREATE INDEX IF NOT EXISTS idx_hier_bridge_l1 ON segment_hierarchy_bridge (hierarchy_id, l0_code, l1_code);
CREATE INDEX IF NOT EXISTS idx_hier_bridge_l2 ON segment_hierarchy_bridge (hierarchy_id, l0_code, l1_code, l2_code);

-- Persist optional default drill-down hierarchy preference on ReportConfig
ALTER TABLE report_configs
    ADD COLUMN IF NOT EXISTS drilldown_json JSONB NOT NULL DEFAULT '{}'::jsonb;
