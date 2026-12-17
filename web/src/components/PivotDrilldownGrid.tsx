import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AgGridReact } from 'ag-grid-react';
import {
  ColDef,
  ICellRendererParams,
  RowClassParams,
  ValueFormatterParams,
  themeQuartz,
} from 'ag-grid-community';
import { queryReport } from '../api';
import type {
  HierarchyDefinition,
  HierarchyNode,
  ProviderType,
  ReportFilters,
  ReportSummary,
  TrialBalanceRow,
} from '../types';

interface PivotTreeRow extends HierarchyNode {
  treeKey: string;
  expanded: boolean;
  loadingChildren: boolean;
  isBottomHierarchyLevel: boolean;
}

interface PivotPreset {
  id: string;
  label: string;
  hierarchies: string[];
}

const PIVOT_PRESETS: PivotPreset[] = [
  {
    id: 'acct_only',
    label: 'Account Statement (HSBC IFRS)',
    hierarchies: ['acct_ifrs_std'],
  },
  {
    id: 'acct_then_cc',
    label: 'Account Statement → Cost Center Org',
    hierarchies: ['acct_ifrs_std', 'cc_org_tree'],
  },
  {
    id: 'cc_then_acct',
    label: 'Cost Center Org → Account Statement',
    hierarchies: ['cc_org_tree', 'acct_ifrs_std'],
  },
  {
    id: 'cc_only',
    label: 'Cost Center Org Only',
    hierarchies: ['cc_org_tree'],
  },
];

const formatAmount = (value: number | undefined | null): string => {
  if (value == null || Number.isNaN(value)) return '0.00';
  return new Intl.NumberFormat('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(value);
};

interface PivotDrilldownGridProps {
  userId: string;
  reportId: string;
  provider: ProviderType;
  filters: ReportFilters;
  hierarchies: HierarchyDefinition[];
  onSummaryChange: (summary: ReportSummary, totalLeafRows: number) => void;
  onExportBranch: (hierarchies: string[], path: string[], branchLabel: string) => Promise<void>;
}

export const PivotDrilldownGrid: React.FC<PivotDrilldownGridProps> = ({
  userId,
  reportId,
  provider,
  filters,
  hierarchies,
  onSummaryChange,
  onExportBranch,
}) => {
  const gridRef = useRef<AgGridReact<PivotTreeRow>>(null);
  const [presetId, setPresetId] = useState<string>('acct_then_cc');
  const [treeRows, setTreeRows] = useState<PivotTreeRow[]>([]);
  const [rootLoading, setRootLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Leaf operational detail drawer state (when user drills into operational rows under a node)
  const [leafTarget, setLeafTarget] = useState<{
    label: string;
    path: string[];
    page: number;
    pageSize: number;
    totalRows: number;
    totalPages: number;
    rows: TrialBalanceRow[];
    loading: boolean;
  } | null>(null);

  const activePreset = useMemo(
    () => PIVOT_PRESETS.find((p) => p.id === presetId) ?? PIVOT_PRESETS[0],
    [presetId]
  );

  // Compute total depth across the selected hierarchy stack
  const totalHierarchyDepth = useMemo(() => {
    const byId = new Map(hierarchies.map((h) => [h.id, h]));
    return activePreset.hierarchies.reduce((acc, id) => acc + (byId.get(id)?.levels.length ?? 0), 0);
  }, [hierarchies, activePreset]);

  const levelTrailLabels = useMemo(() => {
    const byId = new Map(hierarchies.map((h) => [h.id, h]));
    const labels: string[] = [];
    for (const id of activePreset.hierarchies) {
      const def = byId.get(id);
      if (def) {
        for (const lvl of def.levels) labels.push(lvl.label);
      }
    }
    labels.push('Operational / Contract Rows');
    return labels;
  }, [hierarchies, activePreset]);

  const toTreeRows = useCallback(
    (nodes: HierarchyNode[]): PivotTreeRow[] =>
      nodes.map((n) => ({
        ...n,
        treeKey: n.path.join('::'),
        expanded: false,
        loadingChildren: false,
        isBottomHierarchyLevel: totalHierarchyDepth > 0 && n.depth + 1 >= totalHierarchyDepth,
      })),
    [totalHierarchyDepth]
  );

  // Load Root Level (path = []) whenever entity, period, filters, user, reportId, or preset changes
  const loadRoot = useCallback(() => {
    if (!filters.entityCode || !reportId) return;
    const controller = new AbortController();
    setRootLoading(true);
    setError(null);
    setLeafTarget(null);

    queryReport(
      userId,
      reportId,
      {
        provider,
        filters,
        drilldown: {
          hierarchies: activePreset.hierarchies,
          path: [],
        },
        page: 1,
        pageSize: 200,
      },
      controller.signal
    )
      .then((res) => {
        if (res.mode !== 'hierarchy') {
          setError(
            'Backend returned flat data instead of hierarchy nodes. Please restart the Go API server (`go run .`) so it runs the latest feature/hierarchy-drilldown code.'
          );
          setTreeRows([]);
          return;
        }
        const nodes = res.nodes ?? [];
        setTreeRows(toTreeRows(nodes));
        const totalLeaves = nodes.reduce((sum, n) => sum + n.leafRowCount, 0);
        onSummaryChange(res.summary, totalLeaves);
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return;
        setError(err instanceof Error ? err.message : 'Failed to load hierarchy root');
      })
      .finally(() => {
        if (!controller.signal.aborted) setRootLoading(false);
      });

    return () => controller.abort();
  }, [userId, reportId, provider, filters, activePreset, toTreeRows, onSummaryChange]);

  useEffect(() => {
    return loadRoot();
  }, [loadRoot]);

  // Load paginated leaf rows for any clicked node (even mid-tree or bottom-tree!)
  const inspectLeafRows = useCallback(
    async (label: string, path: string[], page = 1, pageSize = 25) => {
      setLeafTarget((prev) => ({
        label,
        path,
        page,
        pageSize,
        totalRows: prev?.path.join('::') === path.join('::') ? prev.totalRows : 0,
        totalPages: prev?.path.join('::') === path.join('::') ? prev.totalPages : 1,
        rows: prev?.path.join('::') === path.join('::') ? prev.rows : [],
        loading: true,
      }));
      try {
        // Pad path or query leaf rows scoped to this branch by passing only hierarchies up to path depth
        // Actually our backend returns leaf rows when len(path) == len(steps); to inspect leaves from
        // ANY node at ANY depth, we pass a special leaf fetch OR if at bottom level pass full path!
        // Even better: when at bottom level, POST /query with full path returns IsLeafLevel=true rows!
        // For mid-tree nodes, we query flat rows with filters (or drilldown path if bottom).
        const res = await queryReport(userId, reportId, {
          provider,
          filters,
          drilldown: {
            hierarchies: activePreset.hierarchies,
            path,
          },
          page,
          pageSize,
        });

        // If the node is above leaf depth, res.nodes has children; let user expand in tree OR
        // fetch leaf rows when they reach the bottom hierarchy level:
        if (res.drilldown?.isLeafLevel) {
          setLeafTarget({
            label,
            path,
            page: res.page,
            pageSize: res.pageSize,
            totalRows: res.totalRows,
            totalPages: res.totalPages,
            rows: res.rows,
            loading: false,
          });
        } else {
          setLeafTarget(null);
        }
      } catch (err: unknown) {
        setError(err instanceof Error ? err.message : 'Failed to load leaf rows');
        setLeafTarget(null);
      }
    },
    [userId, reportId, provider, filters, activePreset]
  );

  // Lazy Expand / Collapse handler (Excel-style server-side GROUP BY per click)
  const toggleExpand = useCallback(
    async (target: PivotTreeRow) => {
      // Bottom hierarchy node -> inspect underlying operational/contract leaf rows
      if (target.isBottomHierarchyLevel) {
        await inspectLeafRows(target.label, target.path, 1, 25);
        return;
      }

      const prefix = target.treeKey + '::';

      // Collapse: remove all descendants under this treeKey
      if (target.expanded) {
        setTreeRows((prev) =>
          prev
            .filter((r) => !r.treeKey.startsWith(prefix))
            .map((r) => (r.treeKey === target.treeKey ? { ...r, expanded: false } : r))
        );
        return;
      }

      // Expand: mark loading, query Go API for direct children of target.path, splice directly below
      setTreeRows((prev) =>
        prev.map((r) => (r.treeKey === target.treeKey ? { ...r, loadingChildren: true } : r))
      );

      try {
        const res = await queryReport(userId, reportId, {
          provider,
          filters,
          drilldown: {
            hierarchies: activePreset.hierarchies,
            path: target.path,
          },
          page: 1,
          pageSize: 200,
        });

        const children = toTreeRows(res.nodes ?? []);
        setTreeRows((prev) => {
          const idx = prev.findIndex((r) => r.treeKey === target.treeKey);
          if (idx === -1) return prev;
          const next = [...prev];
          next[idx] = { ...next[idx], expanded: true, loadingChildren: false };
          next.splice(idx + 1, 0, ...children);
          return next;
        });
      } catch (err: unknown) {
        setError(err instanceof Error ? err.message : 'Failed to expand hierarchy node');
        setTreeRows((prev) =>
          prev.map((r) => (r.treeKey === target.treeKey ? { ...r, loadingChildren: false } : r))
        );
      }
    },
    [userId, reportId, provider, filters, activePreset, toTreeRows, inspectLeafRows]
  );

  const handleExportTreeCsv = () => {
    gridRef.current?.api?.exportDataAsCsv({
      fileName: `pivot_${reportId}_${filters.entityCode}_${filters.fiscalPeriod || '2026-12'}.csv`,
    });
  };

  const columnDefs = useMemo<ColDef<PivotTreeRow>[]>(
    () => [
      {
        colId: 'hierarchyNode',
        headerName: 'Financial Statement / Hierarchy Drill-Down',
        field: 'label',
        width: 440,
        minWidth: 340,
        pinned: 'left',
        sortable: false,
        cellRenderer: (params: ICellRendererParams<PivotTreeRow>) => {
          const row = params.data;
          if (!row) return null;
          const indentPx = row.depth * 22;
          return (
            <div className="tree-cell" style={{ paddingLeft: `${indentPx}px` }}>
              <button
                type="button"
                className={`tree-toggle ${row.isBottomHierarchyLevel ? 'tree-toggle-leaf' : ''}`}
                onClick={() => void toggleExpand(row)}
                disabled={row.loadingChildren}
                title={
                  row.isBottomHierarchyLevel
                    ? 'Inspect underlying operational rows'
                    : row.expanded
                    ? 'Collapse'
                    : 'Expand'
                }
              >
                {row.loadingChildren
                  ? '…'
                  : row.isBottomHierarchyLevel
                  ? '▤'
                  : row.expanded
                  ? '▼'
                  : '▶'}
              </button>
              <span className={`tree-label depth-${Math.min(row.depth, 3)}`}>{row.label}</span>
              <span className="tree-level-tag">{row.levelName}</span>
            </div>
          );
        },
      },
      {
        field: 'leafRowCount',
        headerName: 'Leaf Rows',
        width: 115,
        cellClass: 'cell-number',
        headerClass: 'header-number',
        valueFormatter: (p: ValueFormatterParams<PivotTreeRow, number>) =>
          p.value != null ? p.value.toLocaleString() : '0',
      },
      {
        field: 'currency',
        headerName: 'CCY',
        width: 75,
      },
      {
        field: 'openingBalance',
        headerName: 'Opening Balance',
        width: 155,
        cellClass: 'cell-number',
        headerClass: 'header-number',
        valueFormatter: (p: ValueFormatterParams<PivotTreeRow, number>) => formatAmount(p.value),
      },
      {
        field: 'debit',
        headerName: 'Period Debit',
        width: 150,
        cellClass: 'cell-number',
        headerClass: 'header-number',
        valueFormatter: (p: ValueFormatterParams<PivotTreeRow, number>) => formatAmount(p.value),
      },
      {
        field: 'credit',
        headerName: 'Period Credit',
        width: 150,
        cellClass: 'cell-number',
        headerClass: 'header-number',
        valueFormatter: (p: ValueFormatterParams<PivotTreeRow, number>) => formatAmount(p.value),
      },
      {
        field: 'closingBalance',
        headerName: 'Closing Balance',
        width: 160,
        pinned: 'right',
        cellClass: 'cell-number cell-bold',
        headerClass: 'header-number',
        valueFormatter: (p: ValueFormatterParams<PivotTreeRow, number>) => formatAmount(p.value),
      },
      {
        colId: 'actions',
        headerName: 'Branch Export',
        width: 155,
        pinned: 'right',
        sortable: false,
        cellRenderer: (params: ICellRendererParams<PivotTreeRow>) => {
          const row = params.data;
          if (!row) return null;
          return (
            <div className="tree-actions">
              <button
                type="button"
                className="btn btn-outline btn-xs"
                onClick={() => void onExportBranch(activePreset.hierarchies, row.path, row.label)}
                title={`Queue S3 CSV export for only rows under "${row.label}"`}
              >
                Export S3 CSV
              </button>
            </div>
          );
        },
      },
    ],
    [toggleExpand, onExportBranch, activePreset]
  );

  const defaultColDef = useMemo<ColDef<PivotTreeRow>>(
    () => ({ resizable: true, suppressHeaderMenuButton: true }),
    []
  );

  const getRowClass = useCallback((params: RowClassParams<PivotTreeRow>) => {
    const d = params.data?.depth ?? 0;
    if (d === 0) return 'pivot-row-l0';
    if (d === 1) return 'pivot-row-l1';
    return '';
  }, []);

  return (
    <div className="pivot-container">
      {/* Pivot Hierarchy Controls */}
      <div className="pivot-toolbar">
        <div className="pivot-toolbar-left">
          <label className="pivot-select">
            <span>Pivot Hierarchy Stack:</span>
            <select value={presetId} onChange={(e) => setPresetId(e.target.value)}>
              {PIVOT_PRESETS.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.label}
                </option>
              ))}
            </select>
          </label>
          <div className="level-trail" title="Server-side GROUP BY drill-down sequence">
            {levelTrailLabels.map((lbl, idx) => (
              <React.Fragment key={`${lbl}-${idx}`}>
                <span className="trail-step">{lbl}</span>
                {idx < levelTrailLabels.length - 1 && <span className="trail-arrow">&rarr;</span>}
              </React.Fragment>
            ))}
          </div>
        </div>

        <div className="row-actions">
          <button type="button" className="btn btn-outline btn-sm" onClick={handleExportTreeCsv}>
            Download Pivot View CSV
          </button>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => loadRoot()}>
            Collapse All
          </button>
        </div>
      </div>

      {error && <div className="error-banner">{error}</div>}

      {/* Lazy Pivot Tree Grid */}
      <div className="grid-wrapper pivot-grid-wrapper">
        <AgGridReact<PivotTreeRow>
          ref={gridRef}
          theme={themeQuartz}
          rowData={treeRows}
          columnDefs={columnDefs}
          defaultColDef={defaultColDef}
          loading={rootLoading}
          animateRows={false}
          getRowId={(p) => p.data.treeKey}
          getRowClass={getRowClass}
        />
      </div>

      {/* Leaf Operational Detail Drawer */}
      {leafTarget && (
        <section className="panel-card leaf-drawer">
          <div className="panel-header">
            <div>
              <h3>
                Operational Leaf Detail: <strong>{leafTarget.label}</strong>{' '}
                <span className="pill">{leafTarget.totalRows.toLocaleString()} rows</span>
              </h3>
              <div className="cell-sub">
                Path: <code>{leafTarget.path.join(' / ')}</code>
              </div>
            </div>
            <div className="row-actions">
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() =>
                  void onExportBranch(activePreset.hierarchies, leafTarget.path, leafTarget.label)
                }
              >
                Export Leaf Slice to S3 (CSV)
              </button>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setLeafTarget(null)}
              >
                Close
              </button>
            </div>
          </div>

          <div className="table-scroll">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Company</th>
                  <th>GL Account</th>
                  <th>Cost Center</th>
                  <th>Department</th>
                  <th>Product</th>
                  <th>Region</th>
                  <th>Project</th>
                  <th>Contract ID</th>
                  <th style={{ textAlign: 'right' }}>Opening</th>
                  <th style={{ textAlign: 'right' }}>Debit</th>
                  <th style={{ textAlign: 'right' }}>Credit</th>
                  <th style={{ textAlign: 'right' }}>Closing</th>
                </tr>
              </thead>
              <tbody>
                {leafTarget.rows.map((r) => (
                  <tr key={r.rowId}>
                    <td>{r.seg1Company}</td>
                    <td><code>{r.seg2Account}</code></td>
                    <td><code>{r.seg3CostCenter}</code></td>
                    <td>{r.seg4Department}</td>
                    <td>{r.seg5Product}</td>
                    <td>{r.seg6Region}</td>
                    <td>{r.seg8Project}</td>
                    <td>{r.seg9ContractId || '—'}</td>
                    <td className="cell-number">{formatAmount(r.openingBalance)}</td>
                    <td className="cell-number">{formatAmount(r.debit)}</td>
                    <td className="cell-number">{formatAmount(r.credit)}</td>
                    <td className="cell-number"><strong>{formatAmount(r.closingBalance)}</strong></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <div className="pagination-bar">
            <span>
              Page <strong>{leafTarget.page}</strong> of{' '}
              <strong>{Math.max(1, leafTarget.totalPages)}</strong> ({leafTarget.totalRows.toLocaleString()}{' '}
              rows)
            </span>
            <div className="row-actions">
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                disabled={leafTarget.page <= 1 || leafTarget.loading}
                onClick={() =>
                  void inspectLeafRows(
                    leafTarget.label,
                    leafTarget.path,
                    leafTarget.page - 1,
                    leafTarget.pageSize
                  )
                }
              >
                &lsaquo; Prev
              </button>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                disabled={leafTarget.page >= leafTarget.totalPages || leafTarget.loading}
                onClick={() =>
                  void inspectLeafRows(
                    leafTarget.label,
                    leafTarget.path,
                    leafTarget.page + 1,
                    leafTarget.pageSize
                  )
                }
              >
                Next &rsaquo;
              </button>
            </div>
          </div>
        </section>
      )}
    </div>
  );
};
