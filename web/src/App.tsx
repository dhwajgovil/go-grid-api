import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AgGridReact } from 'ag-grid-react';
import {
  ColDef,
  SortChangedEvent,
  ValueFormatterParams,
  ValueGetterParams,
  themeQuartz,
} from 'ag-grid-community';
import {
  createReportConfig,
  createReportRun,
  deleteReportConfig,
  fetchEntities,
  fetchHierarchies,
  fetchReportConfigs,
  fetchReportRuns,
  fetchUsers,
  queryReport,
  triggerEODBatch,
  triggerRetentionCleanup,
  updateReportConfig,
} from './api';
import { PivotDrilldownGrid } from './components/PivotDrilldownGrid';
import { ReportRunsTab } from './components/ReportRunsTab';
import { ScheduleModal } from './components/ScheduleModal';
import { ScheduledReportsTab } from './components/ScheduledReportsTab';
import type {
  ColumnConfig,
  Entity,
  ExplorerQueryState,
  HierarchyDefinition,
  ProviderType,
  ReportConfig,
  ReportQueryResponse,
  ReportRun,
  ReportSummary,
  TrialBalanceRow,
  UserProfile,
} from './types';

type ActiveTab = 'explorer' | 'scheduled' | 'runs';
type ExplorerViewMode = 'pivot' | 'flat';

const PAGE_SIZES = [25, 50, 100, 250, 500];

const formatAmount = (value: number | undefined | null, currency?: string): string => {
  if (value == null || Number.isNaN(value)) return '0.00';
  const formatted = new Intl.NumberFormat('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(value);
  return currency ? `${currency} ${formatted}` : formatted;
};

export default function App() {
  const gridRef = useRef<AgGridReact<TrialBalanceRow>>(null);

  // User Identity & RBAC state
  const [users, setUsers] = useState<UserProfile[]>([]);
  const [currentUserId, setCurrentUserId] = useState<string>('alice@finance.com');
  const [currentUser, setCurrentUser] = useState<UserProfile | null>(null);

  // Active navigation tab (3 User Journeys) & Explorer view mode
  const [activeTab, setActiveTab] = useState<ActiveTab>('explorer');
  const [viewMode, setViewMode] = useState<ExplorerViewMode>('pivot');

  // Reference metadata scoped to logged-in user
  const [entities, setEntities] = useState<Entity[]>([]);
  const [periods, setPeriods] = useState<string[]>(['2026-12']);
  const [hierarchies, setHierarchies] = useState<HierarchyDefinition[]>([]);
  const [reportConfigs, setReportConfigs] = useState<ReportConfig[]>([]);
  const [runs, setRuns] = useState<ReportRun[]>([]);
  const [pivotSummary, setPivotSummary] = useState<{ summary: ReportSummary; totalRows: number } | null>(null);

  // Active Explorer query state (Journey 1 — driven by ReportConfig ID)
  const [query, setQuery] = useState<ExplorerQueryState>({
    reportId: 'rpt-tb-accounting',
    entity: 'US01',
    period: '2026-12',
    provider: 'bigquery',
    account: '',
    costCenter: '',
    search: '',
    sortBy: 'seg2Account',
    sortDir: 'asc',
    page: 1,
    pageSize: 100,
  });

  // Draft filter inputs
  const [accountDraft, setAccountDraft] = useState('');
  const [costCenterDraft, setCostCenterDraft] = useState('');
  const [searchDraft, setSearchDraft] = useState('');
  const [jumpPageInput, setJumpPageInput] = useState('1');

  // Data & UX feedback
  const [pageData, setPageData] = useState<ReportQueryResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [toast, setToast] = useState<string | null>(null);
  const [scheduleModalOpen, setScheduleModalOpen] = useState(false);

  // 1. Load available demo users & segment hierarchies once
  useEffect(() => {
    Promise.all([fetchUsers(), fetchHierarchies()])
      .then(([userList, hierList]) => {
        setUsers(userList);
        setHierarchies(hierList);
      })
      .catch((err: unknown) => setError(err instanceof Error ? err.message : 'Failed to load reference data'));
  }, []);

  const refreshRuns = useCallback(async () => {
    try {
      const list = await fetchReportRuns(currentUserId);
      setRuns(list);
    } catch {
      // non-fatal during polling
    }
  }, [currentUserId]);

  const refreshConfigs = useCallback(async () => {
    const configs = await fetchReportConfigs(currentUserId);
    setReportConfigs(configs);
  }, [currentUserId]);

  // 2. Whenever user identity changes, reload entitlements, entities, configs, and runs
  useEffect(() => {
    let active = true;
    setError(null);
    Promise.all([
      fetchEntities(currentUserId),
      fetchReportConfigs(currentUserId),
      fetchReportRuns(currentUserId),
    ])
      .then(([entityRes, configs, runList]) => {
        if (!active) return;
        setCurrentUser(entityRes.user);
        setEntities(entityRes.entities);
        setPeriods(entityRes.periods);
        setReportConfigs(configs);
        setRuns(runList);

        setQuery((prev) => {
          const allowedCodes = entityRes.entities.map((e) => e.code);
          const nextEntity = allowedCodes.includes(prev.entity)
            ? prev.entity
            : allowedCodes[0] ?? '';
          const validReport = configs.some((c) => c.id === prev.reportId)
            ? prev.reportId
            : configs[0]?.id ?? 'rpt-tb-accounting';
          return { ...prev, reportId: validReport, entity: nextEntity, page: 1 };
        });
      })
      .catch((err: unknown) => {
        if (!active) return;
        setError(err instanceof Error ? err.message : 'Failed to load user workspace');
      });
    return () => {
      active = false;
    };
  }, [currentUserId]);

  // 3. Auto-poll runs while any run is queued/running
  useEffect(() => {
    const hasActive = runs.some((r) => r.status === 'queued' || r.status === 'running');
    if (!hasActive) return;
    const timer = window.setInterval(() => {
      void refreshRuns();
    }, 1500);
    return () => window.clearInterval(timer);
  }, [runs, refreshRuns]);

  // 4. Unified Journey 1 Online Flat Query: POST /api/v1/reports/{reportId}/query
  useEffect(() => {
    if (viewMode !== 'flat' || !query.entity || !query.reportId) return;
    const controller = new AbortController();
    setLoading(true);
    setError(null);

    queryReport(
      currentUserId,
      query.reportId,
      {
        provider: query.provider,
        filters: {
          entityCode: query.entity,
          fiscalPeriod: query.period,
          account: query.account,
          costCenter: query.costCenter,
          search: query.search,
        },
        sort: query.sortBy ? { field: query.sortBy, dir: query.sortDir } : undefined,
        page: query.page,
        pageSize: query.pageSize,
      },
      controller.signal
    )
      .then((data) => {
        setPageData(data);
        setJumpPageInput(String(data.page));
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return;
        setError(err instanceof Error ? err.message : 'Failed to query report');
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });

    return () => controller.abort();
  }, [viewMode, currentUserId, query]);

  const activeFilters = useMemo(
    () => ({
      entityCode: query.entity,
      fiscalPeriod: query.period,
      account: query.account,
      costCenter: query.costCenter,
      search: query.search,
    }),
    [query.entity, query.period, query.account, query.costCenter, query.search]
  );

  const handlePivotSummaryChange = useCallback((summary: ReportSummary, totalLeafRows: number) => {
    setPivotSummary({ summary, totalRows: totalLeafRows });
  }, []);

  const handleExportBranchToS3 = useCallback(
    async (hierIds: string[], path: string[], branchLabel: string) => {
      setError(null);
      try {
        const today = new Date().toISOString().slice(0, 10);
        const run = await createReportRun(currentUserId, query.reportId, {
          reportName: `${branchLabel} (${query.entity})`,
          provider: query.provider,
          reportingDate: today,
          fileFormat: 'csv',
          filters: activeFilters,
          drilldown: { hierarchies: hierIds, path },
        });
        setToast(
          `Queued branch S3 CSV export ${run.runId} for "${branchLabel}". Open "Export Runs & S3 Downloads" to download.`
        );
        await refreshRuns();
      } catch (err: unknown) {
        setError(err instanceof Error ? err.message : 'Failed to queue branch export');
      }
    },
    [currentUserId, query.reportId, query.provider, query.entity, activeFilters, refreshRuns]
  );

  const activeConfig = useMemo(
    () => reportConfigs.find((c) => c.id === query.reportId) ?? reportConfigs[0],
    [reportConfigs, query.reportId]
  );

  const activeEntity = useMemo(
    () => entities.find((e) => e.code === query.entity),
    [entities, query.entity]
  );

  // Build AG Grid columnDefs dynamically from the active ReportConfig (supports up to 100 cols)
  const columnDefs = useMemo<ColDef<TrialBalanceRow>[]>(() => {
    if (!activeConfig) return [];
    return activeConfig.columns.map((col) => {
      const isCurrency = col.type === 'currency';
      const isDynamicExtra = col.field.startsWith('attr_');

      const def: ColDef<TrialBalanceRow> = {
        colId: col.field,
        field: isDynamicExtra ? undefined : (col.field as keyof TrialBalanceRow),
        valueGetter: isDynamicExtra
          ? (p: ValueGetterParams<TrialBalanceRow>) => p.data?.extra?.[col.field] ?? ''
          : undefined,
        headerName: col.headerName,
        width: col.width,
        minWidth: 90,
        hide: col.hide,
        sortable: col.sortable,
        comparator: col.sortable ? () => 0 : undefined,
        sort: query.sortBy === col.field ? query.sortDir : null,
        pinned: col.pinned || undefined,
        resizable: true,
        filter: false,
      };
      if (isCurrency) {
        def.cellClass = 'cell-number';
        def.headerClass = 'header-number';
        def.valueFormatter = (p: ValueFormatterParams<TrialBalanceRow, number>) =>
          formatAmount(p.value);
      }
      return def;
    });
  }, [activeConfig, query.sortBy, query.sortDir]);

  const defaultColDef = useMemo<ColDef<TrialBalanceRow>>(
    () => ({
      resizable: true,
      suppressHeaderMenuButton: true,
    }),
    []
  );

  // Capture live AG Grid column order & visibility for S3 export or saving a ReportConfig
  const captureCurrentColumns = useCallback((): ColumnConfig[] => {
    const baseCols = activeConfig?.columns ?? [];
    const api = gridRef.current?.api;
    if (!api) return baseCols;

    const byField = new Map(baseCols.map((c) => [c.field, c]));
    const gridState = api.getColumnState();
    if (!gridState || gridState.length === 0) return baseCols;

    const ordered: ColumnConfig[] = [];
    for (const st of gridState) {
      const meta = byField.get(st.colId);
      if (!meta) continue;
      ordered.push({
        ...meta,
        width: st.width ?? meta.width,
        hide: Boolean(st.hide),
        pinned: (st.pinned as 'left' | 'right' | '') || '',
      });
    }
    return ordered.length > 0 ? ordered : baseCols;
  }, [activeConfig]);

  const handleSortChanged = useCallback((event: SortChangedEvent<TrialBalanceRow>) => {
    const sortedCol = event.api.getColumnState().find((c) => c.sort != null);
    const nextSortBy = sortedCol?.colId ?? '';
    const nextSortDir = (sortedCol?.sort ?? 'asc') as 'asc' | 'desc';

    setQuery((prev) => {
      if (prev.sortBy === nextSortBy && prev.sortDir === nextSortDir) return prev;
      return { ...prev, sortBy: nextSortBy, sortDir: nextSortDir, page: 1 };
    });
  }, []);

  const handleApplyFilters = (e: React.FormEvent) => {
    e.preventDefault();
    setQuery((prev) => ({
      ...prev,
      account: accountDraft,
      costCenter: costCenterDraft,
      search: searchDraft,
      page: 1,
    }));
  };

  const handleResetFilters = () => {
    setAccountDraft('');
    setCostCenterDraft('');
    setSearchDraft('');
    setQuery((prev) => ({
      ...prev,
      account: '',
      costCenter: '',
      search: '',
      page: 1,
    }));
  };

  const handleSelectReport = (reportId: string) => {
    const cfg = reportConfigs.find((c) => c.id === reportId);
    if (!cfg) return;
    const allowedCodes = entities.map((e) => e.code);
    const ent = allowedCodes.includes(cfg.filters.entityCode)
      ? cfg.filters.entityCode
      : allowedCodes[0] ?? query.entity;

    setAccountDraft(cfg.filters.account ?? '');
    setCostCenterDraft(cfg.filters.costCenter ?? '');
    setSearchDraft(cfg.filters.search ?? '');
    setQuery({
      reportId: cfg.id,
      entity: ent,
      period: cfg.filters.fiscalPeriod || '2026-12',
      provider: cfg.provider,
      account: cfg.filters.account ?? '',
      costCenter: cfg.filters.costCenter ?? '',
      search: cfg.filters.search ?? '',
      sortBy: cfg.filters.sortBy || 'seg2Account',
      sortDir: (cfg.filters.sortDir as 'asc' | 'desc') || 'asc',
      page: 1,
      pageSize: cfg.defaultPageSize || 100,
    });
  };

  // --- Journey 1: Current Page CSV ---
  const handleExportDisplayedCsv = () => {
    const api = gridRef.current?.api;
    if (!api) return;
    api.exportDataAsCsv({
      fileName: `${query.reportId}_${query.entity}_${query.period}_p${query.page}.csv`,
    });
  };

  // --- Journey 2: Full Async CSV Export to S3 via POST /api/v1/reports/{reportId}/runs ---
  const handleExportFullToS3 = async () => {
    setError(null);
    try {
      const cols = captureCurrentColumns();
      const today = new Date().toISOString().slice(0, 10);
      const run = await createReportRun(currentUserId, query.reportId, {
        reportName: `${activeConfig?.name ?? 'Report'} (${query.entity})`,
        provider: query.provider,
        reportingDate: today,
        fileFormat: 'csv',
        filters: {
          entityCode: query.entity,
          fiscalPeriod: query.period,
          account: query.account,
          costCenter: query.costCenter,
          search: query.search,
        },
        sort: query.sortBy ? { field: query.sortBy, dir: query.sortDir } : undefined,
        columns: cols,
      });
      setToast(
        `Queued S3 CSV export ${run.runId} (${run.provider}). Open "Export Runs & Downloads" to download.`
      );
      await refreshRuns();
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : 'Failed to queue S3 export');
    }
  };

  // --- Journey 3: Save & Schedule ReportConfig ---
  const handleSaveScheduledConfig = async (cfg: Partial<ReportConfig>) => {
    const created = await createReportConfig(currentUserId, cfg);
    await refreshConfigs();
    setToast(
      `Saved ReportConfig "${created.name}" (${created.schedule.enabled ? 'Scheduled' : 'Manual'}).`
    );
  };

  const handleLoadConfigInExplorer = (cfg: ReportConfig) => {
    handleSelectReport(cfg.id);
    setActiveTab('explorer');
  };

  const handleRunSavedNow = async (cfg: ReportConfig, reportingDate: string) => {
    const run = await createReportRun(currentUserId, cfg.id, {
      reportingDate,
      triggerSource: 'manual_schedule',
    });
    setToast(`Queued run ${run.runId} for "${cfg.name}".`);
    await refreshRuns();
    setActiveTab('runs');
  };

  const handleToggleSchedule = async (cfg: ReportConfig) => {
    await updateReportConfig(currentUserId, cfg.id, {
      ...cfg,
      schedule: { ...cfg.schedule, enabled: !cfg.schedule.enabled },
    });
    await refreshConfigs();
  };

  const handleDeleteConfig = async (cfg: ReportConfig) => {
    await deleteReportConfig(currentUserId, cfg.id);
    await refreshConfigs();
  };

  const handleSimulateEOD = async (
    reportingDate: string,
    batchName: string,
    provider: ProviderType | ''
  ) => {
    const res = await triggerEODBatch({ reportingDate, batchName, provider });
    await refreshRuns();
    return res;
  };

  const handleRetentionSweep = async () => {
    const res = await triggerRetentionCleanup();
    setToast(`Retention sweep complete: purged ${res.purgedRuns} expired run(s).`);
    await refreshRuns();
  };

  // Pagination helpers
  const activeSummary = viewMode === 'pivot' ? pivotSummary?.summary : pageData?.summary;
  const totalPages = pageData?.totalPages ?? 1;
  const totalRows = viewMode === 'pivot' ? (pivotSummary?.totalRows ?? 0) : (pageData?.totalRows ?? 0);
  const startRow = totalRows === 0 ? 0 : (query.page - 1) * query.pageSize + 1;
  const endRow = Math.min(query.page * query.pageSize, totalRows);
  const goToPage = (target: number) => {
    const clamped = Math.max(1, Math.min(totalPages || 1, target));
    setQuery((prev) => ({ ...prev, page: clamped }));
  };
  const handleJumpSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const parsed = parseInt(jumpPageInput, 10);
    if (!Number.isNaN(parsed)) goToPage(parsed);
  };

  const ccy = activeSummary?.currency || activeEntity?.currency || 'USD';
  const activeRunCount = runs.filter((r) => r.status === 'queued' || r.status === 'running').length;

  return (
    <div className="app-shell">
      {/* Top Bar with User Identity Switcher */}
      <header className="app-header">
        <div>
          <h1>Enterprise Financial Reporting Platform</h1>
          <p className="subtitle">
            Unified Report API &middot; Online Preview (<code>/query</code>) &amp; Offline S3 CSV
            Export (<code>/runs</code>) &middot; BigQuery &amp; MaxCompute &middot; Airflow EOD
          </p>
        </div>

        <div className="user-bar">
          <label className="user-select-wrap">
            <span>Signed in as</span>
            <select
              value={currentUserId}
              onChange={(e) => {
                setToast(null);
                setCurrentUserId(e.target.value);
              }}
            >
              {users.map((u) => (
                <option key={u.userId} value={u.userId}>
                  {u.displayName} [{u.role}]
                </option>
              ))}
            </select>
          </label>
          {currentUser && (
            <div className="entitlements-pill" title="Enforced server-side on queries and exports">
              <span>
                Entities: <strong>{currentUser.allowedEntities.join(', ')}</strong>
              </span>
              <span>&middot;</span>
              <span>
                Cost Centers: <strong>{currentUser.allowedCostCenters.join(', ')}</strong>
              </span>
            </div>
          )}
        </div>
      </header>

      {/* Primary Journey Navigation */}
      <nav className="nav-tabs" aria-label="User Journeys">
        <button
          type="button"
          className={activeTab === 'explorer' ? 'tab active' : 'tab'}
          onClick={() => setActiveTab('explorer')}
        >
          1. Report Explorer (Online Preview + S3 Export)
        </button>
        <button
          type="button"
          className={activeTab === 'scheduled' ? 'tab active' : 'tab'}
          onClick={() => setActiveTab('scheduled')}
        >
          2. Scheduled Reports &amp; EOD ({reportConfigs.filter((c) => !c.isSystem).length})
        </button>
        <button
          type="button"
          className={activeTab === 'runs' ? 'tab active' : 'tab'}
          onClick={() => {
            setActiveTab('runs');
            void refreshRuns();
          }}
        >
          3. Export Runs &amp; S3 Downloads ({runs.length})
          {activeRunCount > 0 && <span className="tab-badge">{activeRunCount} running</span>}
        </button>
      </nav>

      {toast && (
        <div className="toast-banner">
          <span>{toast}</span>
          <div className="row-actions">
            {activeTab !== 'runs' && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setActiveTab('runs')}
              >
                View Downloads
              </button>
            )}
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setToast(null)}>
              Dismiss
            </button>
          </div>
        </div>
      )}

      {error && <div className="error-banner">{error}</div>}

      {/* TAB 1: Report Explorer (Journeys 1 & 2 on unified Report resource) */}
      {activeTab === 'explorer' && (
        <>
          <form className="toolbar" onSubmit={handleApplyFilters}>
            <label className="field">
              <span>Report Template / Config</span>
              <select
                value={query.reportId}
                onChange={(e) => handleSelectReport(e.target.value)}
              >
                <optgroup label="System Templates">
                  {reportConfigs
                    .filter((c) => c.isSystem)
                    .map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.name}
                      </option>
                    ))}
                </optgroup>
                {reportConfigs.some((c) => !c.isSystem) && (
                  <optgroup label="Saved & Scheduled Reports">
                    {reportConfigs
                      .filter((c) => !c.isSystem)
                      .map((c) => (
                        <option key={c.id} value={c.id}>
                          {c.name} ({c.filters.entityCode})
                        </option>
                      ))}
                  </optgroup>
                )}
              </select>
            </label>

            <label className="field">
              <span>Provider</span>
              <select
                value={query.provider}
                onChange={(e) =>
                  setQuery((p) => ({ ...p, provider: e.target.value as ProviderType, page: 1 }))
                }
              >
                <option value="bigquery">BigQuery (GCP)</option>
                <option value="maxcompute">MaxCompute (Alibaba)</option>
                <option value="mock">Mock Local</option>
              </select>
            </label>

            <label className="field">
              <span>Entity (RBAC Filtered)</span>
              <select
                value={query.entity}
                onChange={(e) => setQuery((p) => ({ ...p, entity: e.target.value, page: 1 }))}
              >
                {entities.map((ent) => (
                  <option key={ent.code} value={ent.code}>
                    {ent.code} — {ent.name} ({ent.currency})
                  </option>
                ))}
              </select>
            </label>

            <label className="field field-sm">
              <span>Period</span>
              <select
                value={query.period}
                onChange={(e) => setQuery((p) => ({ ...p, period: e.target.value, page: 1 }))}
              >
                {periods.map((per) => (
                  <option key={per} value={per}>
                    {per}
                  </option>
                ))}
              </select>
            </label>

            <label className="field field-sm">
              <span>GL Account</span>
              <input
                type="text"
                placeholder="e.g. 100100"
                value={accountDraft}
                onChange={(e) => setAccountDraft(e.target.value)}
              />
            </label>

            <label className="field field-sm">
              <span>Cost Center</span>
              <input
                type="text"
                placeholder="e.g. CC100"
                value={costCenterDraft}
                onChange={(e) => setCostCenterDraft(e.target.value)}
              />
            </label>

            <label className="field field-grow">
              <span>Search Segments</span>
              <input
                type="text"
                placeholder="Product, project, contract ID..."
                value={searchDraft}
                onChange={(e) => setSearchDraft(e.target.value)}
              />
            </label>

            <div className="toolbar-actions">
              <button type="submit" className="btn btn-primary">
                Apply
              </button>
              <button type="button" className="btn btn-ghost" onClick={handleResetFilters}>
                Reset
              </button>
            </div>
          </form>

          {/* KPI Summary */}
          <section className="kpi-strip">
            <div className="kpi-card">
              <span className="kpi-label">
                Entitled Rows ({viewMode === 'pivot' ? 'Pivot Tree' : `${columnDefs.length} Cols`})
              </span>
              <strong className="kpi-value">{totalRows.toLocaleString()}</strong>
            </div>
            <div className="kpi-card">
              <span className="kpi-label">Total Opening</span>
              <strong className="kpi-value">
                {formatAmount(activeSummary?.openingBalance, ccy)}
              </strong>
            </div>
            <div className="kpi-card">
              <span className="kpi-label">Total Period Debit</span>
              <strong className="kpi-value">{formatAmount(activeSummary?.debit, ccy)}</strong>
            </div>
            <div className="kpi-card">
              <span className="kpi-label">Total Period Credit</span>
              <strong className="kpi-value">{formatAmount(activeSummary?.credit, ccy)}</strong>
            </div>
            <div className="kpi-card">
              <span className="kpi-label">Report Summary Check</span>
              <strong
                className={`kpi-badge ${activeSummary?.balanced ? 'badge-ok' : 'badge-warn'}`}
              >
                {activeSummary
                  ? activeSummary.balanced
                    ? 'BALANCED (Dr = Cr)'
                    : 'RBAC / FILTERED SUBSET'
                  : '—'}
              </strong>
            </div>
          </section>

          {/* View Mode & Actions Bar (CSV Only) */}
          <section className="export-bar">
            <div className="export-group">
              <div className="view-mode-toggle" role="group" aria-label="Explorer View Mode">
                <button
                  type="button"
                  className={viewMode === 'pivot' ? 'active' : ''}
                  onClick={() => setViewMode('pivot')}
                >
                  Pivot Drill-Down (HSBC Hierarchy)
                </button>
                <button
                  type="button"
                  className={viewMode === 'flat' ? 'active' : ''}
                  onClick={() => setViewMode('flat')}
                >
                  Flat Paginated Table
                </button>
              </div>
              {viewMode === 'flat' && (
                <button
                  type="button"
                  className="btn btn-outline"
                  onClick={handleExportDisplayedCsv}
                  disabled={!pageData || pageData.rows.length === 0}
                >
                  Download Page CSV
                </button>
              )}
            </div>

            <div className="export-group">
              <span className="export-label">Journey 2 &amp; 3 (Offline S3 CSV):</span>
              <button
                type="button"
                className="btn btn-primary"
                onClick={handleExportFullToS3}
                disabled={totalRows === 0}
              >
                Export Full Report to S3 (CSV)
              </button>
              <button
                type="button"
                className="btn btn-secondary"
                onClick={() => setScheduleModalOpen(true)}
                disabled={!query.entity}
              >
                Save &amp; Schedule Layout...
              </button>
            </div>
          </section>

          {/* Pivot Drill-Down View vs Flat Paginated Table */}
          {viewMode === 'pivot' ? (
            <PivotDrilldownGrid
              userId={currentUserId}
              reportId={query.reportId}
              provider={query.provider}
              filters={activeFilters}
              hierarchies={hierarchies}
              onSummaryChange={handlePivotSummaryChange}
              onExportBranch={handleExportBranchToS3}
            />
          ) : (
            <>
              <main className="grid-wrapper">
                <AgGridReact<TrialBalanceRow>
                  ref={gridRef}
                  theme={themeQuartz}
                  rowData={pageData?.rows ?? []}
                  columnDefs={columnDefs}
                  defaultColDef={defaultColDef}
                  loading={loading}
                  animateRows={false}
                  getRowId={(params) => params.data.rowId}
                  onSortChanged={handleSortChanged}
                />
              </main>

              {/* Pagination Bar */}
              <footer className="pagination-bar">
                <div className="pagination-info">
                  Showing <strong>{startRow.toLocaleString()}</strong>&ndash;
                  <strong>{endRow.toLocaleString()}</strong> of{' '}
                  <strong>{totalRows.toLocaleString()}</strong> entitled rows (
                  <code>{query.reportId}</code> &middot; {query.provider})
                </div>

                <div className="pagination-controls">
                  <label className="page-size-select">
                    <span>Rows/page:</span>
                    <select
                      value={query.pageSize}
                      onChange={(e) =>
                        setQuery((p) => ({ ...p, pageSize: Number(e.target.value), page: 1 }))
                      }
                    >
                      {PAGE_SIZES.map((sz) => (
                        <option key={sz} value={sz}>
                          {sz}
                        </option>
                      ))}
                    </select>
                  </label>

                  <button
                    type="button"
                    className="btn btn-ghost"
                    onClick={() => goToPage(1)}
                    disabled={query.page <= 1 || loading}
                  >
                    &laquo; First
                  </button>
                  <button
                    type="button"
                    className="btn btn-ghost"
                    onClick={() => goToPage(query.page - 1)}
                    disabled={query.page <= 1 || loading}
                  >
                    &lsaquo; Prev
                  </button>

                  <form className="page-jump" onSubmit={handleJumpSubmit}>
                    <span>Page</span>
                    <input
                      type="number"
                      min={1}
                      max={Math.max(1, totalPages)}
                      value={jumpPageInput}
                      onChange={(e) => setJumpPageInput(e.target.value)}
                      aria-label="Current Page"
                    />
                    <span>of {Math.max(1, totalPages).toLocaleString()}</span>
                  </form>

                  <button
                    type="button"
                    className="btn btn-ghost"
                    onClick={() => goToPage(query.page + 1)}
                    disabled={query.page >= totalPages || loading}
                  >
                    Next &rsaquo;
                  </button>
                  <button
                    type="button"
                    className="btn btn-ghost"
                    onClick={() => goToPage(totalPages)}
                    disabled={query.page >= totalPages || loading}
                  >
                    Last &raquo;
                  </button>
                </div>
              </footer>
            </>
          )}
        </>
      )}

      {/* TAB 2: Scheduled Reports & Airflow EOD Trigger (Journey 3) */}
      {activeTab === 'scheduled' && (
        <ScheduledReportsTab
          currentUser={currentUser}
          configs={reportConfigs}
          onLoadInExplorer={handleLoadConfigInExplorer}
          onRunNow={handleRunSavedNow}
          onToggleSchedule={handleToggleSchedule}
          onDeleteConfig={handleDeleteConfig}
          onSimulateEOD={handleSimulateEOD}
        />
      )}

      {/* TAB 3: Export Runs & S3 Downloads (Journeys 2 & 3) */}
      {activeTab === 'runs' && (
        <ReportRunsTab
          currentUser={currentUser}
          runs={runs}
          onRefresh={() => void refreshRuns()}
          onRunRetention={handleRetentionSweep}
        />
      )}

      {/* Save & Schedule Modal */}
      {scheduleModalOpen && activeConfig && (
        <ScheduleModal
          reportType={activeConfig.reportType}
          provider={query.provider}
          filters={{
            entityCode: query.entity,
            fiscalPeriod: query.period,
            account: query.account,
            costCenter: query.costCenter,
            search: query.search,
            sortBy: query.sortBy,
            sortDir: query.sortDir,
          }}
          columns={captureCurrentColumns()}
          onClose={() => setScheduleModalOpen(false)}
          onSave={handleSaveScheduledConfig}
        />
      )}
    </div>
  );
}
