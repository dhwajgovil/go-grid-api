import React, { useState } from 'react';
import type {
  ColumnConfig,
  ProviderType,
  ReportConfig,
  ReportFilters,
  ReportType,
  ScheduleTriggerType,
} from '../types';

interface ScheduleModalProps {
  reportType: ReportType;
  provider: ProviderType;
  filters: ReportFilters;
  columns: ColumnConfig[];
  onClose: () => void;
  onSave: (cfg: Partial<ReportConfig>) => Promise<void>;
}

export const ScheduleModal: React.FC<ScheduleModalProps> = ({
  reportType,
  provider,
  filters,
  columns,
  onClose,
  onSave,
}) => {
  const visibleCount = columns.filter((c) => !c.hide).length;
  const [name, setName] = useState(
    `${filters.entityCode} ${reportType.replace('trial_balance_', '').toUpperCase()} EOD Pack`
  );
  const [description, setDescription] = useState(
    'Saved AG Grid layout & filters for scheduled post-EOD CSV delivery.'
  );
  const [selectedProvider, setSelectedProvider] = useState<ProviderType>(provider);
  const [triggerType, setTriggerType] = useState<ScheduleTriggerType>('eod_batch');
  const [enabled, setEnabled] = useState(true);
  const [batchName, setBatchName] = useState('global_eod_tb');
  const [cronExpr, setCronExpr] = useState('0 22 * * 1-5');
  const [timezone, setTimezone] = useState('UTC');
  const [retentionDays, setRetentionDays] = useState(30);
  const [maxRuns, setMaxRuns] = useState(10);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setErr(null);
    try {
      await onSave({
        name,
        description,
        reportType,
        provider: selectedProvider,
        filters,
        columns,
        fileFormat: 'csv',
        schedule: {
          enabled,
          triggerType,
          batchName: triggerType === 'eod_batch' ? batchName : undefined,
          cronExpr: triggerType === 'cron' ? cronExpr : undefined,
          timezone,
        },
        retention: {
          days: retentionDays,
          maxRuns,
        },
      });
      onClose();
    } catch (error: unknown) {
      setErr(error instanceof Error ? error.message : 'Failed to save report config');
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true">
      <div className="modal-card">
        <div className="modal-header">
          <h2>Save Layout &amp; Schedule Export (CSV)</h2>
          <button type="button" className="btn btn-ghost" onClick={onClose}>
            &times;
          </button>
        </div>

        <form onSubmit={handleSubmit} className="modal-form">
          <label className="field">
            <span>Report Name</span>
            <input
              type="text"
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </label>

          <label className="field">
            <span>Description</span>
            <input
              type="text"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
            />
          </label>

          <div className="modal-grid">
            <label className="field">
              <span>Warehouse Provider</span>
              <select
                value={selectedProvider}
                onChange={(e) => setSelectedProvider(e.target.value as ProviderType)}
              >
                <option value="bigquery">BigQuery (GCP)</option>
                <option value="maxcompute">MaxCompute (Alibaba)</option>
                <option value="mock">Mock Simulator</option>
              </select>
            </label>

            <label className="field">
              <span>File Format</span>
              <input type="text" value="CSV (UTF-8)" disabled />
            </label>
          </div>

          <div className="modal-summary">
            <div>
              <strong>Captured Layout:</strong> {visibleCount} visible columns (of {columns.length}) &middot;{' '}
              <code>{reportType}</code>
            </div>
            <div>
              <strong>Captured Filters:</strong> Entity <code>{filters.entityCode}</code>, Period{' '}
              <code>{filters.fiscalPeriod || '2026-12'}</code>
              {filters.account ? `, Account "${filters.account}"` : ''}
              {filters.costCenter ? `, Cost Center "${filters.costCenter}"` : ''}
              {filters.search ? `, Search "${filters.search}"` : ''}
            </div>
          </div>

          <div className="modal-grid">
            <label className="field">
              <span>Schedule Trigger</span>
              <select
                value={triggerType}
                onChange={(e) => setTriggerType(e.target.value as ScheduleTriggerType)}
              >
                <option value="eod_batch">After EOD Batch (Airflow / Composer)</option>
                <option value="cron">Cron Schedule</option>
                <option value="manual">Manual Only</option>
              </select>
            </label>

            {triggerType === 'eod_batch' && (
              <label className="field">
                <span>EOD Batch Name</span>
                <input
                  type="text"
                  value={batchName}
                  onChange={(e) => setBatchName(e.target.value)}
                />
              </label>
            )}

            {triggerType === 'cron' && (
              <label className="field">
                <span>Cron Expression</span>
                <input
                  type="text"
                  value={cronExpr}
                  onChange={(e) => setCronExpr(e.target.value)}
                />
              </label>
            )}
          </div>

          <div className="modal-grid-3">
            <label className="field">
              <span>Timezone</span>
              <input
                type="text"
                value={timezone}
                onChange={(e) => setTimezone(e.target.value)}
              />
            </label>
            <label className="field">
              <span>Retention (Days)</span>
              <input
                type="number"
                min={1}
                max={365}
                value={retentionDays}
                onChange={(e) => setRetentionDays(Number(e.target.value))}
              />
            </label>
            <label className="field">
              <span>Max Kept Runs</span>
              <input
                type="number"
                min={1}
                max={100}
                value={maxRuns}
                onChange={(e) => setMaxRuns(Number(e.target.value))}
              />
            </label>
          </div>

          <label className="checkbox-row">
            <input
              type="checkbox"
              checked={enabled}
              onChange={(e) => setEnabled(e.target.checked)}
            />
            <span>Schedule enabled (auto-run when EOD batch completes)</span>
          </label>

          {err && <div className="error-banner">{err}</div>}

          <div className="modal-actions">
            <button type="button" className="btn btn-ghost" onClick={onClose}>
              Cancel
            </button>
            <button type="submit" className="btn btn-primary" disabled={saving}>
              {saving ? 'Saving...' : 'Save ReportConfig'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
