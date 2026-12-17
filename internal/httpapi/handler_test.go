package httpapi_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"math"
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
	hier := repository.NewInMemoryHierarchyRepo()
	entities, err := meta.ListEntities(ctx)
	if err != nil {
		t.Fatalf("list entities: %v", err)
	}
	mockRepo := repository.NewMockTrialBalanceRepo(entities, hier)
	providers := repository.NewProviderRegistry(mockRepo)

	store, err := storage.NewLocalS3Store("test-exports", t.TempDir())
	if err != nil {
		t.Fatalf("init store: %v", err)
	}
	runRepo := exportsvc.NewInMemoryRunRepo()
	svc := exportsvc.NewService(meta, providers, runRepo, store, 2)
	svc.Start(ctx)

	h := httpapi.NewHandler(meta, hier, providers, svc).Routes()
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

func TestHSBCHierarchyDrilldownRBACAndBranchS3Export(t *testing.T) {
	srv, cleanup := setupTestServer(t)
	defer cleanup()

	// 1. Discover hierarchies via GET /api/v1/hierarchies
	reqHier := httptest.NewRequest(http.MethodGet, "/api/v1/hierarchies", nil)
	recHier := httptest.NewRecorder()
	srv.ServeHTTP(recHier, reqHier)
	if recHier.Code != http.StatusOK {
		t.Fatalf("expected 200 on /hierarchies, got %d", recHier.Code)
	}
	var hierResp struct {
		Hierarchies []domain.HierarchyDefinition `json:"hierarchies"`
	}
	if err := json.NewDecoder(recHier.Body).Decode(&hierResp); err != nil {
		t.Fatalf("decode hierarchies: %v", err)
	}
	if len(hierResp.Hierarchies) < 2 {
		t.Fatalf("expected at least 2 hierarchies, got %d", len(hierResp.Hierarchies))
	}

	queryHier := func(userID, body string) domain.ReportQueryResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/reports/rpt-tb-accounting/query", strings.NewReader(body))
		req.Header.Set("X-User-Id", userID)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("hierarchy query expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var out domain.ReportQueryResponse
		if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
			t.Fatalf("decode hierarchy response: %v", err)
		}
		return out
	}

	// 2. Root level (path=[]): Balance Sheet & Income Statement
	root := queryHier("alice@finance.com", `{"filters":{"entityCode":"US01","fiscalPeriod":"2026-12"},"drilldown":{"hierarchies":["acct_ifrs_std","cc_org_tree"],"path":[]}}`)
	if root.Mode != "hierarchy" || len(root.Nodes) != 2 {
		t.Fatalf("expected 2 root statements (BS, IS), got mode=%s nodes=%d", root.Mode, len(root.Nodes))
	}
	if root.Nodes[0].Code != "BS" || root.Nodes[1].Code != "IS" {
		t.Fatalf("expected BS before IS, got %s, %s", root.Nodes[0].Code, root.Nodes[1].Code)
	}
	bsBalance := root.Nodes[0].ClosingBalance

	// 3. Expand Balance Sheet (path=["BS"]): Assets, Liabilities, Equity must sum to BS
	bsChildren := queryHier("alice@finance.com", `{"filters":{"entityCode":"US01","fiscalPeriod":"2026-12"},"drilldown":{"hierarchies":["acct_ifrs_std","cc_org_tree"],"path":["BS"]}}`)
	if len(bsChildren.Nodes) != 3 {
		t.Fatalf("expected 3 BS sections (Assets/Liabilities/Equity), got %d", len(bsChildren.Nodes))
	}
	sumBS := 0.0
	for _, n := range bsChildren.Nodes {
		sumBS += n.ClosingBalance
	}
	if math.Abs(sumBS-bsBalance) > 0.05 {
		t.Fatalf("rollup mismatch: BS=%.2f vs sum(sections)=%.2f", bsBalance, sumBS)
	}

	// 4. Drill all the way through Operational Account 100100-Cash into chained Cost Center Hierarchy
	//    Verify RBAC rollup: Bob (CC100, CC110, CC200) must ONLY see DIV_CIB (never DIV_WPB or DIV_OPS)
	bobCC := queryHier("bob@finance.com", `{"filters":{"entityCode":"US01","fiscalPeriod":"2026-12"},"drilldown":{"hierarchies":["acct_ifrs_std","cc_org_tree"],"path":["BS","BS_ASSETS","BS_CASH","100100-Cash"]}}`)
	if len(bobCC.Nodes) != 1 || bobCC.Nodes[0].Code != "DIV_CIB" {
		t.Fatalf("RBAC rollup leak: Bob should only see DIV_CIB under 100100-Cash, got %+v", bobCC.Nodes)
	}

	// 5. Leaf operational rows at full depth (Account -> Cost Center -> Leaf)
	leaf := queryHier("bob@finance.com", `{"filters":{"entityCode":"US01","fiscalPeriod":"2026-12"},"drilldown":{"hierarchies":["acct_ifrs_std"],"path":["BS","BS_ASSETS","BS_CASH","100100-Cash"]},"page":1,"pageSize":25}`)
	if leaf.Drilldown == nil || !leaf.Drilldown.IsLeafLevel || len(leaf.Rows) == 0 {
		t.Fatalf("expected leaf rows at bottom of acct_ifrs_std, got drilldown=%+v rows=%d", leaf.Drilldown, len(leaf.Rows))
	}
	for _, row := range leaf.Rows {
		if row.Seg2Account != "100100-Cash" {
			t.Fatalf("expected only 100100-Cash rows, got %q", row.Seg2Account)
		}
	}

	// 6. Branch-scoped S3 CSV export (only BS -> Assets -> Cash)
	exportBody := `{"fileFormat":"csv","reportingDate":"2026-12-13","filters":{"entityCode":"US01","fiscalPeriod":"2026-12"},"drilldown":{"hierarchies":["acct_ifrs_std"],"path":["BS","BS_ASSETS","BS_CASH"]}}`
	reqExp := httptest.NewRequest(http.MethodPost, "/api/v1/reports/rpt-tb-accounting/runs", strings.NewReader(exportBody))
	reqExp.Header.Set("X-User-Id", "bob@finance.com")
	recExp := httptest.NewRecorder()
	srv.ServeHTTP(recExp, reqExp)
	if recExp.Code != http.StatusAccepted {
		t.Fatalf("branch export expected 202, got %d: %s", recExp.Code, recExp.Body.String())
	}
	var queued domain.ReportRun
	_ = json.NewDecoder(recExp.Body).Decode(&queued)
	done := waitForRunCompleted(t, srv, "bob@finance.com", queued.RunID)
	if done.Status != domain.RunStatusCompleted || done.RowCount == 0 {
		t.Fatalf("branch export failed: %+v", done)
	}
	reqDL := httptest.NewRequest(http.MethodGet, "/api/v1/report-runs/"+done.RunID+"/download", nil)
	reqDL.Header.Set("X-User-Id", "bob@finance.com")
	recDL := httptest.NewRecorder()
	srv.ServeHTTP(recDL, reqDL)
	raw := bytes.TrimPrefix(recDL.Body.Bytes(), []byte{0xEF, 0xBB, 0xBF})
	recs, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if err != nil {
		t.Fatalf("parse branch csv: %v", err)
	}
	for _, r := range recs[1:] {
		if r[1] != "100100-Cash" {
			t.Fatalf("branch export leaked non-Cash account %q", r[1])
		}
	}
}
