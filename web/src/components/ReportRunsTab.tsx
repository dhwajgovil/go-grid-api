import React from 'react';
import { getRunDownloadUrl } from '../api';
import type { ReportRun, UserProfile } from '../types';

interface ReportRunsTabProps {
  currentUser: UserProfile | null;
  runs: ReportRun[];
  onRefresh: () => void;
  onRunRetention: () => Promise<void>;
}

function formatBytes(bytes: number): string {
  if (!bytes) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val.toFixed(idx === 0 ? 0 : 1)} ${units[idx]}`;
}

function formatTime(iso?: string): string {
  if (!iso) return '—';
  return new Date(iso).toLocaleString();
}

export const ReportRunsTab: React.FC<ReportRunsTabProps> = ({
  currentUser,
  runs,
  onRefresh,
  onRunRetention,
}) => {
  const hasActive = runs.some((r) => r.status === 'queued' || r.status === 'running');

  return (
    <div className="tab-stack">
      <section className="panel-card">
        <div className="panel-header">
          <div>
            <h2>
              Report Runs &amp; S3 CSV Downloads ({runs.length})
              {hasActive && <span className="pill badge-running">Live Polling...</span>}
            </h2>
            <p className="subtitle">
              All on-demand S3 exports (Journey 2) and post-EOD scheduled runs (Journey 3) scoped to{' '}
              <strong>{currentUser?.displayName}</strong>.
            </p>
          </div>
          <div className="row-actions">
            <button type="button" className="btn btn-outline" onClick={onRunRetention}>
              Run Retention Sweep
            </button>
            <button type="button" className="btn btn-secondary" onClick={onRefresh}>
              Refresh
            </button>
          </div>
        </div>

        {runs.length === 0 ? (
          <p className="empty-state">
            No export runs yet for this user. Request an async S3 CSV export from{' '}
            <strong>Report Explorer</strong> or trigger an EOD batch from{' '}
            <strong>Scheduled Reports</strong>.
          </p>
        ) : (
          <div className="table-scroll">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Run ID / Report</th>
                  <th>Owner / Trigger</th>
                  <th>Reporting Date</th>
                  <th>Status</th>
                  <th>Rows / Size</th>
                  <th>S3 File URI</th>
                  <th>Started / Completed</th>
                  <th>Download</th>
                </tr>
              </thead>
              <tbody>
                {runs.map((run) => (
                  <tr key={run.runId}>
                    <td>
                      <div className="cell-title">{run.reportName}</div>
                      <div className="cell-sub">
                        <code>{run.runId}</code> &middot; <code>{run.reportId}</code>
                      </div>
                    </td>
                    <td>
                      <div>
                        <code>{run.ownerUserId}</code>
                      </div>
                      <div className="cell-sub">
                        {run.triggerSource} &middot;{' '}
                        <span className={`pill pill-provider-${run.provider}`}>{run.provider}</span>
                      </div>
                    </td>
                    <td>
                      <strong>{run.reportingDate}</strong>
                      <div className="cell-sub">Entity: {run.filters.entityCode}</div>
                    </td>
                    <td>
                      <span className={`pill status-${run.status}`}>{run.status.toUpperCase()}</span>
                      {run.error && <div className="cell-error">{run.error}</div>}
                    </td>
                    <td>
                      <div>
                        <strong>{run.rowCount.toLocaleString()}</strong> rows
                      </div>
                      <div className="cell-sub">{formatBytes(run.sizeBytes)}</div>
                    </td>
                    <td>
                      {run.fileUri ? (
                        <code className="uri-code" title={run.fileUri}>
                          {run.fileUri}
                        </code>
                      ) : (
                        '—'
                      )}
                    </td>
                    <td>
                      <div className="cell-sub">Start: {formatTime(run.startedAt)}</div>
                      <div className="cell-sub">Done: {formatTime(run.completedAt)}</div>
                    </td>
                    <td>
                      {run.status === 'completed' && currentUser ? (
                        <a
                          className="btn btn-primary btn-sm link-btn"
                          href={getRunDownloadUrl(currentUser.userId, run.runId)}
                        >
                          Download CSV
                        </a>
                      ) : (
                        <button type="button" className="btn btn-ghost btn-sm" disabled>
                          {run.status === 'failed' ? 'Failed' : 'Pending...'}
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
};
