package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"example.com/go-grid-api/internal/domain"
	"example.com/go-grid-api/internal/exportsvc"
	"example.com/go-grid-api/internal/repository"
)

const (
	defaultPageSize = 100
	maxPageSize     = 1000
	defaultUserID   = "alice@finance.com"
)

// Handler holds dependencies injected at startup.
type Handler struct {
	metadata    repository.MetadataRepository
	hierarchies repository.HierarchyRepository
	providers   *repository.ProviderRegistry
	exports     *exportsvc.Service
}

func NewHandler(
	metadata repository.MetadataRepository,
	hierarchies repository.HierarchyRepository,
	providers *repository.ProviderRegistry,
	exports *exportsvc.Service,
) *Handler {
	return &Handler{
		metadata:    metadata,
		hierarchies: hierarchies,
		providers:   providers,
		exports:     exports,
	}
}

// Routes registers the unified Report-centric REST API.
//
// Trial Balance (8-seg, 8+2-seg, 100-col) and any future reports (P&L, Journal Detail)
// are modeled as ReportConfig resources executed in two modes:
//   - Online analysis (Journey 1):  POST /api/v1/reports/{reportId}/query
//   - Offline export  (Journey 2):  POST /api/v1/reports/{reportId}/runs
//   - Scheduled EOD   (Journey 3):  POST /api/v1/batches/eod-complete
func (h *Handler) Routes() *http.ServeMux {
	mux := http.NewServeMux()

	// Health, User Identity / Entitlements & Segment Hierarchies
	mux.HandleFunc("GET /healthz", h.handleHealth)
	mux.HandleFunc("GET /api/v1/users", h.handleListUsers)
	mux.HandleFunc("GET /api/v1/me", h.handleMe)
	mux.HandleFunc("GET /api/v1/entities", h.handleEntities)
	mux.HandleFunc("GET /api/v1/hierarchies", h.handleListHierarchies)

	// Unified Report Resource (Templates + User-Saved ReportConfigs)
	mux.HandleFunc("GET /api/v1/reports", h.handleListReports)
	mux.HandleFunc("POST /api/v1/reports", h.handleCreateReport)
	mux.HandleFunc("PUT /api/v1/reports/{reportId}", h.handleUpdateReport)
	mux.HandleFunc("DELETE /api/v1/reports/{reportId}", h.handleDeleteReport)

	// Journey 1 (Online Preview) & Journey 2 (Offline S3 CSV Export) on the same resource
	mux.HandleFunc("POST /api/v1/reports/{reportId}/query", h.handleQueryReport)
	mux.HandleFunc("POST /api/v1/reports/{reportId}/runs", h.handleCreateReportRun)

	// Export Run Inbox & S3 Downloads (Journeys 2 & 3)
	mux.HandleFunc("GET /api/v1/report-runs", h.handleListReportRuns)
	mux.HandleFunc("GET /api/v1/report-runs/{runId}", h.handleGetReportRun)
	mux.HandleFunc("GET /api/v1/report-runs/{runId}/download", h.handleDownloadReportRun)

	// Journey 3: Airflow / Cloud Composer Post-EOD Batch Webhook & Retention Maintenance
	mux.HandleFunc("POST /api/v1/batches/eod-complete", h.handleEODBatchComplete)
	mux.HandleFunc("POST /api/v1/maintenance/retention", h.handleRetentionCleanup)

	return mux
}

// resolveUser extracts caller identity from X-User-Id (or ?userId= for direct file downloads).
// In production, replace with JWT/OIDC middleware verifying an IdP signature.
func (h *Handler) resolveUser(r *http.Request) (domain.UserProfile, error) {
	userID := strings.TrimSpace(r.Header.Get("X-User-Id"))
	if userID == "" {
		userID = strings.TrimSpace(r.URL.Query().Get("userId"))
	}
	if userID == "" {
		userID = defaultUserID
	}
	return h.metadata.GetUserProfile(r.Context(), userID)
}

func (h *Handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.metadata.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (h *Handler) handleEntities(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	entities, err := h.metadata.ListEntitiesForUser(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":     user,
		"entities": entities,
		"periods":  []string{"2026-12", "2026-11", "2026-10", "2026-09", "2025-12"},
	})
}

func (h *Handler) handleListHierarchies(w http.ResponseWriter, r *http.Request) {
	segment := strings.TrimSpace(r.URL.Query().Get("segment"))
	list, err := h.hierarchies.ListHierarchies(r.Context(), segment)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hierarchies": list})
}

// --- Journey 1: Online Paginated Preview / Analysis ---

func (h *Handler) handleQueryReport(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	reportID := r.PathValue("reportId")
	cfg, err := h.metadata.GetReportConfigByID(r.Context(), reportID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !cfg.IsSystem && cfg.OwnerUserID != user.UserID && user.Role != "admin" {
		writeError(w, http.StatusForbidden, "you do not have access to this report configuration")
		return
	}

	var req domain.ReportQueryRequest
	if err := decodeOptionalJSON(r.Body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	// Merge optional request overrides on top of the ReportConfig defaults
	filters := cfg.Filters
	if req.Filters != nil {
		filters = *req.Filters
		if filters.EntityCode == "" {
			filters.EntityCode = cfg.Filters.EntityCode
		}
		if filters.FiscalPeriod == "" {
			filters.FiscalPeriod = cfg.Filters.FiscalPeriod
		}
	}
	if filters.EntityCode == "" {
		if user.CanAccessEntity("US01") {
			filters.EntityCode = "US01"
		} else if len(user.AllowedEntities) > 0 {
			filters.EntityCode = user.AllowedEntities[0]
		}
	}
	if filters.FiscalPeriod == "" {
		filters.FiscalPeriod = "2026-12"
	}

	// Enforce entity-level entitlement strictly server-side
	if !user.CanAccessEntity(filters.EntityCode) {
		writeError(w, http.StatusForbidden, fmt.Sprintf("access denied: user %q is not entitled to entity %q", user.UserID, filters.EntityCode))
		return
	}

	provider := req.Provider
	if provider == "" {
		provider = cfg.Provider
	}
	switch provider {
	case domain.ProviderBigQuery, domain.ProviderMaxCompute, domain.ProviderMock:
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported provider %q", provider))
		return
	}

	page := req.Page
	if page < 1 {
		page = 1
	}
	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = cfg.DefaultPageSize
		if pageSize <= 0 {
			pageSize = defaultPageSize
		}
	}
	if pageSize < 10 {
		pageSize = 10
	}
	if pageSize > maxPageSize {
		pageSize = maxPageSize
	}

	sortBy := strings.TrimSpace(req.Sort.Field)
	sortDir := strings.ToLower(strings.TrimSpace(req.Sort.Dir))
	if sortBy == "" {
		sortBy = filters.SortBy
		sortDir = filters.SortDir
	}
	if sortDir != "asc" && sortDir != "desc" {
		sortDir = "asc"
	}

	if req.Drilldown != nil {
		if _, err := h.hierarchies.ResolveSteps(req.Drilldown.Hierarchies); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	q := domain.TrialBalanceQuery{
		EntityCode:         filters.EntityCode,
		FiscalPeriod:       filters.FiscalPeriod,
		ReportType:         cfg.ReportType,
		Provider:           provider,
		Account:            strings.TrimSpace(filters.Account),
		CostCenter:         strings.TrimSpace(filters.CostCenter),
		Search:             strings.TrimSpace(filters.Search),
		SortBy:             sortBy,
		SortDir:            sortDir,
		Page:               page,
		PageSize:           pageSize,
		AllowedEntities:    user.AllowedEntities,
		AllowedCostCenters: user.AllowedCostCenters,
		Drilldown:          req.Drilldown,
	}

	repo := h.providers.Resolve(q.Provider)
	resp, err := repo.QueryPage(r.Context(), q)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp.ReportID = cfg.ID
	resp.ReportName = cfg.Name
	writeJSON(w, http.StatusOK, resp)
}

// --- ReportConfig CRUD ---

func (h *Handler) handleListReports(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	configs, err := h.metadata.ListReportConfigsForUser(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": configs})
}

func (h *Handler) handleCreateReport(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	var req domain.ReportConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}

	if err := validateAndNormalizeConfig(&req, user); err != nil {
		if errors.Is(err, exportsvc.ErrForbidden) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.ID == "" {
		req.ID = generateID("rpt")
	}
	req.OwnerUserID = user.UserID
	req.IsSystem = false

	created, err := h.metadata.CreateReportConfig(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) handleUpdateReport(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	reportID := r.PathValue("reportId")

	existing, err := h.metadata.GetReportConfigByID(r.Context(), reportID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if existing.IsSystem {
		writeError(w, http.StatusForbidden, "system report templates cannot be modified; save a personal copy instead")
		return
	}
	if existing.OwnerUserID != user.UserID && user.Role != "admin" {
		writeError(w, http.StatusForbidden, "you do not own this report configuration")
		return
	}

	var req domain.ReportConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	req.ID = existing.ID
	req.OwnerUserID = existing.OwnerUserID
	req.IsSystem = false

	if err := validateAndNormalizeConfig(&req, user); err != nil {
		if errors.Is(err, exportsvc.ErrForbidden) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	updated, err := h.metadata.UpdateReportConfig(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) handleDeleteReport(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	reportID := r.PathValue("reportId")
	existing, err := h.metadata.GetReportConfigByID(r.Context(), reportID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if existing.IsSystem || (existing.OwnerUserID != user.UserID && user.Role != "admin") {
		writeError(w, http.StatusForbidden, "cannot delete this report configuration")
		return
	}
	if err := h.metadata.DeleteReportConfig(r.Context(), reportID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Journey 2 & 3: Async ReportRuns (S3 CSV Exports) ---

func (h *Handler) handleCreateReportRun(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	var req exportsvc.OnDemandExportRequest
	if err := decodeOptionalJSON(r.Body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	req.ReportID = r.PathValue("reportId")

	run, err := h.exports.EnqueueUserExport(r.Context(), user, req)
	if err != nil {
		if errors.Is(err, exportsvc.ErrForbidden) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (h *Handler) handleListReportRuns(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	qp := r.URL.Query()
	runs, err := h.exports.ListRunsForUser(
		r.Context(),
		user,
		strings.TrimSpace(qp.Get("reportId")),
		domain.ReportRunStatus(strings.TrimSpace(qp.Get("status"))),
		strings.TrimSpace(qp.Get("reportingDate")),
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (h *Handler) handleGetReportRun(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	run, err := h.exports.GetRunForUser(r.Context(), user, r.PathValue("runId"))
	if err != nil {
		if errors.Is(err, exportsvc.ErrForbidden) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (h *Handler) handleDownloadReportRun(w http.ResponseWriter, r *http.Request) {
	user, err := h.resolveUser(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	run, rc, err := h.exports.OpenRunFile(r.Context(), user, r.PathValue("runId"))
	if err != nil {
		if errors.Is(err, exportsvc.ErrForbidden) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		if errors.Is(err, exportsvc.ErrNotReady) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	defer rc.Close()

	filename := fmt.Sprintf("%s_%s_%s.csv", run.ReportID, run.ReportingDate, run.RunID)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	if run.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(run.SizeBytes, 10))
	}
	_, _ = io.Copy(w, rc)
}

// --- Airflow / Cloud Composer Post-EOD Batch Webhook ---

func (h *Handler) handleEODBatchComplete(w http.ResponseWriter, r *http.Request) {
	var req exportsvc.EODBatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload: "+err.Error())
		return
	}
	res, err := h.exports.TriggerEODBatch(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (h *Handler) handleRetentionCleanup(w http.ResponseWriter, r *http.Request) {
	res, err := h.exports.RunRetentionCleanup(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- Helpers ---

func decodeOptionalJSON(body io.Reader, dst any) error {
	if body == nil {
		return nil
	}
	err := json.NewDecoder(body).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func validateAndNormalizeConfig(cfg *domain.ReportConfig, user domain.UserProfile) error {
	cfg.Name = strings.TrimSpace(cfg.Name)
	if cfg.Name == "" {
		return fmt.Errorf("report name is required")
	}
	if cfg.ReportType == "" {
		cfg.ReportType = domain.ReportTypeAccounting
	}
	switch cfg.ReportType {
	case domain.ReportTypeAccounting, domain.ReportTypeContract, domain.ReportTypeWide100:
	default:
		return fmt.Errorf("unsupported reportType %q", cfg.ReportType)
	}

	if cfg.Provider == "" {
		cfg.Provider = domain.ProviderBigQuery
	}
	switch cfg.Provider {
	case domain.ProviderBigQuery, domain.ProviderMaxCompute, domain.ProviderMock:
	default:
		return fmt.Errorf("unsupported provider %q", cfg.Provider)
	}

	if cfg.FileFormat == "" {
		cfg.FileFormat = domain.FormatCSV
	}
	if cfg.FileFormat != domain.FormatCSV {
		return fmt.Errorf("prototype supports csv file format only (got %q)", cfg.FileFormat)
	}

	if cfg.Filters.EntityCode == "" {
		return fmt.Errorf("filters.entityCode is required")
	}
	if !user.CanAccessEntity(cfg.Filters.EntityCode) {
		return fmt.Errorf("%w: user %q cannot create report for entity %q", exportsvc.ErrForbidden, user.UserID, cfg.Filters.EntityCode)
	}
	if cfg.Filters.FiscalPeriod == "" {
		cfg.Filters.FiscalPeriod = "2026-12"
	}

	if len(cfg.Columns) == 0 {
		cfg.Columns = repository.BuildColumnsForReportType(cfg.ReportType)
	}
	if len(cfg.Columns) > 100 {
		return fmt.Errorf("maximum 100 columns allowed per report config (got %d)", len(cfg.Columns))
	}

	if cfg.Schedule.TriggerType == "" {
		cfg.Schedule.TriggerType = domain.TriggerManual
	}
	if cfg.Schedule.TriggerType == domain.TriggerEODBatch && cfg.Schedule.BatchName == "" {
		cfg.Schedule.BatchName = "global_eod_tb"
	}
	if cfg.Schedule.Timezone == "" {
		cfg.Schedule.Timezone = "UTC"
	}

	if cfg.Retention.Days <= 0 {
		cfg.Retention.Days = 30
	}
	if cfg.Retention.MaxRuns <= 0 {
		cfg.Retention.MaxRuns = 10
	}
	if cfg.DefaultPageSize < 10 || cfg.DefaultPageSize > maxPageSize {
		cfg.DefaultPageSize = defaultPageSize
	}
	return nil
}

func generateID(prefix string) string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
