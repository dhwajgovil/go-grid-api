import type {
  ColumnConfig,
  DrilldownRequest,
  Entity,
  EODBatchResult,
  HierarchyDefinition,
  ProviderType,
  ReportConfig,
  ReportFilters,
  ReportQueryRequest,
  ReportQueryResponse,
  ReportRun,
  SortSpec,
  UserProfile,
} from './types';

const API_BASE = import.meta.env.VITE_API_BASE_URL ?? '';

async function requestJson<T>(
  path: string,
  userId?: string,
  init?: RequestInit
): Promise<T> {
  const headers = new Headers(init?.headers);
  if (userId) headers.set('X-User-Id', userId);
  if (init?.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const res = await fetch(`${API_BASE}${path}`, { ...init, headers });
  if (!res.ok) {
    let msg = `Request failed (${res.status})`;
    try {
      const body = (await res.json()) as { error?: string };
      if (body.error) msg = body.error;
    } catch {
      const text = await res.text();
      if (text) msg = text;
    }
    throw new Error(msg);
  }
  if (res.status === 204) return undefined as T;
  return res.json() as Promise<T>;
}

export async function fetchUsers(): Promise<UserProfile[]> {
  const data = await requestJson<{ users: UserProfile[] }>('/api/v1/users');
  return data.users;
}

export async function fetchHierarchies(): Promise<HierarchyDefinition[]> {
  const data = await requestJson<{ hierarchies: HierarchyDefinition[] }>('/api/v1/hierarchies');
  return data.hierarchies;
}

export async function fetchEntities(
  userId: string
): Promise<{ user: UserProfile; entities: Entity[]; periods: string[] }> {
  return requestJson('/api/v1/entities', userId);
}

export async function fetchReportConfigs(userId: string): Promise<ReportConfig[]> {
  const data = await requestJson<{ reports: ReportConfig[] }>('/api/v1/reports', userId);
  return data.reports;
}

export async function createReportConfig(
  userId: string,
  cfg: Partial<ReportConfig>
): Promise<ReportConfig> {
  return requestJson<ReportConfig>('/api/v1/reports', userId, {
    method: 'POST',
    body: JSON.stringify(cfg),
  });
}

export async function updateReportConfig(
  userId: string,
  reportId: string,
  cfg: ReportConfig
): Promise<ReportConfig> {
  return requestJson<ReportConfig>(`/api/v1/reports/${encodeURIComponent(reportId)}`, userId, {
    method: 'PUT',
    body: JSON.stringify(cfg),
  });
}

export async function deleteReportConfig(userId: string, reportId: string): Promise<void> {
  return requestJson<void>(`/api/v1/reports/${encodeURIComponent(reportId)}`, userId, {
    method: 'DELETE',
  });
}

// Journey 1: Unified Online Report Preview / Analysis
export async function queryReport(
  userId: string,
  reportId: string,
  req: ReportQueryRequest,
  signal?: AbortSignal
): Promise<ReportQueryResponse> {
  return requestJson<ReportQueryResponse>(
    `/api/v1/reports/${encodeURIComponent(reportId)}/query`,
    userId,
    {
      method: 'POST',
      body: JSON.stringify(req),
      signal,
    }
  );
}

export interface CreateReportRunPayload {
  reportName?: string;
  provider?: ProviderType;
  reportingDate?: string;
  fileFormat?: 'csv';
  filters?: ReportFilters;
  drilldown?: DrilldownRequest;
  sort?: SortSpec;
  columns?: ColumnConfig[];
  retentionDays?: number;
  triggerSource?: string;
}

// Journey 2 (and manual Journey 3): Unified Offline S3 CSV Export on the same Report resource
export async function createReportRun(
  userId: string,
  reportId: string,
  payload: CreateReportRunPayload
): Promise<ReportRun> {
  return requestJson<ReportRun>(
    `/api/v1/reports/${encodeURIComponent(reportId)}/runs`,
    userId,
    {
      method: 'POST',
      body: JSON.stringify(payload),
    }
  );
}

export async function fetchReportRuns(userId: string): Promise<ReportRun[]> {
  const data = await requestJson<{ runs: ReportRun[] }>('/api/v1/report-runs', userId);
  return data.runs;
}

export function getRunDownloadUrl(userId: string, runId: string): string {
  return `${API_BASE}/api/v1/report-runs/${encodeURIComponent(runId)}/download?userId=${encodeURIComponent(userId)}`;
}

export async function triggerEODBatch(payload: {
  reportingDate: string;
  batchName: string;
  provider?: ProviderType | '';
  idempotencyKey?: string;
}): Promise<EODBatchResult> {
  return requestJson<EODBatchResult>('/api/v1/batches/eod-complete', undefined, {
    method: 'POST',
    body: JSON.stringify({
      reportingDate: payload.reportingDate,
      batchName: payload.batchName,
      provider: payload.provider || undefined,
      idempotencyKey: payload.idempotencyKey || undefined,
    }),
  });
}

export async function triggerRetentionCleanup(): Promise<{ purgedRuns: number; purgedIds: string[] }> {
  return requestJson('/api/v1/maintenance/retention', undefined, { method: 'POST' });
}
