# Architecture, Design Choices & API Reference

This document captures the architectural decisions, service interactions, data model, scaling strategy, and complete REST API specification for the **Trial Balance Visualisation & Scheduled Export Platform**.

- **Target Scale**: 9,000 total users, 3,000 peak concurrent users
- **Data Volumes**:
  - Accounting Trial Balance: millions of rows, 8 Chart of Accounts segments
  - Contract Trial Balance: billions of rows, 8 + 2 segments
  - Wide Regulatory Reports: up to 100 columns, up to several million rows
- **Target Stack**: React + AG Grid (UX), Go (Backend API & Workers), PostgreSQL (Metadata, RBAC, Run State), Google BigQuery (GCP) & Alibaba MaxCompute (Alibaba Cloud), S3 / GCS / OSS (Export Storage), Apache Airflow / Cloud Composer (EOD Scheduler)

---

## 1. Service Architecture Diagram

```mermaid
flowchart LR
    User["Finance User (Browser / React + AG Grid)"]
    IdP["SSO / OIDC Identity Provider"]
    Airflow["Airflow / Cloud Composer (EOD DAG)"]

    subgraph Edge["API Edge"]
        LB["Load Balancer / API Gateway"]
    end

    subgraph GoCluster["Stateless Go Services"]
        API["Go REST API Pods (httpapi)"]
        Workers["Go Async Export Workers (exportsvc)"]
        Sweeper["Retention Sweeper"]
    end

    subgraph State["Control Plane & Cache"]
        PG[("PostgreSQL (user_profiles, entities, report_configs, report_runs)")]
        Redis[("Redis / Valkey (Query Cache & BQ/MC Job Tokens)")]
    end

    subgraph DataPlanes["Multi-Cloud Analytical Warehouses"]
        BQ[("Google BigQuery (GCP)")]
        MC[("Alibaba MaxCompute (ODPS)")]
    end

    subgraph ObjectStorage["Object Storage"]
        S3[("S3 / GCS / OSS Export Bucket")]
    end

    User -->|"1. Authenticate"| IdP
    User -->|"2. Paginated queries, save configs, request exports"| LB
    LB --> API

    Airflow -->|"POST /api/v1/batches/eod-complete (Idempotent)"| LB

    API -->|"RBAC lookup, CRUD configs, enqueue ReportRun"| PG
    API -->|"Check cached page / job token"| Redis
    API -->|"Journey 1: Paginated query (RBAC predicates)"| BQ
    API -->|"Journey 1: Paginated query (RBAC predicates)"| MC

    Workers -->|"Claim queued ReportRuns (SKIP LOCKED)"| PG
    Workers -->|"Re-check live owner entitlements"| PG
    Workers -->|"Stream rows / trigger EXPORT DATA"| BQ
    Workers -->|"Stream Tunnel / trigger UNLOAD"| MC
    Workers -->|"Multipart stream upload (CSV)"| S3

    Sweeper -->|"Find expired runs"| PG
    Sweeper -->|"Delete expired files"| S3

    API -->|"Generate pre-signed download URL (or stream in dev)"| S3
    User -.->|"Direct CSV download (offloads Go pods)"| S3
```

---

## 2. End-to-End Sequence Diagram (All 3 User Journeys)

```mermaid
sequenceDiagram
    autonumber
    actor User as Finance User (React + AG Grid)
    participant API as Go REST API
    participant PG as PostgreSQL (Metadata & Runs)
    participant WH as Warehouse (BigQuery / MaxCompute)
    participant Worker as Go Export Worker
    participant S3 as Object Store (S3 / GCS / OSS)
    participant Airflow as Airflow / Cloud Composer

    rect rgb(239, 246, 255)
        note over User,WH: Journey 1 - Online Preview / Analysis (Unified Report Resource)
        User->>API: POST /api/v1/reports/{reportId}/query (filters, sort, page, pageSize)
        API->>PG: Fetch UserProfile + ReportConfig (template or saved report)
        PG-->>API: UserProfile & ReportConfig
        API->>API: Merge filter overrides & validate entity entitlement (403 if denied)
        API->>WH: Query page with mandatory entity & cost-center predicates
        WH-->>API: Page rows + total count + generic ReportSummary
        API-->>User: 200 OK (ReportQueryResponse JSON)
    end

    rect rgb(240, 253, 244)
        note over User,S3: Journey 2 - Offline Full CSV Export to S3 (Same Report Resource)
        User->>API: POST /api/v1/reports/{reportId}/runs (same filters, sort, AG Grid columns, csv)
        API->>PG: Verify entity access & insert ReportRun (status=queued)
        API-->>User: 202 Accepted (run_id, status=queued)
        Worker->>PG: Claim queued ReportRun -> status=running (started_at)
        Worker->>PG: Fetch owner live UserProfile entitlements
        Worker->>WH: Stream full filtered dataset (O(1) memory)
        WH-->>Worker: Row stream
        Worker->>S3: PutStream CSV -> s3://bucket/YYYY-MM-DD/report_id/run_id.csv
        S3-->>Worker: file_uri, size_bytes
        Worker->>PG: Update ReportRun (status=completed, row_count, size_bytes, file_uri)
        User->>API: Poll GET /api/v1/report-runs/{runId} -> completed
        User->>API: GET /api/v1/report-runs/{runId}/download
        API->>PG: Verify caller owns run (or admin)
        API->>S3: Open stream (or 302 to Pre-Signed URL in prod)
        S3-->>User: CSV file download
    end

    rect rgb(254, 249, 195)
        note over User,Airflow: Journey 3 - Scheduled Post-EOD Batch Reports
        User->>API: POST /api/v1/reports (layout, filters, provider, schedule=eod_batch, retention)
        API->>PG: Persist ReportConfig
        API-->>User: 201 Created
        Note over Airflow,WH: End-of-Day ledger ETL completes in BigQuery / MaxCompute
        Airflow->>API: POST /api/v1/batches/eod-complete (reportingDate, batchName, idempotencyKey)
        API->>PG: List enabled EOD ReportConfigs + insert idempotent ReportRuns (queued)
        API-->>Airflow: 202 Accepted (triggeredRuns, skippedDuplicates)
        Worker->>PG: Claim each EOD ReportRun & check owner's LIVE entitlements
        Worker->>WH: Stream owner-entitled data
        Worker->>S3: Upload CSV artifact
        Worker->>PG: Mark ReportRun completed
        Note over User,API: Next morning user logs in
        User->>API: GET /api/v1/report-runs
        API->>PG: Fetch runs owned by user
        API-->>User: Ready EOD runs with Download CSV buttons
    end
```

---

## 3. Core Data Model (`PostgreSQL`)

```mermaid
erDiagram
    user_profiles ||--o{ report_configs : "owns"
    user_profiles ||--o{ report_runs : "owns"
    report_configs ||--o{ report_runs : "generates"
    entities ||--o{ report_configs : "scoped_to"

    user_profiles {
        text user_id PK
        text display_name
        text role
        text_array allowed_entities
        text_array allowed_cost_centers
        boolean is_active
    }

    entities {
        text id PK
        text code UK
        text name
        char3 currency
        text region
    }

    report_configs {
        text id PK
        text owner_user_id FK
        text name
        text report_type
        text provider
        jsonb filters_json
        jsonb columns_json
        text file_format
        jsonb schedule_json
        jsonb retention_json
        int default_page_size
        boolean is_system
    }

    report_runs {
        uuid run_id PK
        text report_id FK
        text owner_user_id FK
        text provider
        text report_type
        text file_format
        text trigger_source
        text status
        date reporting_date
        text file_uri
        bigint row_count
        bigint size_bytes
        timestamptz started_at
        timestamptz completed_at
        timestamptz expires_at
        text error
        text idempotency_key
    }
```

---

## 4. Key Design Choices & Architectural Trade-Offs

### 4.1 Unified Report Resource (Online Preview vs Offline Export)
- **Trial Balance is a `ReportConfig` template, not a separate endpoint**: Modeling Trial Balance (8-segment, 8+2 contract, 100-col wide) and any future financial reports (P&L, Balance Sheet, Journal Detail) as `ReportConfig` resources eliminates per-report endpoint sprawl.
- **Same payload for online & offline**: `POST /api/v1/reports/{reportId}/query` (Journey 1 — online paginated analysis) and `POST /api/v1/reports/{reportId}/runs` (Journey 2 — offline S3 CSV export) accept the exact same `filters`, `sort`, `provider`, and `columns` overrides and execute through the same RBAC & query engine.
- **Why `POST .../query` over `GET`**: Complex multi-segment filters and up to 100 column definitions avoid URL length limits and prevent sensitive filter values from leaking into HTTP access logs.

### 4.2 Row-Level Access Control (RBAC) Enforced Server-Side
- **Never trust UI filters for security**: The browser sends user identity (`X-User-Id` in the prototype; verified SSO/OIDC JWT in production). The Go API resolves `UserProfile` (`allowedEntities`, `allowedCostCenters`) on the server and injects mandatory predicates on every query and export.
- **Live Entitlement Re-Evaluation on Scheduled Runs**: When Airflow triggers a post-EOD `ReportConfig`, the export worker fetches the owner's **current** `UserProfile` at execution time. If a user was revoked from entity `US01` or cost center `CC200` between scheduling the report and EOD close, the run either fails with `access denied` or automatically excludes revoked cost centers.
- **Download Authorization**: `GET /api/v1/report-runs/{runId}/download` checks `run.OwnerUserID == caller.UserID || caller.Role == "admin"`, blocking cross-user file access (`403 Forbidden`).

### 4.3 CSV-Only Exports (Up to 100 Columns x Multi-Million Rows)
- **Why CSV over XLS/XLSX**: Excel has a hard limit of **1,048,576 rows per worksheet** and requires heavy XML/ZIP memory structures. Streaming CSV with a UTF-8 BOM + formula-injection sanitization (`=`, `+`, `-`, `@` prefixed with `'`) supports millions of rows x 100 columns in **O(1) memory** and opens cleanly in Excel, Python, and BI tools.
- **Wide-Schema Handling (100 Columns)**: Interactive pagination hydrates dynamic columns (`attr_01`..`attr_85`) only for the sliced page (`O(pageSize)`), while exports project only visible columns in the user's captured AG Grid column order (`gridApi.getColumnState()`).

### 4.4 Multi-Cloud Warehouse Abstraction (`ProviderRegistry`)
- Every `ReportConfig` declares its `provider` (`bigquery` | `maxcompute` | `mock`), routed through a clean Go interface ([TrialBalanceRepository](file:///Users/dhwaj/sandbox/go-grid-api/internal/repository/trialbalance.go)).
- **Google BigQuery (GCP)**:
  - Partition by `fiscal_period` (`DATE`), cluster by `(entity_code, seg3_cost_center, seg2_account)`.
  - Pre-aggregate 8-segment Accounting Trial Balances into materialized views + enable **BI Engine** for sub-second interactive reads.
  - **Pagination without `OFFSET`**: Execute the parameterized query once per unique `(entity, period, type, filter_hash, entitlement_hash)` into a cached BQ destination table, share the Job/Table ID in Redis across Go pods (deduplicated with Go `singleflight` so 500 concurrent users viewing `US01` trigger **1** BQ scan), and paginate using BigQuery's `pageToken` (`tabledata.list`).
  - For multi-million-row exports, push export work into BigQuery via native `EXPORT DATA OPTIONS(format='CSV', ...)` or BigQuery Storage Read API.
- **Alibaba MaxCompute (ODPS)**:
  - Use **MCQA (Interactive Query)** for low-latency paginated UI reads on partitioned tables.
  - Use **Tunnel Download Sessions** (parallel shard streaming) or native `UNLOAD ... INTO LOCATION 'oss://...'` for multi-million-row scheduled CSV exports.

### 4.5 Async Worker Pool, Object Storage & Pre-Signed Downloads
- **Why Async + Object Storage (S3 / GCS / OSS)**: Synchronous HTTP downloads tie up Go goroutines and load balancer connections during multi-minute warehouse scans. Decoupling via `ReportRun` (`queued -> running -> completed | failed`) gives users instant `202 Accepted` feedback and durable download history.
- **Distributed Worker Safety**: In production with multiple Go pods, workers claim jobs atomically from Postgres via `SELECT ... FROM report_runs WHERE status = 'queued' ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 1`.
- **Offloading Downloads**: In the prototype, Go streams from `LocalS3Store` (`.data/s3/...`). In production, `GET /api/v1/report-runs/{runId}/download` generates a short-lived (e.g., 5-minute) **S3 / GCS / OSS Pre-Signed URL** and returns `302 Found` so 3,000 concurrent users download directly from object storage.

### 4.6 Airflow / Cloud Composer Idempotency & Retention
- **Idempotent EOD Trigger**: Airflow retries tasks on transient network failures. Passing `idempotencyKey` (e.g., `airflow:global_eod_tb:2026-12-12`) backed by a unique Postgres index on `(report_id, reporting_date, idempotency_key)` guarantees retries never create duplicate warehouse scans or duplicate files.
- **Dual Retention Policy**: Each `ReportConfig` defines both `retention.days` (time-based expiry `expires_at`) and `retention.maxRuns` (count cap per report). The background sweeper purges expired objects from S3 and Postgres; in production, pair this with S3/GCS/OSS bucket lifecycle rules as a safety net.

### 4.7 Financial Precision & Concurrency (3k Peak Concurrent Users)
- **Numeric Precision**: The prototype uses `float64` to remain zero-dependency. In production, store amounts as BigQuery `NUMERIC`/`BIGNUMERIC` (or MaxCompute `DECIMAL(38,6)`) and represent them in Go using `shopspring/decimal` or scaled `int64` minor units.
- **Connection Pooling**: Place **PgBouncer** in transaction-pooling mode in front of Postgres with `pgxpool` in Go so 3k concurrent HTTP requests share a small pool of Postgres connections.

### 4.8 Multi-Segment Hierarchical Pivot Drill-Down (Excel Pivot at Scale)
- **Flattened Bridge Dimension Tables (`migrations/003_hierarchies.sql`)**: Each chart segment (`seg2Account`, `seg3CostCenter`, etc.) maps to named hierarchies (`acct_ifrs_std` HSBC-style IFRS Financial Statement, `cc_org_tree` Cost Center Org Rollup) stored as flattened level rows (`l0, l1, l2, leaf`) synced to BigQuery/MaxCompute as broadcast-join dimension tables — eliminating recursive CTEs on billion-row fact tables.
- **Lazy Server-Side `GROUP BY` per Expand**: Expanding `Balance Sheet` (`path: ["BS"]`) queries only its 3 immediate children (`Assets`, `Liabilities`, `Equity`) rather than loading millions of rows into the browser. Chained hierarchies (e.g. `["acct_ifrs_std", "cc_org_tree"]`) let users drill seamlessly from Financial Statement → Reporting Line → Operational GL Account → Cost Center Division → Leaf Operational/Contract Rows.
- **RBAC Before Aggregation**: Entity and cost-center predicates filter rows *before* `GROUP BY`, guaranteeing every rolled-up statement total reflects only the user's entitled slice.
- **AG Grid Enterprise Compatibility**: The `drilldown.path` contract maps 1-to-1 to AG Grid Enterprise Server-Side Row Model (`params.request.groupKeys`), so upgrading from AG Grid Community requires zero backend API changes.

---

## 5. REST API Reference

### Authentication & Identity Header
- Prototype header: `X-User-Id: <userId>` (defaults to `alice@finance.com` if omitted; `?userId=` supported for browser `<a href>` file downloads; returns `401 Unauthorized` for unknown users).
- Production: Replace `resolveUser()` in [handler.go](file:///Users/dhwaj/sandbox/go-grid-api/internal/httpapi/handler.go) with OIDC/JWT validation middleware.

---

### 5.1 Identity & Reference Metadata

| Method | Endpoint | Description | Responses |
| :--- | :--- | :--- | :--- |
| `GET` | `/healthz` | Liveness probe | `200 {"status":"ok"}` |
| `GET` | `/api/v1/users` | List demo user profiles (prototype user switcher) | `200 {"users":[...]}` |
| `GET` | `/api/v1/me` | Return authenticated caller's `UserProfile` & entitlements | `200`, `401` |
| `GET` | `/api/v1/entities` | List legal entities **filtered by caller's `allowedEntities`** + fiscal periods | `200`, `401` |
| `GET` | `/api/v1/hierarchies` | List available per-segment hierarchies (e.g. `acct_ifrs_std` HSBC IFRS Statement, `cc_org_tree` Cost Center Org; optional `?segment=`) | `200` |

---

### 5.2 Journey 1 — Online Paginated Report Preview / Analysis

#### `POST /api/v1/reports/{reportId}/query`
Executes a `ReportConfig` (system template like `rpt-tb-accounting`, `rpt-tb-contract`, `rpt-tb-wide-100`, or a user-saved report) in online paginated mode, merging any optional ad-hoc filter/sort/provider overrides on top of the saved config defaults and enforcing user entity + cost-center entitlements.

**Request Body (`ReportQueryRequest` — omit `drilldown` for flat rows; pass `drilldown` for Excel-like pivot expansion):**
```json
{
  "provider": "bigquery",
  "filters": {
    "entityCode": "US01",
    "fiscalPeriod": "2026-12",
    "account": "",
    "costCenter": "",
    "search": ""
  },
  "drilldown": {
    "hierarchies": ["acct_ifrs_std", "cc_org_tree"],
    "path": ["BS", "BS_ASSETS"]
  },
  "sort": { "field": "closingBalance", "dir": "desc" },
  "page": 1,
  "pageSize": 100
}
```
*(When `drilldown` is supplied and `len(path) < totalLevels`, the response returns `mode: "hierarchy"` with aggregated `nodes` + `breadcrumbs`. When `len(path) == totalLevels`, `drilldown.isLeafLevel` is `true` and paginated operational `rows` are returned. The same `drilldown` block can be passed to `POST /api/v1/reports/{reportId}/runs` to export only a specific hierarchy branch to S3 CSV.)*

**Response (`200 OK` — `403` if caller lacks entity access, `404` if unknown `reportId`):**
```json
{
  "reportId": "rpt-tb-accounting",
  "reportName": "Trial Balance — Accounting Level (8 Segments)",
  "reportType": "trial_balance_accounting",
  "provider": "bigquery",
  "entityCode": "US01",
  "fiscalPeriod": "2026-12",
  "page": 1,
  "pageSize": 100,
  "totalRows": 3764,
  "totalPages": 38,
  "sort": { "field": "seg2Account", "dir": "asc" },
  "summary": {
    "currency": "USD",
    "openingBalance": 12450120.50,
    "debit": 234910220.15,
    "credit": 234910220.15,
    "closingBalance": 12450120.50,
    "balanced": true
  },
  "rows": [
    {
      "rowId": "US01-2026-12-0000001",
      "entityCode": "US01",
      "fiscalPeriod": "2026-12",
      "currency": "USD",
      "seg1Company": "US01",
      "seg2Account": "100100-Cash",
      "seg3CostCenter": "CC100",
      "openingBalance": 125400.00,
      "debit": 50210.00,
      "credit": 0.00,
      "closingBalance": 175610.00
    }
  ]
}
```

---

### 5.3 Report Configurations (`ReportConfig`)

| Method | Endpoint | Description | Responses |
| :--- | :--- | :--- | :--- |
| `GET` | `/api/v1/reports` | List system templates + caller's saved `ReportConfig`s (all if `admin`) | `200`, `401` |
| `POST` | `/api/v1/reports` | Create a saved/scheduled `ReportConfig` (validates entity access, `<=100` cols, `csv` format) | `201`, `400`, `401`, `403`, `409` |
| `PUT` | `/api/v1/reports/{reportId}` | Update an existing user-owned `ReportConfig` (e.g., pause/enable schedule, edit columns) | `200`, `400`, `401`, `403`, `404` |
| `DELETE` | `/api/v1/reports/{reportId}` | Delete a user-owned `ReportConfig` (system templates protected) | `204`, `401`, `403`, `404` |

**Example `POST /api/v1/reports` Request:**
```json
{
  "name": "US01 Daily Cash & AR EOD Pack",
  "description": "Post-EOD export scoped to my cost centers",
  "reportType": "trial_balance_accounting",
  "provider": "bigquery",
  "fileFormat": "csv",
  "filters": {
    "entityCode": "US01",
    "fiscalPeriod": "2026-12",
    "account": "100"
  },
  "columns": [
    { "field": "seg1Company", "headerName": "Seg1: Company", "type": "text", "width": 125, "sortable": true, "filterable": true }
  ],
  "schedule": {
    "enabled": true,
    "triggerType": "eod_batch",
    "batchName": "global_eod_tb",
    "timezone": "America/New_York"
  },
  "retention": {
    "days": 30,
    "maxRuns": 10
  }
}
```

---

### 5.4 Journey 2 & 3 — Async Export Runs (`ReportRun`) & S3 Downloads

| Method | Endpoint | Description | Responses |
| :--- | :--- | :--- | :--- |
| `POST` | `/api/v1/reports/{reportId}/runs` | Queue an offline async CSV export to S3 (accepts same `filters`/`sort`/`columns`/`provider` overrides, or `{}` to run saved config as-is) | `202`, `400`, `401`, `403`, `404` |
| `GET` | `/api/v1/report-runs` | List `ReportRun`s owned by caller (`?reportId=&status=&reportingDate=`) | `200`, `401` |
| `GET` | `/api/v1/report-runs/{runId}` | Get live status & metadata of a single `ReportRun` | `200`, `401`, `403`, `404` |
| `GET` | `/api/v1/report-runs/{runId}/download` | Download completed CSV from S3 store (owner/admin only) | `200` (`text/csv`), `401`, `403`, `404`, `409` (not ready) |

**Example `ReportRun` Response (`200 OK` / `202 Accepted`):**
```json
{
  "runId": "run_cf8dc11d6958",
  "reportId": "rpt-sched-carol-emea",
  "reportName": "EMEA Treasury 100-Col Regulatory Pack (UK01)",
  "ownerUserId": "carol@finance.com",
  "provider": "maxcompute",
  "reportType": "trial_balance_wide_100",
  "fileFormat": "csv",
  "triggerSource": "airflow_eod",
  "status": "completed",
  "reportingDate": "2026-12-12",
  "fileUri": "s3://trial-balance-exports/2026-12-12/rpt-sched-carol-emea/run_cf8dc11d6958.csv",
  "rowCount": 1896,
  "sizeBytes": 1526504,
  "startedAt": "2026-12-12T22:01:02Z",
  "completedAt": "2026-12-12T22:01:03Z",
  "expiresAt": "2026-12-19T22:01:02Z",
  "filters": {
    "entityCode": "UK01",
    "fiscalPeriod": "2026-12"
  },
  "createdAt": "2026-12-12T22:01:02Z"
}
```

---

### 5.5 Journey 3 — Airflow / Cloud Composer EOD Webhook & Maintenance

| Method | Endpoint | Description | Responses |
| :--- | :--- | :--- | :--- |
| `POST` | `/api/v1/batches/eod-complete` | Called by Airflow/Cloud Composer after EOD batch; idempotently queues all matching enabled EOD `ReportConfig`s | `202`, `400`, `500` |
| `POST` | `/api/v1/maintenance/retention` | Manually trigger retention sweep (purges files & runs past `retention.days` / `retention.maxRuns`) | `200`, `500` |

**Example `POST /api/v1/batches/eod-complete` Request & Response:**
```json
// Request (from Airflow DAG: deploy/airflow/eod_report_export_dag.py)
{
  "reportingDate": "2026-12-12",
  "batchName": "global_eod_tb",
  "provider": "",
  "idempotencyKey": "airflow:global_eod_tb:2026-12-12"
}

// Response (202 Accepted)
{
  "batchName": "global_eod_tb",
  "reportingDate": "2026-12-12",
  "triggeredRuns": [ { "runId": "run_...", "status": "queued", "..." : "..." } ],
  "skippedDuplicates": 0
}
```

---

## 6. Prototype-to-Production Mapping

| Layer | Prototype Implementation | Production Replacement |
| :--- | :--- | :--- |
| **User Identity** | `X-User-Id` header + UI user switcher ([handler.go](file:///Users/dhwaj/sandbox/go-grid-api/internal/httpapi/handler.go)) | SSO / OIDC JWT middleware + IdP group sync |
| **Metadata & Runs DB** | `InMemoryMetadataRepo` + `InMemoryRunRepo` | PostgreSQL + `pgxpool` + PgBouncer ([001_init.sql](file:///Users/dhwaj/sandbox/go-grid-api/migrations/001_init.sql), [002_scheduled_exports.sql](file:///Users/dhwaj/sandbox/go-grid-api/migrations/002_scheduled_exports.sql)) |
| **Data Warehouses** | `MockTrialBalanceRepo` via `ProviderRegistry` | `cloud.google.com/go/bigquery` (GCP) + `aliyun-odps-go-sdk` (MaxCompute) |
| **Query Caching** | Direct call | Redis / Valkey + Go `singleflight` + BQ BI Engine / MaxCompute MCQA |
| **Object Storage** | `LocalS3Store` (`.data/s3/...`) ([object_store.go](file:///Users/dhwaj/sandbox/go-grid-api/internal/storage/object_store.go)) | AWS S3 (`aws-sdk-go-v2`), GCS, or Alibaba OSS + Pre-Signed Download URLs |
| **Job Queue / Workers** | In-process Go channel + 4 workers ([service.go](file:///Users/dhwaj/sandbox/go-grid-api/internal/exportsvc/service.go)) | Stateless Go worker pods polling Postgres `FOR UPDATE SKIP LOCKED` (or Pub/Sub / SQS) |
| **EOD Orchestrator** | UI Simulator button calling `/api/v1/batches/eod-complete` | Airflow / Cloud Composer DAG ([eod_report_export_dag.py](file:///Users/dhwaj/sandbox/go-grid-api/deploy/airflow/eod_report_export_dag.py)) |
