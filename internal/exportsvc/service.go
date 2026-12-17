package exportsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"example.com/go-grid-api/internal/domain"
	"example.com/go-grid-api/internal/repository"
	"example.com/go-grid-api/internal/storage"
)

var (
	ErrForbidden = errors.New("forbidden")
	ErrNotReady  = errors.New("report run file not ready")
)

// OnDemandExportRequest represents Journey 2:
// POST /api/v1/reports/{reportId}/runs
// Uses the same filter/column/sort overrides as online preview (POST /query).
// When Filters is omitted (nil), the saved ReportConfig's filters are used verbatim.
type OnDemandExportRequest struct {
	ReportID      string                `json:"reportId,omitempty"`
	ReportName    string                `json:"reportName,omitempty"`
	Provider      domain.ProviderType   `json:"provider,omitempty"`
	ReportingDate string                `json:"reportingDate,omitempty"`
	FileFormat    domain.FileFormat     `json:"fileFormat,omitempty"`
	Filters       *domain.ReportFilters    `json:"filters,omitempty"`
	Drilldown     *domain.DrilldownRequest `json:"drilldown,omitempty"`
	Sort          domain.SortSpec          `json:"sort,omitempty"`
	Columns       []domain.ColumnConfig `json:"columns,omitempty"`
	RetentionDays int                   `json:"retentionDays,omitempty"`
	TriggerSource string                `json:"triggerSource,omitempty"`
}

// EODBatchRequest represents Journey 3: Airflow / Cloud Composer notifying Go
// that an End-of-Day batch completed for reportingDate.
type EODBatchRequest struct {
	ReportingDate  string              `json:"reportingDate"`
	BatchName      string              `json:"batchName"`
	Provider       domain.ProviderType `json:"provider,omitempty"`
	IdempotencyKey string              `json:"idempotencyKey,omitempty"`
}

// EODBatchResult summarizes what the EOD trigger enqueued.
type EODBatchResult struct {
	BatchName         string             `json:"batchName"`
	ReportingDate     string             `json:"reportingDate"`
	TriggeredRuns     []domain.ReportRun `json:"triggeredRuns"`
	SkippedDuplicates int                `json:"skippedDuplicates"`
}

// RetentionResult summarizes expired artifacts purged by the retention sweeper.
type RetentionResult struct {
	PurgedRuns int      `json:"purgedRuns"`
	PurgedIDs  []string `json:"purgedIds"`
}

// Service orchestrates async export workers, EOD scheduled runs, and retention cleanup.
type Service struct {
	metaRepo  repository.MetadataRepository
	providers *repository.ProviderRegistry
	runs      RunRepository
	store     storage.ObjectStore

	queue   chan string
	workers int
	wg      sync.WaitGroup
	cancel  context.CancelFunc
}

func NewService(
	metaRepo repository.MetadataRepository,
	providers *repository.ProviderRegistry,
	runs RunRepository,
	store storage.ObjectStore,
	workers int,
) *Service {
	if workers < 1 {
		workers = 4
	}
	return &Service{
		metaRepo:  metaRepo,
		providers: providers,
		runs:      runs,
		store:     store,
		queue:     make(chan string, 256),
		workers:   workers,
	}
}

// Start launches the background export worker pool and retention cleanup ticker.
func (s *Service) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel

	for i := 0; i < s.workers; i++ {
		s.wg.Add(1)
		go func(workerID int) {
			defer s.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case runID := <-s.queue:
					s.executeRun(ctx, workerID, runID)
				}
			}
		}(i + 1)
	}

	// Periodic retention sweeper (every 5 minutes in prototype)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if res, err := s.RunRetentionCleanup(ctx); err == nil && res.PurgedRuns > 0 {
					log.Printf("[retention] purged %d expired report runs", res.PurgedRuns)
				}
			}
		}
	}()
}

// Stop gracefully drains workers on shutdown.
func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

// EnqueueUserExport handles Journey 2: POST /api/v1/reports/{reportId}/runs.
func (s *Service) EnqueueUserExport(ctx context.Context, user domain.UserProfile, req OnDemandExportRequest) (domain.ReportRun, error) {
	if req.FileFormat != "" && req.FileFormat != domain.FormatCSV {
		return domain.ReportRun{}, fmt.Errorf("prototype supports csv export only (got %q)", req.FileFormat)
	}
	if req.ReportID == "" {
		return domain.ReportRun{}, fmt.Errorf("reportId is required")
	}

	baseCfg, err := s.metaRepo.GetReportConfigByID(ctx, req.ReportID)
	if err != nil {
		return domain.ReportRun{}, err
	}
	if !baseCfg.IsSystem && baseCfg.OwnerUserID != user.UserID && user.Role != "admin" {
		return domain.ReportRun{}, fmt.Errorf("%w: cannot run report config owned by another user", ErrForbidden)
	}

	// Merge request filter overrides on top of baseCfg defaults
	filters := baseCfg.Filters
	if req.Filters != nil {
		filters = *req.Filters
		if filters.EntityCode == "" {
			filters.EntityCode = baseCfg.Filters.EntityCode
		}
		if filters.FiscalPeriod == "" {
			filters.FiscalPeriod = baseCfg.Filters.FiscalPeriod
		}
	}
	if filters.FiscalPeriod == "" {
		filters.FiscalPeriod = "2026-12"
	}
	if req.Sort.Field != "" {
		filters.SortBy = req.Sort.Field
		filters.SortDir = req.Sort.Dir
	}

	// Enforce entity entitlement immediately before queuing
	if !user.CanAccessEntity(filters.EntityCode) {
		return domain.ReportRun{}, fmt.Errorf("%w: user %q does not have access to entity %q", ErrForbidden, user.UserID, filters.EntityCode)
	}

	provider := req.Provider
	if provider == "" {
		provider = baseCfg.Provider
	}
	cols := req.Columns
	if len(cols) == 0 {
		cols = baseCfg.Columns
	}
	reportingDate := req.ReportingDate
	if reportingDate == "" {
		reportingDate = time.Now().UTC().Format("2006-01-02")
	}
	retentionDays := req.RetentionDays
	if retentionDays <= 0 {
		retentionDays = baseCfg.Retention.Days
		if retentionDays <= 0 {
			retentionDays = 30
		}
	}
	reportName := req.ReportName
	if reportName == "" {
		reportName = baseCfg.Name
	}
	triggerSource := req.TriggerSource
	if triggerSource == "" {
		triggerSource = "user_request"
	}

	now := time.Now().UTC()
	exp := now.Add(time.Duration(retentionDays) * 24 * time.Hour)

	run := domain.ReportRun{
		RunID:         newID("run"),
		ReportID:      baseCfg.ID,
		ReportName:    reportName,
		OwnerUserID:   user.UserID,
		Provider:      provider,
		ReportType:    baseCfg.ReportType,
		FileFormat:    domain.FormatCSV,
		TriggerSource: triggerSource,
		Status:        domain.RunStatusQueued,
		ReportingDate: reportingDate,
		ExpiresAt:     &exp,
		Filters:       filters,
		Drilldown:     req.Drilldown,
		Columns:       cols,
		CreatedAt:     now,
	}

	if err := s.runs.Create(ctx, run); err != nil {
		return domain.ReportRun{}, err
	}
	s.enqueue(run.RunID)
	return run, nil
}

// EnqueueScheduledConfig queues a run for a saved ReportConfig under its owner's identity.
func (s *Service) EnqueueScheduledConfig(ctx context.Context, cfg domain.ReportConfig, reportingDate, triggerSource, idempotencyKey string) (domain.ReportRun, bool, error) {
	if reportingDate == "" {
		reportingDate = time.Now().UTC().Format("2006-01-02")
	}
	if idempotencyKey != "" {
		if existing, found, err := s.runs.FindByIdempotency(ctx, cfg.ID, reportingDate, idempotencyKey); err != nil {
			return domain.ReportRun{}, false, err
		} else if found {
			return existing, true, nil
		}
	}

	retentionDays := cfg.Retention.Days
	if retentionDays <= 0 {
		retentionDays = 30
	}
	now := time.Now().UTC()
	exp := now.Add(time.Duration(retentionDays) * 24 * time.Hour)

	run := domain.ReportRun{
		RunID:          newID("run"),
		ReportID:       cfg.ID,
		ReportName:     cfg.Name,
		OwnerUserID:    cfg.OwnerUserID,
		Provider:       cfg.Provider,
		ReportType:     cfg.ReportType,
		FileFormat:     domain.FormatCSV,
		TriggerSource:  triggerSource,
		Status:         domain.RunStatusQueued,
		ReportingDate:  reportingDate,
		ExpiresAt:      &exp,
		IdempotencyKey: idempotencyKey,
		Filters:        cfg.Filters,
		Columns:        cfg.Columns,
		CreatedAt:      now,
	}

	if err := s.runs.Create(ctx, run); err != nil {
		return domain.ReportRun{}, false, err
	}
	s.enqueue(run.RunID)
	return run, false, nil
}

// TriggerEODBatch handles Journey 3: Airflow / Cloud Composer signals that EOD batch completed.
// Every enabled EOD ReportConfig is queued idempotently and executes under its owner's live entitlements.
func (s *Service) TriggerEODBatch(ctx context.Context, req EODBatchRequest) (EODBatchResult, error) {
	batchName := strings.TrimSpace(req.BatchName)
	if batchName == "" {
		batchName = "global_eod_tb"
	}
	reportingDate := strings.TrimSpace(req.ReportingDate)
	if reportingDate == "" {
		reportingDate = time.Now().UTC().Format("2006-01-02")
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = fmt.Sprintf("eod:%s:%s", batchName, reportingDate)
	}

	configs, err := s.metaRepo.ListScheduledEODConfigs(ctx, batchName, req.Provider)
	if err != nil {
		return EODBatchResult{}, err
	}

	res := EODBatchResult{
		BatchName:     batchName,
		ReportingDate: reportingDate,
		TriggeredRuns: make([]domain.ReportRun, 0, len(configs)),
	}

	for _, cfg := range configs {
		run, skipped, err := s.EnqueueScheduledConfig(ctx, cfg, reportingDate, "airflow_eod", idemKey)
		if err != nil {
			return res, err
		}
		if skipped {
			res.SkippedDuplicates++
		} else {
			res.TriggeredRuns = append(res.TriggeredRuns, run)
		}
	}
	return res, nil
}

func (s *Service) enqueue(runID string) {
	select {
	case s.queue <- runID:
	default:
		// If channel is full under burst, launch a goroutine to hand off safely
		go func() { s.queue <- runID }()
	}
}

func (s *Service) executeRun(ctx context.Context, workerID int, runID string) {
	run, err := s.runs.Get(ctx, runID)
	if err != nil {
		log.Printf("[worker-%d] run %s not found: %v", workerID, runID, err)
		return
	}

	started := time.Now().UTC()
	run.Status = domain.RunStatusRunning
	run.StartedAt = &started
	_ = s.runs.Update(ctx, run)

	failRun := func(errMsg string) {
		done := time.Now().UTC()
		run.Status = domain.RunStatusFailed
		run.CompletedAt = &done
		run.Error = errMsg
		_ = s.runs.Update(ctx, run)
		log.Printf("[worker-%d] run %s failed: %s", workerID, runID, errMsg)
	}

	// Re-fetch the run owner's LIVE entitlements at execution time!
	// If an employee lost access to an entity or cost center before EOD ran,
	// their export automatically reflects their current access rights.
	owner, err := s.metaRepo.GetUserProfile(ctx, run.OwnerUserID)
	if err != nil {
		failRun(fmt.Sprintf("owner profile lookup failed: %v", err))
		return
	}
	if !owner.CanAccessEntity(run.Filters.EntityCode) {
		failRun(fmt.Sprintf("access denied: user %q no longer entitled to entity %q", owner.UserID, run.Filters.EntityCode))
		return
	}

	cols := run.Columns
	if len(cols) == 0 {
		cols = repository.BuildColumnsForReportType(run.ReportType)
	}

	query := domain.TrialBalanceQuery{
		EntityCode:         run.Filters.EntityCode,
		FiscalPeriod:       run.Filters.FiscalPeriod,
		ReportType:         run.ReportType,
		Provider:           run.Provider,
		Account:            run.Filters.Account,
		CostCenter:         run.Filters.CostCenter,
		Search:             run.Filters.Search,
		SortBy:             run.Filters.SortBy,
		SortDir:            run.Filters.SortDir,
		AllowedEntities:    owner.AllowedEntities,
		AllowedCostCenters: owner.AllowedCostCenters,
		Drilldown:          run.Drilldown,
	}
	if query.FiscalPeriod == "" {
		query.FiscalPeriod = "2026-12"
	}

	dataProvider := s.providers.Resolve(run.Provider)
	objectKey := fmt.Sprintf("%s/%s/%s.csv", run.ReportingDate, run.ReportID, run.RunID)

	var rowCount int64
	fileURI, sizeBytes, err := s.store.PutStream(ctx, objectKey, "text/csv; charset=utf-8", func(w io.Writer) error {
		n, wErr := WriteCSV(w, cols, func(emit func(domain.TrialBalanceRow) error) error {
			return dataProvider.StreamRows(ctx, query, 0, emit)
		})
		rowCount = n
		return wErr
	})
	if err != nil {
		failRun(fmt.Sprintf("export stream failed: %v", err))
		return
	}

	done := time.Now().UTC()
	run.Status = domain.RunStatusCompleted
	run.FileURI = fileURI
	run.RowCount = rowCount
	run.SizeBytes = sizeBytes
	run.CompletedAt = &done
	run.Error = ""
	_ = s.runs.Update(ctx, run)

	log.Printf("[worker-%d] completed run %s (%s, provider=%s, rows=%d, bytes=%d, uri=%s)",
		workerID, run.RunID, run.ReportID, run.Provider, run.RowCount, run.SizeBytes, run.FileURI)
}

func (s *Service) ListRunsForUser(ctx context.Context, user domain.UserProfile, reportID string, status domain.ReportRunStatus, reportingDate string) ([]domain.ReportRun, error) {
	return s.runs.ListForUser(ctx, user, reportID, status, reportingDate)
}

func (s *Service) GetRunForUser(ctx context.Context, user domain.UserProfile, runID string) (domain.ReportRun, error) {
	run, err := s.runs.Get(ctx, runID)
	if err != nil {
		return domain.ReportRun{}, err
	}
	if user.Role != "admin" && run.OwnerUserID != user.UserID {
		return domain.ReportRun{}, fmt.Errorf("%w: you do not have access to run %q", ErrForbidden, runID)
	}
	return run, nil
}

func (s *Service) OpenRunFile(ctx context.Context, user domain.UserProfile, runID string) (domain.ReportRun, io.ReadCloser, error) {
	run, err := s.GetRunForUser(ctx, user, runID)
	if err != nil {
		return domain.ReportRun{}, nil, err
	}
	if run.Status != domain.RunStatusCompleted || run.FileURI == "" {
		return domain.ReportRun{}, nil, fmt.Errorf("%w: current status is %q", ErrNotReady, run.Status)
	}
	rc, err := s.store.Open(ctx, run.FileURI)
	if err != nil {
		return domain.ReportRun{}, nil, err
	}
	return run, rc, nil
}

// RunRetentionCleanup enforces both retention.days (ExpiresAt) and retention.maxRuns per ReportConfig.
func (s *Service) RunRetentionCleanup(ctx context.Context) (RetentionResult, error) {
	allRuns, err := s.runs.ListAll(ctx)
	if err != nil {
		return RetentionResult{}, err
	}

	now := time.Now().UTC()
	res := RetentionResult{PurgedIDs: []string{}}
	byReport := make(map[string][]domain.ReportRun)
	purgedSet := make(map[string]bool)

	// 1. Purge runs past ExpiresAt
	for _, run := range allRuns {
		if run.Status != domain.RunStatusCompleted {
			continue
		}
		if run.ExpiresAt != nil && now.After(*run.ExpiresAt) {
			if run.FileURI != "" {
				_ = s.store.Delete(ctx, run.FileURI)
			}
			_ = s.runs.Delete(ctx, run.RunID)
			purgedSet[run.RunID] = true
			res.PurgedRuns++
			res.PurgedIDs = append(res.PurgedIDs, run.RunID)
			continue
		}
		byReport[run.ReportID] = append(byReport[run.ReportID], run)
	}

	// 2. Enforce maxRuns per report_id (keep newest N)
	for reportID, runs := range byReport {
		cfg, err := s.metaRepo.GetReportConfigByID(ctx, reportID)
		if err != nil || cfg.Retention.MaxRuns <= 0 || len(runs) <= cfg.Retention.MaxRuns {
			continue
		}
		sort.Slice(runs, func(i, j int) bool {
			return runs[i].CreatedAt.After(runs[j].CreatedAt)
		})
		for _, excess := range runs[cfg.Retention.MaxRuns:] {
			if purgedSet[excess.RunID] {
				continue
			}
			if excess.FileURI != "" {
				_ = s.store.Delete(ctx, excess.FileURI)
			}
			_ = s.runs.Delete(ctx, excess.RunID)
			res.PurgedRuns++
			res.PurgedIDs = append(res.PurgedIDs, excess.RunID)
		}
	}

	return res, nil
}

func newID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}
