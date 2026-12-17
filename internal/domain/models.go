package domain

import "time"

// ReportType identifies the logical report template and column layout family.
type ReportType string

const (
	ReportTypeAccounting ReportType = "trial_balance_accounting" // 8 CoA segments (millions of rows)
	ReportTypeContract   ReportType = "trial_balance_contract"   // 8+2 segments (billions of rows)
	ReportTypeWide100    ReportType = "trial_balance_wide_100"   // up to 100 columns wide report
)

// ProviderType identifies the analytical warehouse backend.
type ProviderType string

const (
	ProviderBigQuery   ProviderType = "bigquery"   // Google Cloud BigQuery
	ProviderMaxCompute ProviderType = "maxcompute" // Alibaba Cloud MaxCompute
	ProviderMock       ProviderType = "mock"       // Local deterministic simulator
)

// FileFormat defines export output format (prototype supports CSV only).
type FileFormat string

const (
	FormatCSV FileFormat = "csv"
)

// ReportRunStatus defines the async execution lifecycle of a ReportRun.
type ReportRunStatus string

const (
	RunStatusQueued    ReportRunStatus = "queued"
	RunStatusRunning   ReportRunStatus = "running"
	RunStatusCompleted ReportRunStatus = "completed"
	RunStatusFailed    ReportRunStatus = "failed"
)

// ScheduleTriggerType defines how a scheduled report is triggered.
type ScheduleTriggerType string

const (
	TriggerManual   ScheduleTriggerType = "manual"
	TriggerEODBatch ScheduleTriggerType = "eod_batch" // triggered by Airflow / Cloud Composer after EOD batch
	TriggerCron     ScheduleTriggerType = "cron"
)

// UserProfile defines a logged-in user's identity and row-level data entitlements.
// In production this comes from SSO/OIDC claims + Postgres RBAC tables.
type UserProfile struct {
	UserID              string   `json:"userId"`
	DisplayName         string   `json:"displayName"`
	Role                string   `json:"role"` // e.g. "admin", "analyst", "manager"
	AllowedEntities     []string `json:"allowedEntities"`
	AllowedCostCenters  []string `json:"allowedCostCenters"` // ["*"] means unrestricted
}

// CanAccessEntity returns true if the user has access to entityCode.
func (u UserProfile) CanAccessEntity(entityCode string) bool {
	for _, e := range u.AllowedEntities {
		if e == "*" || e == entityCode {
			return true
		}
	}
	return false
}

// HasAllCostCenters returns true if the user is unrestricted on cost centers.
func (u UserProfile) HasAllCostCenters() bool {
	for _, cc := range u.AllowedCostCenters {
		if cc == "*" {
			return true
		}
	}
	return false
}

// CanAccessCostCenter returns true if the user may view rows for costCenter.
func (u UserProfile) CanAccessCostCenter(costCenter string) bool {
	for _, cc := range u.AllowedCostCenters {
		if cc == "*" || cc == costCenter {
			return true
		}
	}
	return false
}

// Entity represents a legal accounting entity (stored in Postgres metadata DB).
type Entity struct {
	ID       string `json:"id"`
	Code     string `json:"code"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
	Region   string `json:"region"`
}

// ColumnConfig drives AG Grid column definitions & export column projection.
type ColumnConfig struct {
	Field      string `json:"field"`
	HeaderName string `json:"headerName"`
	Type       string `json:"type"` // "text" | "currency" | "number"
	Width      int    `json:"width"`
	Pinned     string `json:"pinned,omitempty"` // "left" | "right" | ""
	Sortable   bool   `json:"sortable"`
	Filterable bool   `json:"filterable"`
	Hide       bool   `json:"hide,omitempty"`
}

// ReportFilters captures saved filter criteria stored on a ReportConfig.
type ReportFilters struct {
	EntityCode   string `json:"entityCode"`
	FiscalPeriod string `json:"fiscalPeriod,omitempty"`
	Account      string `json:"account,omitempty"`
	CostCenter   string `json:"costCenter,omitempty"`
	Search       string `json:"search,omitempty"`
	SortBy       string `json:"sortBy,omitempty"`
	SortDir      string `json:"sortDir,omitempty"`
}

// ScheduleConfig defines when Airflow/Cloud Composer or the scheduler runs a report.
type ScheduleConfig struct {
	Enabled     bool                `json:"enabled"`
	TriggerType ScheduleTriggerType `json:"triggerType"` // "eod_batch" | "cron" | "manual"
	BatchName   string              `json:"batchName,omitempty"`
	CronExpr    string              `json:"cronExpr,omitempty"`
	Timezone    string              `json:"timezone,omitempty"`
}

// RetentionPolicy governs how long exported files and run artifacts are retained.
type RetentionPolicy struct {
	Days    int `json:"days"`    // delete files older than N days
	MaxRuns int `json:"maxRuns"` // keep at most N completed runs per report
}

// ReportConfig represents a saved report definition in Postgres.
// Matches the recommended design:
//   report_type, provider, filters, columns, file_format, schedule, retention
type ReportConfig struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	OwnerUserID     string          `json:"ownerUserId"` // "*" for shared system template
	ReportType      ReportType      `json:"reportType"`
	Provider        ProviderType    `json:"provider"`
	Filters         ReportFilters   `json:"filters"`
	Columns         []ColumnConfig  `json:"columns"`
	FileFormat      FileFormat       `json:"fileFormat"`
	Schedule        ScheduleConfig   `json:"schedule"`
	Retention       RetentionPolicy  `json:"retention"`
	Drilldown       *DrilldownConfig `json:"drilldown,omitempty"`
	DefaultPageSize int              `json:"defaultPageSize"`
	IsSystem        bool            `json:"isSystem"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
}

// ReportRun represents a single execution (on-demand or scheduled post-EOD)
// of a report export into S3-compatible object storage.
type ReportRun struct {
	RunID          string          `json:"runId"`
	ReportID       string          `json:"reportId"`
	ReportName     string          `json:"reportName"`
	OwnerUserID    string          `json:"ownerUserId"`
	Provider       ProviderType    `json:"provider"`
	ReportType     ReportType      `json:"reportType"`
	FileFormat     FileFormat      `json:"fileFormat"`
	TriggerSource  string          `json:"triggerSource"` // "user_request" | "airflow_eod" | "manual_schedule"
	Status         ReportRunStatus `json:"status"`        // queued | running | completed | failed
	ReportingDate  string          `json:"reportingDate"` // YYYY-MM-DD
	FileURI        string          `json:"fileUri,omitempty"`
	RowCount       int64           `json:"rowCount"`
	SizeBytes      int64           `json:"sizeBytes"`
	StartedAt      *time.Time      `json:"startedAt,omitempty"`
	CompletedAt    *time.Time      `json:"completedAt,omitempty"`
	ExpiresAt      *time.Time      `json:"expiresAt,omitempty"`
	Error          string          `json:"error,omitempty"`
	IdempotencyKey string          `json:"idempotencyKey,omitempty"`
	Filters        ReportFilters     `json:"filters"`
	Drilldown      *DrilldownRequest `json:"drilldown,omitempty"`
	Columns        []ColumnConfig    `json:"-"` // internal snapshot of columns used for export
	CreatedAt      time.Time       `json:"createdAt"`
}

// TrialBalanceRow is one row returned from BigQuery / MaxCompute / Mock.
// Extra holds optional dynamic attributes for wide reports (up to 100 columns).
type TrialBalanceRow struct {
	RowID        string `json:"rowId"`
	EntityCode   string `json:"entityCode"`
	FiscalPeriod string `json:"fiscalPeriod"`
	Currency     string `json:"currency"`

	// 8 Accounting Chart of Accounts segments
	Seg1Company      string `json:"seg1Company"`
	Seg2Account      string `json:"seg2Account"`
	Seg3CostCenter   string `json:"seg3CostCenter"`
	Seg4Department   string `json:"seg4Department"`
	Seg5Product      string `json:"seg5Product"`
	Seg6Region       string `json:"seg6Region"`
	Seg7Intercompany string `json:"seg7Intercompany"`
	Seg8Project      string `json:"seg8Project"`

	// +2 Contract-level segments (populated for contract & wide reports)
	Seg9ContractID   string `json:"seg9ContractId,omitempty"`
	Seg10SubContract string `json:"seg10SubContract,omitempty"`

	// Monetary columns
	OpeningBalance float64 `json:"openingBalance"`
	Debit          float64 `json:"debit"`
	Credit         float64 `json:"credit"`
	ClosingBalance float64 `json:"closingBalance"`

	// Dynamic attributes for wide reports (up to 100 columns total)
	Extra map[string]any `json:"extra,omitempty"`
}

// TrialBalanceQuery captures all filter, sort, pagination, and server-enforced
// row-level security predicates.
type TrialBalanceQuery struct {
	EntityCode   string
	FiscalPeriod string
	ReportType   ReportType
	Provider     ProviderType
	Account      string
	CostCenter   string
	Search       string
	SortBy       string
	SortDir      string // "asc" | "desc"
	Page         int
	PageSize     int

	// Server-enforced row-level entitlements (derived from UserProfile, NEVER from client params)
	AllowedEntities    []string
	AllowedCostCenters []string

	// Optional hierarchical pivot drill-down (nil => flat paginated rows)
	Drilldown *DrilldownRequest
}

// SortSpec defines a column sort directive shared across online preview and offline export.
type SortSpec struct {
	Field string `json:"field,omitempty"`
	Dir   string `json:"dir,omitempty"` // "asc" | "desc"
}

// ReportQueryRequest is the unified request body for Journey 1:
// POST /api/v1/reports/{reportId}/query
// Any omitted fields inherit defaults from the underlying ReportConfig template.
type ReportQueryRequest struct {
	Provider  ProviderType      `json:"provider,omitempty"`
	Filters   *ReportFilters    `json:"filters,omitempty"`
	Drilldown *DrilldownRequest `json:"drilldown,omitempty"`
	Sort      SortSpec          `json:"sort,omitempty"`
	Page      int               `json:"page,omitempty"`
	PageSize  int               `json:"pageSize,omitempty"`
}

// ReportSummary holds report-type-specific aggregate metrics (e.g. Trial Balance
// Opening/Debit/Credit/Closing + Balanced check) in a generic envelope so other
// report templates (P&L, Journal Detail, etc.) can supply their own metrics.
type ReportSummary struct {
	Currency       string  `json:"currency,omitempty"`
	OpeningBalance float64 `json:"openingBalance"`
	Debit          float64 `json:"debit"`
	Credit         float64 `json:"credit"`
	ClosingBalance float64 `json:"closingBalance"`
	Balanced       bool    `json:"balanced"`
}

// ReportQueryResponse is the paginated JSON response for POST /api/v1/reports/{reportId}/query.
type ReportQueryResponse struct {
	ReportID     string            `json:"reportId"`
	ReportName   string            `json:"reportName"`
	ReportType   ReportType        `json:"reportType"`
	Provider     ProviderType      `json:"provider"`
	Mode         string            `json:"mode"` // "flat" | "hierarchy"
	EntityCode   string            `json:"entityCode"`
	FiscalPeriod string            `json:"fiscalPeriod"`
	Page         int               `json:"page"`
	PageSize     int               `json:"pageSize"`
	TotalRows    int               `json:"totalRows"`
	TotalPages   int               `json:"totalPages"`
	Sort         SortSpec          `json:"sort"`
	Summary      ReportSummary     `json:"summary"`
	Drilldown    *DrilldownMeta    `json:"drilldown,omitempty"`
	Nodes        []HierarchyNode   `json:"nodes,omitempty"`
	Rows         []TrialBalanceRow `json:"rows"`
}
