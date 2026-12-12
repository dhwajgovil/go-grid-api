package repository

// Multi-Cloud Data Provider Integration Blueprint
// ===============================================
// This prototype uses ProviderRegistry so you can register real warehouse
// adapters per cloud without changing HTTP handlers, ExportService, or React.
//
// 1. Google Cloud BigQuery (provider = "bigquery")
//    SDK: go get cloud.google.com/go/bigquery
//    - Interactive Pagination (Journey 1):
//      * Partition by fiscal_period (DATE), cluster by (entity_code, seg3_cost_center, seg2_account).
//      * Always bind server-side RBAC predicates as query parameters:
//          WHERE entity_code IN UNNEST(@allowed_entities)
//            AND (@all_cc OR seg3_cost_center IN UNNEST(@allowed_cost_centers))
//      * Materialize query result to a cached BQ table; share job/table ID in Redis
//        across stateless Go pods; paginate via tabledata.list pageToken.
//    - Full Async Exports (Journeys 2 & 3 — millions of rows x up to 100 columns):
//      * For large exports, push the export directly into BigQuery:
//          EXPORT DATA OPTIONS(uri='gs://<bucket>/<prefix>/*.csv', format='CSV', header=true, overwrite=true)
//          AS SELECT <selected_columns> FROM ...
//      * Or stream via BigQuery Storage Read API into S3/GCS multipart upload.
//
// 2. Alibaba Cloud MaxCompute (provider = "maxcompute")
//    SDK: go get github.com/aliyun/aliyun-odps-go-sdk
//    - Interactive Pagination (Journey 1):
//      * Use MaxCompute MCQA (Interactive Query) with partitioned tables on
//        (fiscal_period, entity_code) and RBAC predicates on allowed cost centers.
//    - Full Async Exports (Journeys 2 & 3 — millions of rows x up to 100 columns):
//      * Use MaxCompute Tunnel Download Session (parallel shard readers) streaming
//        directly to Alibaba OSS / S3 multipart upload, OR native MaxCompute
//        `UNLOAD FROM (...) INTO LOCATION 'oss://...' ROW FORMAT SERDE ...`
//
// 3. Postgres Metadata & Run State
//    SDK: go get github.com/jackc/pgx/v5/pgxpool
//    - Apply migrations/001_init.sql and migrations/002_scheduled_exports.sql.
//    - Workers claim queued runs safely across multiple Go pods with:
//        UPDATE report_runs SET status='running', started_at=NOW()
//        WHERE run_id = (
//          SELECT run_id FROM report_runs WHERE status='queued'
//          ORDER BY created_at ASC FOR UPDATE SKIP LOCKED LIMIT 1
//        ) RETURNING *;
