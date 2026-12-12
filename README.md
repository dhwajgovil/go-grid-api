# Trial Balance Visualisation & Scheduled Export Platform (React + AG Grid + Go)

A runnable prototype supporting **3 core enterprise reporting journeys** with **user identity + row-level access control (entities & cost centers)**, **CSV exports to S3-compatible object storage**, **up to 100 columns**, **BigQuery (GCP) & MaxCompute (Alibaba)** provider routing, and **Airflow / Cloud Composer post-EOD batch triggers**.

## The 3 User Journeys (Unified Report Resource)

Every report (Trial Balance 8-seg, Contract 8+2-seg, Wide 100-col, or future P&L/Journal templates) is a `ReportConfig` resource executed in **online** or **offline** mode:

1. **Online Preview / Paginated Analysis (`POST /api/v1/reports/{reportId}/query`)**:
   - Users select a report template or saved config, tweak filters/columns/provider, and preview paginated pages in AG Grid.
   - Server enforces **entity** and **cost center** entitlements from the logged-in user's profile on every request.
2. **Offline Full Async CSV Export to S3 (`POST /api/v1/reports/{reportId}/runs`)**:
   - Sends the same filters + live AG Grid column layout and queues a `ReportRun` (`queued -> running -> completed | failed`).
   - Background Go worker streams rows in O(1) memory directly into S3-compatible storage (`.data/s3/trial-balance-exports/...` locally, emitting `s3://...` URIs).
   - User downloads the completed CSV directly from the **Export Runs & S3 Downloads** tab (strictly restricted to owner/admin).
3. **Post-EOD Scheduled Exports (`POST /api/v1/reports` + `POST /api/v1/batches/eod-complete`)**:
   - Users save their preferred layout, filters, provider, `schedule` (`eod_batch` / `cron`), and `retention` (`days`, `maxRuns`) as a `ReportConfig`.
   - After EOD batch completes, **Airflow / Cloud Composer** calls `POST /api/v1/batches/eod-complete` (idempotent via `idempotencyKey`; sample DAG in [eod_report_export_dag.py](file:///Users/dhwaj/sandbox/go-grid-api/deploy/airflow/eod_report_export_dag.py)).
   - Each scheduled run executes using the **owner's live entitlements** (entities + cost centers). When the user logs in, their completed runs are ready in the UX inbox.

See [ARCHITECTURE.md](file:///Users/dhwaj/sandbox/go-grid-api/ARCHITECTURE.md) for service diagrams, sequence diagrams, ER diagram, design trade-offs, and full REST API reference.

## Demo User Identities (Row-Level Access Control)

Switch users in the top-right header (sends `X-User-Id`):

| User | Role | Allowed Entities | Allowed Cost Centers |
| :--- | :--- | :--- | :--- |
| `alice@finance.com` | `admin` (Global Controller) | `*` (all) | `*` (all) |
| `bob@finance.com` | `analyst` (US Ops) | `US01` | `CC100`, `CC110`, `CC200` |
| `carol@finance.com` | `manager` (EMEA Treasury) | `UK01`, `DE01` | `CC300`, `CC410`, `CC500` |

## Project Layout

```text
go-grid-api/
├── main.go                                       # Wiring: metadata, providers, LocalS3Store, workers, HTTP
├── internal/
│   ├── domain/models.go                          # UserProfile, ReportConfig, ReportRun, TrialBalanceRow (up to 100 cols)
│   ├── repository/
│   │   ├── metadata.go                           # User profiles, entities, ReportConfig CRUD (Postgres abstraction)
│   │   ├── trialbalance.go                       # ProviderRegistry + RBAC-enforced mock provider (8, 8+2, 100 cols)
│   │   └── bigquery_blueprint.go                 # GCP BigQuery & Alibaba MaxCompute production adapter notes
│   ├── storage/object_store.go                   # ObjectStore interface + LocalS3Store (emulates s3:// bucket)
│   ├── exportsvc/
│   │   ├── run_repo.go                           # ReportRun persistence + idempotency lookup
│   │   ├── csv_writer.go                         # O(1)-memory streaming CSV writer (handles up to 100 cols)
│   │   └── service.go                            # Worker pool, EOD batch trigger, live RBAC check, retention sweeper
│   └── httpapi/                                  # REST handlers, X-User-Id resolution, RBAC enforcement, race tests
├── migrations/
│   ├── 001_init.sql                              # Base Postgres entities & report_configs
│   └── 002_scheduled_exports.sql                 # user_profiles, enhanced report_configs, report_runs
├── deploy/airflow/eod_report_export_dag.py       # Sample Airflow / Cloud Composer EOD trigger DAG
└── web/                                          # React + TypeScript + Vite + AG Grid Community (CSV-only)
```

## Quick Start

**Terminal 1 — Go Backend API (port 8080):**
```bash
go run .
```

**Terminal 2 — React + AG Grid Frontend (port 5173):**
```bash
cd web
npm install
npm run dev
```

Open `http://localhost:5173` and try:
1. Switch between **Alice**, **Bob**, and **Carol** in the header and watch the available entities and row counts update automatically.
2. In **Report Explorer**, switch to **Wide Regulatory Pack (100 Cols)** and click **Export Full Report to S3 (CSV)**.
3. In **Scheduled Reports & EOD**, click **Simulate Airflow EOD Batch** (click twice to see idempotency skip duplicates!), then switch users and download each user's RBAC-filtered CSV from **Export Runs & S3 Downloads**.
