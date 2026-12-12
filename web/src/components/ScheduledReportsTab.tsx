import React, { useState } from 'react';
import type { EODBatchResult, ProviderType, ReportConfig, UserProfile } from '../types';

interface ScheduledReportsTabProps {
  currentUser: UserProfile | null;
  configs: ReportConfig[];
  onLoadInExplorer: (cfg: ReportConfig) => void;
  onRunNow: (cfg: ReportConfig, reportingDate: string) => Promise<void>;
  onToggleSchedule: (cfg: ReportConfig) => Promise<void>;
  onDeleteConfig: (cfg: ReportConfig) => Promise<void>;
  onSimulateEOD: (
    reportingDate: string,
    batchName: string,
    provider: ProviderType | ''
  ) => Promise<EODBatchResult>;
}

export const ScheduledReportsTab: React.FC<ScheduledReportsTabProps> = ({
  currentUser,
  configs,
  onLoadInExplorer,
  onRunNow,
  onToggleSchedule,
  onDeleteConfig,
  onSimulateEOD,
}) => {
  const today = new Date().toISOString().slice(0, 10);
  const [reportingDate, setReportingDate] = useState(today);
  const [batchName, setBatchName] = useState('global_eod_tb');
  const [providerFilter, setProviderFilter] = useState<ProviderType | ''>('');
  const [triggering, setTriggering] = useState(false);
  const [eodMsg, setEodMsg] = useState<string | null>(null);

  const userConfigs = configs.filter((c) => !c.isSystem);
  const systemConfigs = configs.filter((c) => c.isSystem);

  const handleEODClick = async (e: React.FormEvent) => {
    e.preventDefault();
    setTriggering(true);
    setEodMsg(null);
    try {
      const res = await onSimulateEOD(reportingDate, batchName, providerFilter);
      setEodMsg(
        `Airflow EOD Batch "${res.batchName}" (${res.reportingDate}): queued ${res.triggeredRuns.length} run(s)` +
          (res.skippedDuplicates > 0
            ? `, skipped ${res.skippedDuplicates} already-triggered duplicate(s) (idempotent)`
            : '') +
          '. Check the "Export Runs & Downloads" tab.'
      );
    } catch (err: unknown) {
      setEodMsg(err instanceof Error ? err.message : 'Failed to trigger EOD batch');
    } finally {
      setTriggering(false);
    }
  };

  return (
    <div className="tab-stack">
      {/* Airflow / Cloud Composer EOD Simulator */}
      <section className="eod-panel">
        <div className="eod-panel-head">
          <div>
            <h2>Airflow / Cloud Composer Post-EOD Batch Trigger (Journey 3)</h2>
            <p className="subtitle">
              Simulates Airflow calling <code>POST /api/v1/batches/eod-complete</code> after EOD
              ledger close. Each scheduled report executes under its owner&apos;s live entity &amp;
              cost-center entitlements.
            </p>
          </div>
        </div>
        <form className="eod-form" onSubmit={handleEODClick}>
          <label className="field">
            <span>Reporting Date</span>
            <input
              type="date"
              value={reportingDate}
              onChange={(e) => setReportingDate(e.target.value)}
            />
          </label>
          <label className="field">
            <span>Batch Name</span>
            <input
              type="text"
              value={batchName}
              onChange={(e) => setBatchName(e.target.value)}
            />
          </label>
          <label className="field">
            <span>Provider Scope</span>
            <select
              value={providerFilter}
              onChange={(e) => setProviderFilter(e.target.value as ProviderType | '')}
            >
              <option value="">All Providers (BigQuery + MaxCompute)</option>
              <option value="bigquery">BigQuery (GCP) only</option>
              <option value="maxcompute">MaxCompute (Alibaba) only</option>
            </select>
          </label>
          <button type="submit" className="btn btn-primary" disabled={triggering}>
            {triggering ? 'Triggering...' : 'Simulate Airflow EOD Batch'}
          </button>
        </form>
        {eodMsg && <div className="info-banner">{eodMsg}</div>}
      </section>

      {/* Saved User ReportConfigs */}
      <section className="panel-card">
        <div className="panel-header">
          <h3>
            Saved &amp; Scheduled ReportConfigs ({userConfigs.length}){' '}
            {currentUser?.role === 'admin' ? '— All Users (Admin View)' : `— ${currentUser?.userId}`}
          </h3>
        </div>

        {userConfigs.length === 0 ? (
          <p className="empty-state">
            No saved report configurations yet. Go to <strong>Report Explorer</strong>, set your
            filters &amp; column layout, and click <strong>Save &amp; Schedule Layout</strong>.
          </p>
        ) : (
          <div className="table-scroll">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Report</th>
                  <th>Owner</th>
                  <th>Type / Provider</th>
                  <th>Filters &amp; Layout</th>
                  <th>Format</th>
                  <th>Schedule</th>
                  <th>Retention</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                {userConfigs.map((cfg) => (
                  <tr key={cfg.id}>
                    <td>
                      <div className="cell-title">{cfg.name}</div>
                      <div className="cell-sub">
                        <code>{cfg.id}</code>
                      </div>
                    </td>
                    <td>
                      <code>{cfg.ownerUserId}</code>
                    </td>
                    <td>
                      <div>
                        <code>{cfg.reportType}</code>
                      </div>
                      <span className={`pill pill-provider-${cfg.provider}`}>{cfg.provider}</span>
                    </td>
                    <td>
                      <div>
                        Entity <strong>{cfg.filters.entityCode}</strong> &middot;{' '}
                        {cfg.filters.fiscalPeriod || '2026-12'}
                        {cfg.filters.account ? ` · Acct:${cfg.filters.account}` : ''}
                        {cfg.filters.costCenter ? ` · CC:${cfg.filters.costCenter}` : ''}
                      </div>
                      <div className="cell-sub">
                        {cfg.columns.filter((c) => !c.hide).length} visible / {cfg.columns.length}{' '}
                        columns
                      </div>
                    </td>
                    <td>
                      <span className="pill">{cfg.fileFormat.toUpperCase()}</span>
                    </td>
                    <td>
                      <span className={`pill ${cfg.schedule.enabled ? 'badge-ok' : 'badge-muted'}`}>
                        {cfg.schedule.enabled ? 'ENABLED' : 'PAUSED'}
                      </span>
                      <div className="cell-sub">
                        {cfg.schedule.triggerType === 'eod_batch'
                          ? `EOD: ${cfg.schedule.batchName || 'global_eod_tb'}`
                          : cfg.schedule.triggerType === 'cron'
                          ? `Cron: ${cfg.schedule.cronExpr}`
                          : 'Manual'}
                      </div>
                    </td>
                    <td>
                      {cfg.retention.days}d / max {cfg.retention.maxRuns}
                    </td>
                    <td>
                      <div className="row-actions">
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          onClick={() => onLoadInExplorer(cfg)}
                        >
                          Open
                        </button>
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          onClick={() => onRunNow(cfg, reportingDate)}
                        >
                          Run Now
                        </button>
                        <button
                          type="button"
                          className="btn btn-outline btn-sm"
                          onClick={() => onToggleSchedule(cfg)}
                        >
                          {cfg.schedule.enabled ? 'Pause' : 'Enable'}
                        </button>
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          onClick={() => onDeleteConfig(cfg)}
                        >
                          Delete
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* System Templates */}
      <section className="panel-card">
        <div className="panel-header">
          <h3>System Base Templates ({systemConfigs.length})</h3>
        </div>
        <div className="template-grid">
          {systemConfigs.map((cfg) => (
            <div key={cfg.id} className="template-card">
              <div className="cell-title">{cfg.name}</div>
              <p className="cell-sub">{cfg.description}</p>
              <div className="template-meta">
                <code>{cfg.reportType}</code>
                <span className={`pill pill-provider-${cfg.provider}`}>{cfg.provider}</span>
                <span className="pill">{cfg.columns.length} cols</span>
              </div>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => onLoadInExplorer(cfg)}
              >
                Open in Explorer
              </button>
            </div>
          ))}
        </div>
      </section>
    </div>
  );
};
