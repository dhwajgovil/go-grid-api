export type ReportType =
  | 'trial_balance_accounting'
  | 'trial_balance_contract'
  | 'trial_balance_wide_100';

export type ProviderType = 'bigquery' | 'maxcompute' | 'mock';
export type FileFormat = 'csv';
export type ReportRunStatus = 'queued' | 'running' | 'completed' | 'failed';
export type ScheduleTriggerType = 'manual' | 'eod_batch' | 'cron';

export interface UserProfile {
  userId: string;
  displayName: string;
  role: string;
  allowedEntities: string[];
  allowedCostCenters: string[];
}

export interface Entity {
  id: string;
  code: string;
  name: string;
  currency: string;
  region: string;
}

export interface ColumnConfig {
  field: string;
  headerName: string;
  type: 'text' | 'currency' | 'number';
  width: number;
  pinned?: 'left' | 'right' | '';
  sortable: boolean;
  filterable: boolean;
  hide?: boolean;
}

export interface ReportFilters {
  entityCode: string;
  fiscalPeriod?: string;
  account?: string;
  costCenter?: string;
  search?: string;
  sortBy?: string;
  sortDir?: 'asc' | 'desc' | '';
}

export interface ScheduleConfig {
  enabled: boolean;
  triggerType: ScheduleTriggerType;
  batchName?: string;
  cronExpr?: string;
  timezone?: string;
}

export interface RetentionPolicy {
  days: number;
  maxRuns: number;
}

export interface HierarchyLevel {
  depth: number;
  key: string;
  label: string;
}

export interface HierarchyDefinition {
  id: string;
  name: string;
  description: string;
  segmentField: string;
  levels: HierarchyLevel[];
}

export interface DrilldownConfig {
  enabled: boolean;
  hierarchies?: string[];
}

export interface DrilldownRequest {
  hierarchies: string[];
  path: string[];
}

export interface Breadcrumb {
  nodeId: string;
  code: string;
  label: string;
  hierarchyId: string;
  levelLabel: string;
  path: string[];
}

export interface DrilldownMeta {
  hierarchies: string[];
  path: string[];
  currentHierarchyId?: string;
  currentLevelLabel: string;
  depth: number;
  isLeafLevel: boolean;
  breadcrumbs: Breadcrumb[];
}

export interface HierarchyNode {
  nodeId: string;
  code: string;
  label: string;
  hierarchyId: string;
  segmentField: string;
  levelName: string;
  depth: number;
  path: string[];
  hasChildren: boolean;
  childCount: number;
  leafRowCount: number;
  currency: string;
  openingBalance: number;
  debit: number;
  credit: number;
  closingBalance: number;
}

export interface ReportConfig {
  id: string;
  name: string;
  description: string;
  ownerUserId: string;
  reportType: ReportType;
  provider: ProviderType;
  filters: ReportFilters;
  columns: ColumnConfig[];
  fileFormat: FileFormat;
  schedule: ScheduleConfig;
  retention: RetentionPolicy;
  drilldown?: DrilldownConfig;
  defaultPageSize: number;
  isSystem: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface ReportRun {
  runId: string;
  reportId: string;
  reportName: string;
  ownerUserId: string;
  provider: ProviderType;
  reportType: ReportType;
  fileFormat: FileFormat;
  triggerSource: string;
  status: ReportRunStatus;
  reportingDate: string;
  fileUri?: string;
  rowCount: number;
  sizeBytes: number;
  startedAt?: string;
  completedAt?: string;
  expiresAt?: string;
  error?: string;
  idempotencyKey?: string;
  filters: ReportFilters;
  createdAt: string;
}

export interface EODBatchResult {
  batchName: string;
  reportingDate: string;
  triggeredRuns: ReportRun[];
  skippedDuplicates: number;
}

export interface TrialBalanceRow {
  rowId: string;
  entityCode: string;
  fiscalPeriod: string;
  currency: string;
  seg1Company: string;
  seg2Account: string;
  seg3CostCenter: string;
  seg4Department: string;
  seg5Product: string;
  seg6Region: string;
  seg7Intercompany: string;
  seg8Project: string;
  seg9ContractId?: string;
  seg10SubContract?: string;
  openingBalance: number;
  debit: number;
  credit: number;
  closingBalance: number;
  extra?: Record<string, string | number>;
}

export interface SortSpec {
  field?: string;
  dir?: 'asc' | 'desc';
}

export interface ReportSummary {
  currency?: string;
  openingBalance: number;
  debit: number;
  credit: number;
  closingBalance: number;
  balanced: boolean;
}

export interface ReportQueryRequest {
  provider?: ProviderType;
  filters?: ReportFilters;
  drilldown?: DrilldownRequest;
  sort?: SortSpec;
  page?: number;
  pageSize?: number;
}

export interface ReportQueryResponse {
  reportId: string;
  reportName: string;
  reportType: ReportType;
  provider: ProviderType;
  mode: 'flat' | 'hierarchy';
  entityCode: string;
  fiscalPeriod: string;
  page: number;
  pageSize: number;
  totalRows: number;
  totalPages: number;
  sort: SortSpec;
  summary: ReportSummary;
  drilldown?: DrilldownMeta;
  nodes?: HierarchyNode[];
  rows: TrialBalanceRow[];
}

export interface ExplorerQueryState {
  reportId: string;
  entity: string;
  period: string;
  provider: ProviderType;
  account: string;
  costCenter: string;
  search: string;
  sortBy: string;
  sortDir: 'asc' | 'desc';
  page: number;
  pageSize: number;
}
