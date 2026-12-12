"""
Sample Apache Airflow / Google Cloud Composer DAG for Journey 3:
Triggers scheduled post-EOD Trial Balance report exports via the Go API
once the End-of-Day BigQuery / MaxCompute ledger batch completes.

Idempotency is guaranteed by passing `idempotencyKey = f"airflow:{batch_name}:{ds}"`,
so Airflow task retries never create duplicate ReportRuns.
"""

from datetime import datetime, timedelta
import json
import urllib.request

from airflow import DAG
from airflow.operators.python import PythonOperator

GO_API_BASE = "http://go-grid-api.finance.internal:8080"
BATCH_NAME = "global_eod_tb"


def trigger_eod_exports(ds: str, **_context) -> dict:
    payload = json.dumps(
        {
            "reportingDate": ds,
            "batchName": BATCH_NAME,
            "idempotencyKey": f"airflow:{BATCH_NAME}:{ds}",
        }
    ).encode("utf-8")

    req = urllib.request.Request(
        f"{GO_API_BASE}/api/v1/batches/eod-complete",
        data=payload,
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=30) as resp:
        result = json.loads(resp.read().decode("utf-8"))
        print(
            f"EOD batch {BATCH_NAME} ({ds}): triggered={len(result.get('triggeredRuns', []))}, "
            f"skipped_duplicates={result.get('skippedDuplicates', 0)}"
        )
        return result


with DAG(
    dag_id="eod_trial_balance_scheduled_exports",
    description="Trigger user-scheduled Trial Balance CSV exports to S3/GCS after EOD batch",
    start_date=datetime(2026, 1, 1),
    schedule="0 22 * * 1-5",  # Or trigger via Dataset / ExternalTaskSensor after EOD ledger load
    catchup=False,
    default_args={
        "owner": "finance-reporting",
        "retries": 3,
        "retry_delay": timedelta(minutes=2),
    },
    tags=["finance", "trial-balance", "exports"],
) as dag:
    # In production, place a BigQueryTableExistenceSensor / MaxCompute sensor upstream here.
    trigger_reports = PythonOperator(
        task_id="trigger_eod_report_runs",
        python_callable=trigger_eod_exports,
    )
