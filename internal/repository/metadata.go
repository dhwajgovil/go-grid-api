package repository

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"example.com/go-grid-api/internal/domain"
)

// MetadataRepository abstracts Postgres reads/writes for user entitlements,
// entities, and ReportConfig definitions.
type MetadataRepository interface {
	ListUsers(ctx context.Context) ([]domain.UserProfile, error)
	GetUserProfile(ctx context.Context, userID string) (domain.UserProfile, error)
	ListEntities(ctx context.Context) ([]domain.Entity, error)
	ListEntitiesForUser(ctx context.Context, user domain.UserProfile) ([]domain.Entity, error)

	ListReportConfigsForUser(ctx context.Context, user domain.UserProfile) ([]domain.ReportConfig, error)
	ListScheduledEODConfigs(ctx context.Context, batchName string, provider domain.ProviderType) ([]domain.ReportConfig, error)
	GetReportConfigByID(ctx context.Context, id string) (domain.ReportConfig, error)
	GetSystemReportConfig(ctx context.Context, reportType domain.ReportType) (domain.ReportConfig, error)
	CreateReportConfig(ctx context.Context, cfg domain.ReportConfig) (domain.ReportConfig, error)
	UpdateReportConfig(ctx context.Context, cfg domain.ReportConfig) (domain.ReportConfig, error)
	DeleteReportConfig(ctx context.Context, id string) error
}

// InMemoryMetadataRepo is a thread-safe in-memory Postgres stand-in.
type InMemoryMetadataRepo struct {
	mu       sync.RWMutex
	users    map[string]domain.UserProfile
	userList []string
	entities []domain.Entity
	configs  map[string]domain.ReportConfig
}

// BuildColumnsForReportType returns the default AG Grid / export columns for a report type.
// For ReportTypeWide100 it builds exactly 100 columns to exercise wide layouts & CSV streaming.
func BuildColumnsForReportType(reportType domain.ReportType) []domain.ColumnConfig {
	baseCols := []domain.ColumnConfig{
		{Field: "seg1Company", HeaderName: "Seg1: Company", Type: "text", Width: 125, Pinned: "left", Sortable: true, Filterable: true},
		{Field: "seg2Account", HeaderName: "Seg2: GL Account", Type: "text", Width: 155, Pinned: "left", Sortable: true, Filterable: true},
		{Field: "seg3CostCenter", HeaderName: "Seg3: Cost Center", Type: "text", Width: 140, Sortable: true, Filterable: true},
		{Field: "seg4Department", HeaderName: "Seg4: Department", Type: "text", Width: 140, Sortable: true, Filterable: true},
		{Field: "seg5Product", HeaderName: "Seg5: Product", Type: "text", Width: 130, Sortable: true, Filterable: true},
		{Field: "seg6Region", HeaderName: "Seg6: Region", Type: "text", Width: 115, Sortable: true, Filterable: true},
		{Field: "seg7Intercompany", HeaderName: "Seg7: Interco", Type: "text", Width: 125, Sortable: true, Filterable: true},
		{Field: "seg8Project", HeaderName: "Seg8: Project", Type: "text", Width: 130, Sortable: true, Filterable: true},
	}

	contractExtraCols := []domain.ColumnConfig{
		{Field: "seg9ContractId", HeaderName: "Seg9: Contract ID", Type: "text", Width: 165, Sortable: true, Filterable: true},
		{Field: "seg10SubContract", HeaderName: "Seg10: Sub-Contract", Type: "text", Width: 155, Sortable: true, Filterable: true},
	}

	amountCols := []domain.ColumnConfig{
		{Field: "currency", HeaderName: "CCY", Type: "text", Width: 80, Sortable: false, Filterable: false},
		{Field: "openingBalance", HeaderName: "Opening Balance", Type: "currency", Width: 150, Sortable: true, Filterable: false},
		{Field: "debit", HeaderName: "Period Debit", Type: "currency", Width: 140, Sortable: true, Filterable: false},
		{Field: "credit", HeaderName: "Period Credit", Type: "currency", Width: 140, Sortable: true, Filterable: false},
		{Field: "closingBalance", HeaderName: "Closing Balance", Type: "currency", Width: 150, Pinned: "right", Sortable: true, Filterable: false},
	}

	switch reportType {
	case domain.ReportTypeContract:
		cols := make([]domain.ColumnConfig, 0, len(baseCols)+len(contractExtraCols)+len(amountCols))
		cols = append(cols, baseCols...)
		cols = append(cols, contractExtraCols...)
		cols = append(cols, amountCols...)
		return cols

	case domain.ReportTypeWide100:
		// 8 base + 2 contract + 5 amounts = 15 core columns; add 85 regulatory/analytics columns = 100 columns total
		cols := make([]domain.ColumnConfig, 0, 100)
		cols = append(cols, baseCols...)
		cols = append(cols, contractExtraCols...)
		cols = append(cols, amountCols...)
		for i := 1; i <= 85; i++ {
			colType := "text"
			width := 130
			if i%3 == 0 {
				colType = "currency"
				width = 140
			}
			cols = append(cols, domain.ColumnConfig{
				Field:      fmt.Sprintf("attr_%02d", i),
				HeaderName: fmt.Sprintf("Attr %02d (%s)", i, wideAttrCategory(i)),
				Type:       colType,
				Width:      width,
				Sortable:   false,
				Filterable: false,
			})
		}
		return cols

	default:
		cols := make([]domain.ColumnConfig, 0, len(baseCols)+len(amountCols))
		cols = append(cols, baseCols...)
		cols = append(cols, amountCols...)
		return cols
	}
}

func wideAttrCategory(i int) string {
	cats := []string{"IFRS", "GAAP", "Basel", "Tax", "FX", "Risk", "Legal", "Ledger"}
	return cats[(i-1)%len(cats)]
}

func NewInMemoryMetadataRepo() *InMemoryMetadataRepo {
	now := time.Now().UTC()

	users := []domain.UserProfile{
		{
			UserID:             "alice@finance.com",
			DisplayName:        "Alice Chen (Global Controller)",
			Role:               "admin",
			AllowedEntities:    []string{"*"},
			AllowedCostCenters: []string{"*"},
		},
		{
			UserID:             "bob@finance.com",
			DisplayName:        "Bob Patel (US Ops Analyst)",
			Role:               "analyst",
			AllowedEntities:    []string{"US01"},
			AllowedCostCenters: []string{"CC100", "CC110", "CC200"},
		},
		{
			UserID:             "carol@finance.com",
			DisplayName:        "Carol Mueller (EMEA Treasury)",
			Role:               "manager",
			AllowedEntities:    []string{"UK01", "DE01"},
			AllowedCostCenters: []string{"CC300", "CC410", "CC500"},
		},
	}

	userMap := make(map[string]domain.UserProfile, len(users))
	userOrder := make([]string, 0, len(users))
	for _, u := range users {
		userMap[u.UserID] = u
		userOrder = append(userOrder, u.UserID)
	}

	entities := []domain.Entity{
		{ID: "ent-us01", Code: "US01", Name: "North America Holdings Inc.", Currency: "USD", Region: "AMER"},
		{ID: "ent-uk01", Code: "UK01", Name: "United Kingdom Financial Services Ltd.", Currency: "GBP", Region: "EMEA"},
		{ID: "ent-de01", Code: "DE01", Name: "Deutschland Operations GmbH", Currency: "EUR", Region: "EMEA"},
		{ID: "ent-sg01", Code: "SG01", Name: "APAC Treasury Pte. Ltd.", Currency: "SGD", Region: "APAC"},
	}

	acctCols := BuildColumnsForReportType(domain.ReportTypeAccounting)
	contractCols := BuildColumnsForReportType(domain.ReportTypeContract)
	wideCols := BuildColumnsForReportType(domain.ReportTypeWide100)

	configs := map[string]domain.ReportConfig{
		// System base templates
		"rpt-tb-accounting": {
			ID:              "rpt-tb-accounting",
			Name:            "Trial Balance — Accounting Level (8 Segments)",
			Description:     "Entity-level GL trial balance across 8 Chart of Accounts segments (millions of rows).",
			OwnerUserID:     "*",
			ReportType:      domain.ReportTypeAccounting,
			Provider:        domain.ProviderBigQuery,
			Filters:         domain.ReportFilters{EntityCode: "US01", FiscalPeriod: "2026-12"},
			Columns:         acctCols,
			FileFormat:      domain.FormatCSV,
			Schedule:        domain.ScheduleConfig{Enabled: false, TriggerType: domain.TriggerManual},
			Retention:       domain.RetentionPolicy{Days: 30, MaxRuns: 10},
			DefaultPageSize: 100,
			IsSystem:        true,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		"rpt-tb-contract": {
			ID:              "rpt-tb-contract",
			Name:            "Trial Balance — Contract Level (8+2 Segments)",
			Description:     "Granular contract trial balance across 8 CoA segments + Contract ID & Sub-Contract (billions of rows).",
			OwnerUserID:     "*",
			ReportType:      domain.ReportTypeContract,
			Provider:        domain.ProviderBigQuery,
			Filters:         domain.ReportFilters{EntityCode: "US01", FiscalPeriod: "2026-12"},
			Columns:         contractCols,
			FileFormat:      domain.FormatCSV,
			Schedule:        domain.ScheduleConfig{Enabled: false, TriggerType: domain.TriggerManual},
			Retention:       domain.RetentionPolicy{Days: 30, MaxRuns: 10},
			DefaultPageSize: 100,
			IsSystem:        true,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		"rpt-tb-wide-100": {
			ID:              "rpt-tb-wide-100",
			Name:            "Trial Balance — Wide Regulatory Pack (100 Columns)",
			Description:     "Wide 100-column regulatory & risk trial balance pack backed by Alibaba MaxCompute / BigQuery.",
			OwnerUserID:     "*",
			ReportType:      domain.ReportTypeWide100,
			Provider:        domain.ProviderMaxCompute,
			Filters:         domain.ReportFilters{EntityCode: "US01", FiscalPeriod: "2026-12"},
			Columns:         wideCols,
			FileFormat:      domain.FormatCSV,
			Schedule:        domain.ScheduleConfig{Enabled: false, TriggerType: domain.TriggerManual},
			Retention:       domain.RetentionPolicy{Days: 14, MaxRuns: 5},
			DefaultPageSize: 50,
			IsSystem:        true,
			CreatedAt:       now,
			UpdatedAt:       now,
		},

		// Pre-seeded user scheduled EOD reports (Journey 3 ready out of the box)
		"rpt-sched-alice-global": {
			ID:              "rpt-sched-alice-global",
			Name:            "Global EOD Accounting TB (US01)",
			Description:     "Runs automatically after Airflow EOD batch for Global Controller sign-off.",
			OwnerUserID:     "alice@finance.com",
			ReportType:      domain.ReportTypeAccounting,
			Provider:        domain.ProviderBigQuery,
			Filters:         domain.ReportFilters{EntityCode: "US01", FiscalPeriod: "2026-12"},
			Columns:         acctCols,
			FileFormat:      domain.FormatCSV,
			Schedule:        domain.ScheduleConfig{Enabled: true, TriggerType: domain.TriggerEODBatch, BatchName: "global_eod_tb", Timezone: "UTC"},
			Retention:       domain.RetentionPolicy{Days: 30, MaxRuns: 15},
			DefaultPageSize: 100,
			IsSystem:        false,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		"rpt-sched-bob-us01": {
			ID:              "rpt-sched-bob-us01",
			Name:            "Bob's US01 Daily Cash & AR Pack",
			Description:     "Post-EOD export scoped automatically to Bob's allowed cost centers (CC100, CC110, CC200).",
			OwnerUserID:     "bob@finance.com",
			ReportType:      domain.ReportTypeAccounting,
			Provider:        domain.ProviderBigQuery,
			Filters:         domain.ReportFilters{EntityCode: "US01", FiscalPeriod: "2026-12", Account: "1"},
			Columns:         acctCols,
			FileFormat:      domain.FormatCSV,
			Schedule:        domain.ScheduleConfig{Enabled: true, TriggerType: domain.TriggerEODBatch, BatchName: "global_eod_tb", Timezone: "America/New_York"},
			Retention:       domain.RetentionPolicy{Days: 14, MaxRuns: 10},
			DefaultPageSize: 100,
			IsSystem:        false,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		"rpt-sched-carol-emea": {
			ID:              "rpt-sched-carol-emea",
			Name:            "EMEA Treasury 100-Col Regulatory Pack (UK01)",
			Description:     "Post-EOD 100-column MaxCompute export restricted to Carol's EMEA cost centers (CC300, CC410, CC500).",
			OwnerUserID:     "carol@finance.com",
			ReportType:      domain.ReportTypeWide100,
			Provider:        domain.ProviderMaxCompute,
			Filters:         domain.ReportFilters{EntityCode: "UK01", FiscalPeriod: "2026-12"},
			Columns:         wideCols,
			FileFormat:      domain.FormatCSV,
			Schedule:        domain.ScheduleConfig{Enabled: true, TriggerType: domain.TriggerEODBatch, BatchName: "global_eod_tb", Timezone: "Europe/London"},
			Retention:       domain.RetentionPolicy{Days: 7, MaxRuns: 5},
			DefaultPageSize: 50,
			IsSystem:        false,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
	}

	return &InMemoryMetadataRepo{
		users:    userMap,
		userList: userOrder,
		entities: entities,
		configs:  configs,
	}
}

func (r *InMemoryMetadataRepo) ListUsers(_ context.Context) ([]domain.UserProfile, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.UserProfile, 0, len(r.userList))
	for _, id := range r.userList {
		out = append(out, r.users[id])
	}
	return out, nil
}

func (r *InMemoryMetadataRepo) GetUserProfile(_ context.Context, userID string) (domain.UserProfile, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	u, ok := r.users[userID]
	if !ok {
		return domain.UserProfile{}, fmt.Errorf("unknown user %q", userID)
	}
	return u, nil
}

func (r *InMemoryMetadataRepo) ListEntities(_ context.Context) ([]domain.Entity, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.Entity, len(r.entities))
	copy(out, r.entities)
	return out, nil
}

func (r *InMemoryMetadataRepo) ListEntitiesForUser(_ context.Context, user domain.UserProfile) ([]domain.Entity, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.Entity, 0, len(r.entities))
	for _, e := range r.entities {
		if user.CanAccessEntity(e.Code) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (r *InMemoryMetadataRepo) ListReportConfigsForUser(_ context.Context, user domain.UserProfile) ([]domain.ReportConfig, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.ReportConfig, 0, len(r.configs))
	for _, cfg := range r.configs {
		if cfg.IsSystem || cfg.OwnerUserID == user.UserID || user.Role == "admin" {
			out = append(out, cloneConfig(cfg))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsSystem != out[j].IsSystem {
			return out[i].IsSystem
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (r *InMemoryMetadataRepo) ListScheduledEODConfigs(_ context.Context, batchName string, provider domain.ProviderType) ([]domain.ReportConfig, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.ReportConfig, 0)
	for _, cfg := range r.configs {
		if !cfg.Schedule.Enabled || cfg.Schedule.TriggerType != domain.TriggerEODBatch {
			continue
		}
		if batchName != "" && cfg.Schedule.BatchName != "" && cfg.Schedule.BatchName != batchName {
			continue
		}
		if provider != "" && cfg.Provider != provider {
			continue
		}
		out = append(out, cloneConfig(cfg))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *InMemoryMetadataRepo) GetReportConfigByID(_ context.Context, id string) (domain.ReportConfig, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cfg, ok := r.configs[id]
	if !ok {
		return domain.ReportConfig{}, fmt.Errorf("report config %q not found", id)
	}
	return cloneConfig(cfg), nil
}

func (r *InMemoryMetadataRepo) GetSystemReportConfig(_ context.Context, reportType domain.ReportType) (domain.ReportConfig, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, cfg := range r.configs {
		if cfg.IsSystem && cfg.ReportType == reportType {
			return cloneConfig(cfg), nil
		}
	}
	return domain.ReportConfig{}, fmt.Errorf("unknown report type %q", reportType)
}

func (r *InMemoryMetadataRepo) CreateReportConfig(_ context.Context, cfg domain.ReportConfig) (domain.ReportConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.configs[cfg.ID]; exists {
		return domain.ReportConfig{}, fmt.Errorf("report config %q already exists", cfg.ID)
	}
	now := time.Now().UTC()
	cfg.CreatedAt = now
	cfg.UpdatedAt = now
	r.configs[cfg.ID] = cloneConfig(cfg)
	return cloneConfig(cfg), nil
}

func (r *InMemoryMetadataRepo) UpdateReportConfig(_ context.Context, cfg domain.ReportConfig) (domain.ReportConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, exists := r.configs[cfg.ID]
	if !exists {
		return domain.ReportConfig{}, fmt.Errorf("report config %q not found", cfg.ID)
	}
	cfg.CreatedAt = existing.CreatedAt
	cfg.UpdatedAt = time.Now().UTC()
	r.configs[cfg.ID] = cloneConfig(cfg)
	return cloneConfig(cfg), nil
}

func (r *InMemoryMetadataRepo) DeleteReportConfig(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cfg, exists := r.configs[id]
	if !exists {
		return fmt.Errorf("report config %q not found", id)
	}
	if cfg.IsSystem {
		return fmt.Errorf("cannot delete system report template %q", id)
	}
	delete(r.configs, id)
	return nil
}

func cloneConfig(cfg domain.ReportConfig) domain.ReportConfig {
	cols := make([]domain.ColumnConfig, len(cfg.Columns))
	copy(cols, cfg.Columns)
	cfg.Columns = cols
	return cfg
}
