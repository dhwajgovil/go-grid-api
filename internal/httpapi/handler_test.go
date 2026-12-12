package httpapi_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"example.com/go-grid-api/internal/domain"
	"example.com/go-grid-api/internal/exportsvc"
	"example.com/go-grid-api/internal/httpapi"
	"example.com/go-grid-api/internal/repository"
	"example.com/go-grid-api/internal/storage"
)

func setupTestServer(t *testing.T) (http.Handler, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())

	meta := repository.NewInMemoryMetadataRepo()
	entities, err := meta.ListEntities(ctx)
	if err != nil {
		t.Fatalf("list entities: %v", err)
	}
	mockRepo := repository.NewMockTrialBalanceRepo(entities)
	providers := repository.NewProviderRegistry(mockRepo)

	store, err := storage.NewLocalS3Store("test-exports", t.TempDir())
	if err != nil {
		t.Fatalf("init store: %v", err)
	}
	runRepo := exportsvc.NewInMemoryRunRepo()
	svc := exportsvc.NewService(meta, providers, runRepo, store, 2)
	svc.Start(ctx)

	h := httpapi.NewHandler(meta, providers, svc).Routes()
	cleanup := func() {
		cancel()
		svc.Stop()
	}
	return h, cleanup
}

func waitForRunCompleted(t *testing.T, srv http.Handler, userID, runID string) domain.ReportRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/report-runs/"+runID, nil)
		req.Header.Set("X-User-Id", userID)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("poll run %s: expected 200, got %d: %s", runID, rec.Code, rec.Body.String())
		}
		var run domain.ReportRun
		if err := json.NewDecoder(rec.Body).Decode(&run); err != nil {
			t.Fatalf("decode run: %v", err)
		}
		if run.Status == domain.RunStatusCompleted || run.Status == domain.RunStatusFailed {
			return run
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for run %s to finish", runID)
	return domain.ReportRun{}
}

func TestJourney1UnifiedReportQueryAndRBAC(t *testing.T) {
	srv, cleanup := setupTestServer(t)
	defer cleanup()

	// 1. Bob (US01 only, CC100/CC110/CC200) is forbidden from querying UK01
	reqForbidden := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/reports/rpt-tb-accounting/query",
		strings.NewReader(`{"filters":{"entityCode":"UK01","fiscalPeriod":"2026-12"}}`),
	)
	reqForbidden.Header.Set("X-User-Id", "bob@finance.com")
	recForbidden := httptest.NewRecorder()
	srv.ServeHTTP(recForbidden, reqForbidden)
	if recForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Bob accessing UK01, got %d", recForbidden.Code)
	}

	// 2. Bob querying US01 gets ONLY his permitted cost centers
	reqBob := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/reports/rpt-tb-accounting/query",
		strings.NewReader(`{"filters":{"entityCode":"US01","fiscalPeriod":"2026-12"},"page":1,"pageSize":100}`),
	)
	reqBob.Header.Set("X-User-Id", "bob@finance.com")
	recBob := httptest.NewRecorder()
	srv.ServeHTTP(recBob, reqBob)
	if recBob.Code != http.StatusOK {
		t.Fatalf("expected 200 for Bob US01, got %d: %s", recBob.Code, recBob.Body.String())
	}
	var page domain.ReportQueryResponse
	if err := json.NewDecoder(recBob.Body).Decode(&page); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	if page.ReportID != "rpt-tb-accounting" || page.TotalRows == 0 || page.TotalRows >= 10000 {
		t.Fatalf("unexpected report query response: id=%s totalRows=%d", page.ReportID, page.TotalRows)
	}
	allowedCC := map[string]bool{"CC100": true, "CC110": true, "CC200": true}
	for _, row := range page.Rows {
		if !allowedCC[row.Seg3CostCenter] {
			t.Fatalf("RBAC leak: Bob received unauthorized cost center %q", row.Seg3CostCenter)
		}
	}

	// 3. Alice (admin) querying 100-column wide template gets 85 extra attributes (100 cols total)
	reqWide := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/reports/rpt-tb-wide-100/query",
		strings.NewReader(`{"provider":"maxcompute","filters":{"entityCode":"US01","fiscalPeriod":"2026-12"},"page":1,"pageSize":10}`),
	)
	reqWide.Header.Set("X-User-Id", "alice@finance.com")
	recWide := httptest.NewRecorder()
	srv.ServeHTTP(recWide, reqWide)
	if recWide.Code != http.StatusOK {
		t.Fatalf("wide query expected 200, got %d", recWide.Code)
	}
	var widePage domain.ReportQueryResponse
	if err := json.NewDecoder(recWide.Body).Decode(&widePage); err != nil {
		t.Fatalf("decode wide page: %v", err)
	}
	if len(widePage.Rows) != 10 || len(widePage.Rows[0].Extra) != 85 {
		t.Fatalf("expected 10 rows with 85 extra cols (100 total), got rows=%d extra=%d", len(widePage.Rows), len(widePage.Rows[0].Extra))
	}
}

func TestJourney2OnDemandCSVExportViaUnifiedRunsEndpoint(t *testing.T) {
	srv, cleanup := setupTestServer(t)
	defer cleanup()

	// Reject non-CSV in prototype
	badBody := `{"fileFormat":"xls","filters":{"entityCode":"US01"}}`
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/reports/rpt-tb-accounting/runs", strings.NewReader(badBody))
	reqBad.Header.Set("X-User-Id", "bob@finance.com")
	recBad := httptest.NewRecorder()
	srv.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-csv format, got %d", recBad.Code)
	}

	// Bob requests full CSV export for US01 on the same report resource
	body := `{"provider":"bigquery","fileFormat":"csv","reportingDate":"2026-12-12","filters":{"entityCode":"US01","fiscalPeriod":"2026-12"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/reports/rpt-tb-accounting/runs", strings.NewReader(body))
	req.Header.Set("X-User-Id", "bob@finance.com")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}

	var queued domain.ReportRun
	if err := json.NewDecoder(rec.Body).Decode(&queued); err != nil {
		t.Fatalf("decode queued run: %v", err)
	}

	done := waitForRunCompleted(t, srv, "bob@finance.com", queued.RunID)
	if done.Status != domain.RunStatusCompleted {
		t.Fatalf("expected completed run, got %s (err=%s)", done.Status, done.Error)
	}
	if !strings.HasPrefix(done.FileURI, "s3://test-exports/2026-12-12/") || done.RowCount == 0 || done.SizeBytes == 0 {
		t.Fatalf("unexpected run metadata: %+v", done)
	}

	// Carol MUST be denied downloading Bob's run
	reqCarol := httptest.NewRequest(http.MethodGet, "/api/v1/report-runs/"+done.RunID+"/download", nil)
	reqCarol.Header.Set("X-User-Id", "carol@finance.com")
	recCarol := httptest.NewRecorder()
	srv.ServeHTTP(recCarol, reqCarol)
	if recCarol.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Carol downloading Bob's export, got %d", recCarol.Code)
	}

	// Bob downloads and verifies every exported CSV row matches his cost-center entitlements
	reqDL := httptest.NewRequest(http.MethodGet, "/api/v1/report-runs/"+done.RunID+"/download", nil)
	reqDL.Header.Set("X-User-Id", "bob@finance.com")
	recDL := httptest.NewRecorder()
	srv.ServeHTTP(recDL, reqDL)
	if recDL.Code != http.StatusOK {
		t.Fatalf("expected 200 download, got %d", recDL.Code)
	}

	raw := bytes.TrimPrefix(recDL.Body.Bytes(), []byte{0xEF, 0xBB, 0xBF})
	records, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if err != nil {
		t.Fatalf("parse downloaded csv: %v", err)
	}
	if int64(len(records)-1) != done.RowCount {
		t.Fatalf("csv row mismatch: rows=%d vs run.RowCount=%d", len(records)-1, done.RowCount)
	}
	allowedCC := map[string]bool{"CC100": true, "CC110": true, "CC200": true}
	for _, recRow := range records[1:] {
		if !allowedCC[recRow[2]] {
			t.Fatalf("RBAC leak in exported CSV: unauthorized cost center %q", recRow[2])
		}
	}
}

func TestJourney3AirflowEODBatchIdempotencyAnd100ColExport(t *testing.T) {
	srv, cleanup := setupTestServer(t)
	defer cleanup()

	payload := `{"reportingDate":"2026-12-12","batchName":"global_eod_tb","idempotencyKey":"airflow:global_eod_tb:2026-12-12"}`

	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/batches/eod-complete", strings.NewReader(payload))
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var res1 exportsvc.EODBatchResult
	if err := json.NewDecoder(rec1.Body).Decode(&res1); err != nil {
		t.Fatalf("decode eod result: %v", err)
	}
	if len(res1.TriggeredRuns) != 3 || res1.SkippedDuplicates != 0 {
		t.Fatalf("expected 3 triggered EOD runs, got triggered=%d skipped=%d", len(res1.TriggeredRuns), res1.SkippedDuplicates)
	}

	// Retry trigger from Airflow — must skip all 3 duplicates
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/batches/eod-complete", strings.NewReader(payload))
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	var res2 exportsvc.EODBatchResult
	_ = json.NewDecoder(rec2.Body).Decode(&res2)
	if len(res2.TriggeredRuns) != 0 || res2.SkippedDuplicates != 3 {
		t.Fatalf("expected idempotent retry to skip 3 duplicates, got triggered=%d skipped=%d", len(res2.TriggeredRuns), res2.SkippedDuplicates)
	}

	var carolRunID string
	for _, r := range res1.TriggeredRuns {
		if r.OwnerUserID == "carol@finance.com" {
			carolRunID = r.RunID
		}
	}
	done := waitForRunCompleted(t, srv, "carol@finance.com", carolRunID)
	if done.Status != domain.RunStatusCompleted {
		t.Fatalf("expected Carol's EOD run completed, got %s (err=%s)", done.Status, done.Error)
	}
	reqDL := httptest.NewRequest(http.MethodGet, "/api/v1/report-runs/"+carolRunID+"/download", nil)
	reqDL.Header.Set("X-User-Id", "carol@finance.com")
	recDL := httptest.NewRecorder()
	srv.ServeHTTP(recDL, reqDL)
	raw := bytes.TrimPrefix(recDL.Body.Bytes(), []byte{0xEF, 0xBB, 0xBF})
	header, err := csv.NewReader(bytes.NewReader(raw)).Read()
	if err != nil {
		t.Fatalf("read csv header: %v", err)
	}
	if len(header) != 100 {
		t.Fatalf("expected 100 columns in Carol's wide CSV export, got %d", len(header))
	}
}

func TestConcurrentReportQuerySafety(t *testing.T) {
	srv, cleanup := setupTestServer(t)
	defer cleanup()

	var wg sync.WaitGroup
	users := []string{"alice@finance.com", "bob@finance.com"}
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(
				http.MethodPost,
				"/api/v1/reports/rpt-tb-accounting/query",
				strings.NewReader(`{"filters":{"entityCode":"US01","fiscalPeriod":"2026-12"},"page":1,"pageSize":25}`),
			)
			req.Header.Set("X-User-Id", users[idx%len(users)])
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("worker %d: expected 200, got %d", idx, rec.Code)
			}
		}(i)
	}
	wg.Wait()
}
