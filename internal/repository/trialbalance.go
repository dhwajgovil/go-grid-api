package repository

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strings"

	"example.com/go-grid-api/internal/domain"
)

// TrialBalanceRepository abstracts analytical queries against BigQuery (GCP)
// or MaxCompute (Alibaba Cloud).
type TrialBalanceRepository interface {
	QueryPage(ctx context.Context, q domain.TrialBalanceQuery) (domain.ReportQueryResponse, error)
	StreamRows(ctx context.Context, q domain.TrialBalanceQuery, maxRows int, emit func(domain.TrialBalanceRow) error) error
}

// ProviderRegistry resolves a ReportConfig's provider ("bigquery" | "maxcompute" | "mock")
// to the corresponding TrialBalanceRepository implementation.
type ProviderRegistry struct {
	providers map[domain.ProviderType]TrialBalanceRepository
	fallback  TrialBalanceRepository
}

func NewProviderRegistry(fallback TrialBalanceRepository) *ProviderRegistry {
	return &ProviderRegistry{
		providers: map[domain.ProviderType]TrialBalanceRepository{
			domain.ProviderMock:       fallback,
			domain.ProviderBigQuery:   fallback, // swap for BigQueryTrialBalanceRepo in GCP
			domain.ProviderMaxCompute: fallback, // swap for MaxComputeTrialBalanceRepo in Alibaba Cloud
		},
		fallback: fallback,
	}
}

func (reg *ProviderRegistry) Register(p domain.ProviderType, repo TrialBalanceRepository) {
	reg.providers[p] = repo
}

func (reg *ProviderRegistry) Resolve(p domain.ProviderType) TrialBalanceRepository {
	if repo, ok := reg.providers[p]; ok {
		return repo
	}
	return reg.fallback
}

// MockTrialBalanceRepo deterministically generates balanced synthetic trial
// balance datasets for 8-segment accounting, 8+2 contract, and 100-column wide reports,
// enforcing server-side user entity and cost-center access predicates.
type MockTrialBalanceRepo struct {
	currencyByEntity map[string]string
	hierarchies      HierarchyRepository
}

func NewMockTrialBalanceRepo(entities []domain.Entity, hierarchies HierarchyRepository) *MockTrialBalanceRepo {
	m := make(map[string]string, len(entities))
	for _, e := range entities {
		m[e.Code] = e.Currency
	}
	if hierarchies == nil {
		hierarchies = NewInMemoryHierarchyRepo()
	}
	return &MockTrialBalanceRepo{
		currencyByEntity: m,
		hierarchies:      hierarchies,
	}
}

var (
	glAccounts = []string{
		"100100-Cash", "110200-AR-Trade", "120500-Prepaid", "150100-FixedAssets",
		"200100-AP-Trade", "210400-AccruedExp", "230100-DeferredRev", "250000-DebtLT",
		"300100-RetainedEarn", "400100-RevCore", "400200-RevAdvisory", "410100-RevFX",
		"500100-COGS", "610100-Payroll", "620300-CloudInfra", "640100-ProfFees",
	}
	costCenters = []string{"CC100", "CC110", "CC200", "CC215", "CC300", "CC410", "CC500", "CC620"}
	departments = []string{"FINANCE", "TREASURY", "RETAIL", "CORP_BANK", "MARKETS", "OPS", "TECH", "RISK"}
	products    = []string{"PRD-LOAN", "PRD-DEP", "PRD-FX", "PRD-DERIV", "PRD-CARD", "PRD-TRADE"}
	regions     = []string{"NA-EAST", "NA-WEST", "UK-LON", "EU-FRA", "APAC-SG", "APAC-HK"}
	interco     = []string{"IC-NONE", "IC-US01", "IC-UK01", "IC-DE01", "IC-SG01"}
	projects    = []string{"PRJ-BAU", "PRJ-IFRS17", "PRJ-CLOUD", "PRJ-CORE", "PRJ-REG"}
)

func (r *MockTrialBalanceRepo) rowCountForType(rt domain.ReportType) int {
	switch rt {
	case domain.ReportTypeContract:
		return 50000
	case domain.ReportTypeWide100:
		return 5000
	default:
		return 10000
	}
}

func (r *MockTrialBalanceRepo) buildRow(entity, period string, rt domain.ReportType, i int, includeWideExtra bool) domain.TrialBalanceRow {
	ccy := r.currencyByEntity[entity]
	if ccy == "" {
		ccy = "USD"
	}

	pairIdx := i / 2
	isCreditLeg := i%2 == 1

	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%s|%s|%s|%d", entity, period, rt, pairIdx)
	seed := h.Sum64()

	amountCents := int64(10000 + (seed % 24990000))
	amount := float64(amountCents) / 100.0

	openCents := int64((seed >> 16) % 50000000)
	opening := float64(openCents) / 100.0
	if isCreditLeg {
		opening = -opening
	}

	var debit, credit float64
	if isCreditLeg {
		credit = amount
	} else {
		debit = amount
	}
	closing := round2(opening + debit - credit)

	acctIdx := int(seed % uint64(len(glAccounts)))
	if isCreditLeg {
		acctIdx = (acctIdx + 5) % len(glAccounts)
	}

	row := domain.TrialBalanceRow{
		RowID:            fmt.Sprintf("%s-%s-%07d", entity, period, i+1),
		EntityCode:       entity,
		FiscalPeriod:     period,
		Currency:         ccy,
		Seg1Company:      entity,
		Seg2Account:      glAccounts[acctIdx],
		Seg3CostCenter:   costCenters[(seed>>4)%uint64(len(costCenters))],
		Seg4Department:   departments[(seed>>8)%uint64(len(departments))],
		Seg5Product:      products[(seed>>12)%uint64(len(products))],
		Seg6Region:       regions[(seed>>16)%uint64(len(regions))],
		Seg7Intercompany: interco[(seed>>20)%uint64(len(interco))],
		Seg8Project:      projects[(seed>>24)%uint64(len(projects))],
		OpeningBalance:   opening,
		Debit:            debit,
		Credit:           credit,
		ClosingBalance:   closing,
	}

	if rt == domain.ReportTypeContract || rt == domain.ReportTypeWide100 {
		row.Seg9ContractID = fmt.Sprintf("CTR-%s-%07d", entity, (pairIdx%250000)+100000)
		row.Seg10SubContract = fmt.Sprintf("LEG-%02d", (seed>>28)%12+1)
	}

	if rt == domain.ReportTypeWide100 && includeWideExtra {
		extra := make(map[string]any, 85)
		for k := 1; k <= 85; k++ {
			key := fmt.Sprintf("attr_%02d", k)
			if k%3 == 0 {
				extra[key] = round2(float64(((seed+uint64(k*997))%1000000))/100.0)
			} else {
				extra[key] = fmt.Sprintf("V%02d-%X", k, (seed>>uint(k%24))&0xFFF)
			}
		}
		row.Extra = extra
	}

	return row
}

func isAllowed(val string, allowed []string) bool {
	if len(allowed) == 0 {
		return false
	}
	for _, a := range allowed {
		if a == "*" || a == val {
			return true
		}
	}
	return false
}

func matchesFilter(row domain.TrialBalanceRow, q domain.TrialBalanceQuery) bool {
	// 1. Mandatory server-enforced row-level entitlements
	if len(q.AllowedEntities) > 0 && !isAllowed(row.EntityCode, q.AllowedEntities) {
		return false
	}
	if len(q.AllowedCostCenters) > 0 && !isAllowed(row.Seg3CostCenter, q.AllowedCostCenters) {
		return false
	}

	// 2. User-requested filters
	if q.Account != "" && !strings.Contains(strings.ToLower(row.Seg2Account), strings.ToLower(q.Account)) {
		return false
	}
	if q.CostCenter != "" && !strings.Contains(strings.ToLower(row.Seg3CostCenter), strings.ToLower(q.CostCenter)) {
		return false
	}
	if q.Search != "" {
		needle := strings.ToLower(q.Search)
		haystack := strings.ToLower(strings.Join([]string{
			row.Seg1Company, row.Seg2Account, row.Seg3CostCenter, row.Seg4Department,
			row.Seg5Product, row.Seg6Region, row.Seg7Intercompany, row.Seg8Project,
			row.Seg9ContractID, row.Seg10SubContract,
		}, " "))
		if !strings.Contains(haystack, needle) {
			return false
		}
	}
	return true
}

func (r *MockTrialBalanceRepo) filteredRows(ctx context.Context, q domain.TrialBalanceQuery, steps []HierarchyStep, path []string, includeWideExtra bool) ([]domain.TrialBalanceRow, domain.ReportSummary, error) {
	totalSynth := r.rowCountForType(q.ReportType)
	rows := make([]domain.TrialBalanceRow, 0, totalSynth)
	ccy := r.currencyByEntity[q.EntityCode]
	if ccy == "" {
		ccy = "USD"
	}
	summary := domain.ReportSummary{Currency: ccy}

	for i := 0; i < totalSynth; i++ {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, domain.ReportSummary{}, err
			}
		}
		// Build without wide map during filter scan to keep memory/CPU low; populate wide cols for matched rows below
		row := r.buildRow(q.EntityCode, q.FiscalPeriod, q.ReportType, i, false)
		if !matchesFilter(row, q) {
			continue
		}
		if len(path) > 0 && !r.hierarchies.MatchesPath(row, steps, path) {
			continue
		}
		if includeWideExtra && q.ReportType == domain.ReportTypeWide100 {
			row = r.buildRow(q.EntityCode, q.FiscalPeriod, q.ReportType, i, true)
		}
		rows = append(rows, row)
		summary.OpeningBalance += row.OpeningBalance
		summary.Debit += row.Debit
		summary.Credit += row.Credit
		summary.ClosingBalance += row.ClosingBalance
	}

	summary.OpeningBalance = round2(summary.OpeningBalance)
	summary.Debit = round2(summary.Debit)
	summary.Credit = round2(summary.Credit)
	summary.ClosingBalance = round2(summary.ClosingBalance)
	summary.Balanced = math.Abs(summary.Debit-summary.Credit) < 0.01

	sortRows(rows, q.SortBy, q.SortDir)
	return rows, summary, nil
}

func (r *MockTrialBalanceRepo) QueryPage(ctx context.Context, q domain.TrialBalanceQuery) (domain.ReportQueryResponse, error) {
	if q.Drilldown != nil {
		return r.queryHierarchy(ctx, q)
	}

	// Flat mode: skip populating 85 extra map keys until we slice the requested page!
	rows, summary, err := r.filteredRows(ctx, q, nil, nil, false)
	if err != nil {
		return domain.ReportQueryResponse{}, err
	}

	return r.buildPaginatedRowResponse(q, "flat", nil, rows, summary), nil
}

func (r *MockTrialBalanceRepo) queryHierarchy(ctx context.Context, q domain.TrialBalanceQuery) (domain.ReportQueryResponse, error) {
	hierIDs := q.Drilldown.Hierarchies
	if len(hierIDs) == 0 {
		hierIDs = []string{"acct_ifrs_std"}
	}
	steps, err := r.hierarchies.ResolveSteps(hierIDs)
	if err != nil {
		return domain.ReportQueryResponse{}, err
	}
	path := q.Drilldown.Path
	if path == nil {
		path = []string{}
	}
	breadcrumbs := r.hierarchies.BuildBreadcrumbs(steps, path)

	// If path has reached the bottom of all selected hierarchies, return paginated leaf rows!
	if len(path) >= len(steps) {
		rows, summary, err := r.filteredRows(ctx, q, steps, path, false)
		if err != nil {
			return domain.ReportQueryResponse{}, err
		}
		meta := &domain.DrilldownMeta{
			Hierarchies:       hierIDs,
			Path:              path,
			CurrentLevelLabel: "Operational / Contract Detail Rows",
			Depth:             len(steps),
			IsLeafLevel:       true,
			Breadcrumbs:       breadcrumbs,
		}
		return r.buildPaginatedRowResponse(q, "hierarchy", meta, rows, summary), nil
	}

	// Otherwise, run targeted GROUP BY on steps[len(path)] over RBAC-filtered & path-filtered rows
	currentStep := steps[len(path)]
	hasNextStep := len(path)+1 < len(steps)
	var nextStep HierarchyStep
	if hasNextStep {
		nextStep = steps[len(path)+1]
	}

	ccy := r.currencyByEntity[q.EntityCode]
	if ccy == "" {
		ccy = "USD"
	}
	summary := domain.ReportSummary{Currency: ccy}

	type groupAccum struct {
		node         domain.HierarchyNode
		distinctNext map[string]struct{}
	}
	groups := make(map[string]*groupAccum)

	totalSynth := r.rowCountForType(q.ReportType)
	for i := 0; i < totalSynth; i++ {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return domain.ReportQueryResponse{}, err
			}
		}
		row := r.buildRow(q.EntityCode, q.FiscalPeriod, q.ReportType, i, false)
		if !matchesFilter(row, q) {
			continue
		}
		if len(path) > 0 && !r.hierarchies.MatchesPath(row, steps, path) {
			continue
		}

		summary.OpeningBalance += row.OpeningBalance
		summary.Debit += row.Debit
		summary.Credit += row.Credit
		summary.ClosingBalance += row.ClosingBalance

		code, label, sortOrder := r.hierarchies.EvaluateStep(row, currentStep)
		acc, ok := groups[code]
		if !ok {
			nodePath := make([]string, len(path)+1)
			copy(nodePath, path)
			nodePath[len(path)] = code
			acc = &groupAccum{
				node: domain.HierarchyNode{
					NodeID:       code,
					Code:         code,
					Label:        label,
					HierarchyID:  currentStep.HierarchyID,
					SegmentField: currentStep.SegmentField,
					LevelName:    currentStep.LevelLabel,
					Depth:        currentStep.GlobalDepth,
					Path:         nodePath,
					HasChildren:  true, // either next hierarchy level or leaf detail rows
					Currency:     ccy,
					SortOrder:    sortOrder,
				},
				distinctNext: make(map[string]struct{}),
			}
			groups[code] = acc
		}

		acc.node.OpeningBalance += row.OpeningBalance
		acc.node.Debit += row.Debit
		acc.node.Credit += row.Credit
		acc.node.ClosingBalance += row.ClosingBalance
		acc.node.LeafRowCount++
		if sortOrder < acc.node.SortOrder {
			acc.node.SortOrder = sortOrder
		}

		if hasNextStep {
			nextCode, _, _ := r.hierarchies.EvaluateStep(row, nextStep)
			acc.distinctNext[nextCode] = struct{}{}
		}
	}

	summary.OpeningBalance = round2(summary.OpeningBalance)
	summary.Debit = round2(summary.Debit)
	summary.Credit = round2(summary.Credit)
	summary.ClosingBalance = round2(summary.ClosingBalance)
	summary.Balanced = math.Abs(summary.Debit-summary.Credit) < 0.01

	allNodes := make([]domain.HierarchyNode, 0, len(groups))
	for _, acc := range groups {
		acc.node.OpeningBalance = round2(acc.node.OpeningBalance)
		acc.node.Debit = round2(acc.node.Debit)
		acc.node.Credit = round2(acc.node.Credit)
		acc.node.ClosingBalance = round2(acc.node.ClosingBalance)
		if hasNextStep {
			acc.node.ChildCount = len(acc.distinctNext)
		} else {
			acc.node.ChildCount = acc.node.LeafRowCount
		}
		allNodes = append(allNodes, acc.node)
	}

	SortHierarchyNodes(allNodes, q.SortBy, q.SortDir)

	totalNodes := len(allNodes)
	totalPages := 0
	if totalNodes > 0 {
		totalPages = (totalNodes + q.PageSize - 1) / q.PageSize
	}
	page := q.Page
	if page < 1 {
		page = 1
	}
	if totalPages > 0 && page > totalPages {
		page = totalPages
	}
	start := (page - 1) * q.PageSize
	if start > totalNodes {
		start = totalNodes
	}
	end := start + q.PageSize
	if end > totalNodes {
		end = totalNodes
	}
	pageNodes := make([]domain.HierarchyNode, end-start)
	copy(pageNodes, allNodes[start:end])

	prov := q.Provider
	if prov == "" {
		prov = domain.ProviderMock
	}

	return domain.ReportQueryResponse{
		EntityCode:   q.EntityCode,
		FiscalPeriod: q.FiscalPeriod,
		ReportType:   q.ReportType,
		Provider:     prov,
		Mode:         "hierarchy",
		Page:         page,
		PageSize:     q.PageSize,
		TotalRows:    totalNodes,
		TotalPages:   totalPages,
		Sort: domain.SortSpec{
			Field: q.SortBy,
			Dir:   q.SortDir,
		},
		Summary: summary,
		Drilldown: &domain.DrilldownMeta{
			Hierarchies:        hierIDs,
			Path:               path,
			CurrentHierarchyID: currentStep.HierarchyID,
			CurrentLevelLabel:  currentStep.LevelLabel,
			Depth:              currentStep.GlobalDepth,
			IsLeafLevel:        false,
			Breadcrumbs:        breadcrumbs,
		},
		Nodes: pageNodes,
		Rows:  []domain.TrialBalanceRow{},
	}, nil
}

func (r *MockTrialBalanceRepo) buildPaginatedRowResponse(
	q domain.TrialBalanceQuery,
	mode string,
	drillMeta *domain.DrilldownMeta,
	rows []domain.TrialBalanceRow,
	summary domain.ReportSummary,
) domain.ReportQueryResponse {
	totalRows := len(rows)
	totalPages := 0
	if totalRows > 0 {
		totalPages = (totalRows + q.PageSize - 1) / q.PageSize
	}

	page := q.Page
	if page < 1 {
		page = 1
	}
	if totalPages > 0 && page > totalPages {
		page = totalPages
	}

	start := (page - 1) * q.PageSize
	if start > totalRows {
		start = totalRows
	}
	end := start + q.PageSize
	if end > totalRows {
		end = totalRows
	}

	pageRows := make([]domain.TrialBalanceRow, end-start)
	copy(pageRows, rows[start:end])

	if q.ReportType == domain.ReportTypeWide100 {
		for idx := range pageRows {
			var rowNum int
			if n, _ := fmt.Sscanf(pageRows[idx].RowID[len(pageRows[idx].RowID)-7:], "%d", &rowNum); n == 1 && rowNum > 0 {
				pageRows[idx] = r.buildRow(q.EntityCode, q.FiscalPeriod, q.ReportType, rowNum-1, true)
			}
		}
	}

	prov := q.Provider
	if prov == "" {
		prov = domain.ProviderMock
	}

	return domain.ReportQueryResponse{
		EntityCode:   q.EntityCode,
		FiscalPeriod: q.FiscalPeriod,
		ReportType:   q.ReportType,
		Provider:     prov,
		Mode:         mode,
		Page:         page,
		PageSize:     q.PageSize,
		TotalRows:    totalRows,
		TotalPages:   totalPages,
		Sort: domain.SortSpec{
			Field: q.SortBy,
			Dir:   q.SortDir,
		},
		Summary:   summary,
		Drilldown: drillMeta,
		Rows:      pageRows,
	}
}

func (r *MockTrialBalanceRepo) StreamRows(ctx context.Context, q domain.TrialBalanceQuery, maxRows int, emit func(domain.TrialBalanceRow) error) error {
	var steps []HierarchyStep
	var path []string
	if q.Drilldown != nil && len(q.Drilldown.Path) > 0 {
		var err error
		steps, err = r.hierarchies.ResolveSteps(q.Drilldown.Hierarchies)
		if err != nil {
			return err
		}
		path = q.Drilldown.Path
	}

	// Stream row-by-row when unsorted, or sort first if explicit sortBy is requested.
	if q.SortBy == "" {
		totalSynth := r.rowCountForType(q.ReportType)
		emitted := 0
		for i := 0; i < totalSynth; i++ {
			if i%1024 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			row := r.buildRow(q.EntityCode, q.FiscalPeriod, q.ReportType, i, q.ReportType == domain.ReportTypeWide100)
			if !matchesFilter(row, q) {
				continue
			}
			if len(path) > 0 && !r.hierarchies.MatchesPath(row, steps, path) {
				continue
			}
			if err := emit(row); err != nil {
				return err
			}
			emitted++
			if maxRows > 0 && emitted >= maxRows {
				break
			}
		}
		return nil
	}

	rows, _, err := r.filteredRows(ctx, q, steps, path, false)
	if err != nil {
		return err
	}
	limit := len(rows)
	if maxRows > 0 && maxRows < limit {
		limit = maxRows
	}
	for i := 0; i < limit; i++ {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		row := rows[i]
		if q.ReportType == domain.ReportTypeWide100 {
			var rowNum int
			if n, _ := fmt.Sscanf(row.RowID[len(row.RowID)-7:], "%d", &rowNum); n == 1 && rowNum > 0 {
				row = r.buildRow(q.EntityCode, q.FiscalPeriod, q.ReportType, rowNum-1, true)
			}
		}
		if err := emit(row); err != nil {
			return err
		}
	}
	return nil
}

func sortRows(rows []domain.TrialBalanceRow, sortBy, sortDir string) {
	if sortBy == "" {
		return
	}
	desc := strings.EqualFold(sortDir, "desc")
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		var less bool
		switch sortBy {
		case "seg1Company":
			less = a.Seg1Company < b.Seg1Company
		case "seg2Account":
			less = a.Seg2Account < b.Seg2Account
		case "seg3CostCenter":
			less = a.Seg3CostCenter < b.Seg3CostCenter
		case "seg4Department":
			less = a.Seg4Department < b.Seg4Department
		case "seg5Product":
			less = a.Seg5Product < b.Seg5Product
		case "seg6Region":
			less = a.Seg6Region < b.Seg6Region
		case "seg7Intercompany":
			less = a.Seg7Intercompany < b.Seg7Intercompany
		case "seg8Project":
			less = a.Seg8Project < b.Seg8Project
		case "seg9ContractId":
			less = a.Seg9ContractID < b.Seg9ContractID
		case "seg10SubContract":
			less = a.Seg10SubContract < b.Seg10SubContract
		case "openingBalance":
			less = a.OpeningBalance < b.OpeningBalance
		case "debit":
			less = a.Debit < b.Debit
		case "credit":
			less = a.Credit < b.Credit
		case "closingBalance":
			less = a.ClosingBalance < b.ClosingBalance
		default:
			less = a.RowID < b.RowID
		}
		if desc {
			return !less
		}
		return less
	})
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
