package repository

import (
	"context"
	"fmt"
	"sort"

	"example.com/go-grid-api/internal/domain"
)

// HierarchyRepository abstracts Postgres segment_hierarchies + segment_hierarchy_bridge metadata.
type HierarchyRepository interface {
	ListHierarchies(ctx context.Context, segmentField string) ([]domain.HierarchyDefinition, error)
	GetHierarchy(ctx context.Context, id string) (domain.HierarchyDefinition, error)
	ResolveSteps(hierarchyIDs []string) ([]HierarchyStep, error)
	MatchesPath(row domain.TrialBalanceRow, steps []HierarchyStep, path []string) bool
	EvaluateStep(row domain.TrialBalanceRow, step HierarchyStep) (code string, label string, sortOrder int)
	BuildBreadcrumbs(steps []HierarchyStep, path []string) []domain.Breadcrumb
}

// HierarchyStep maps one flat drill-down depth to a specific hierarchy & level.
type HierarchyStep struct {
	GlobalDepth  int
	HierarchyID  string
	SegmentField string
	LevelDepth   int
	LevelKey     string
	LevelLabel   string
}

type bridgeEntry struct {
	codes     []string
	labels    []string
	sortOrder int
}

// InMemoryHierarchyRepo holds flattened bridge tables for:
//  1. acct_ifrs_std — HSBC-style IFRS Financial Statement hierarchy on seg2Account
//  2. cc_org_tree   — Organizational Division/Sub-Division rollup on seg3CostCenter
type InMemoryHierarchyRepo struct {
	defs       map[string]domain.HierarchyDefinition
	order      []string
	bridges    map[string]map[string]bridgeEntry // hierarchyID -> leafCode -> bridgeEntry
	labelIndex map[string]map[string]string      // hierarchyID -> nodeCode -> human label
}

func NewInMemoryHierarchyRepo() *InMemoryHierarchyRepo {
	acctDef := domain.HierarchyDefinition{
		ID:           "acct_ifrs_std",
		Name:         "IFRS Financial Statement (HSBC Style)",
		Description:  "Bank statement hierarchy: Financial Statement -> Section (Assets/Liabilities/Equity/Income/Expenses) -> Reporting Line -> Operational GL Account.",
		SegmentField: "seg2Account",
		Levels: []domain.HierarchyLevel{
			{Depth: 0, Key: "l0", Label: "Financial Statement"},
			{Depth: 1, Key: "l1", Label: "Statement Section"},
			{Depth: 2, Key: "l2", Label: "Reporting Line"},
			{Depth: 3, Key: "leaf", Label: "Operational GL Account"},
		},
	}

	ccDef := domain.HierarchyDefinition{
		ID:           "cc_org_tree",
		Name:         "Cost Center Organizational Rollup",
		Description:  "Management org tree: Banking Division -> Sub-Division -> Operational Cost Center.",
		SegmentField: "seg3CostCenter",
		Levels: []domain.HierarchyLevel{
			{Depth: 0, Key: "l0", Label: "Banking Division"},
			{Depth: 1, Key: "l1", Label: "Sub-Division"},
			{Depth: 2, Key: "leaf", Label: "Operational Cost Center"},
		},
	}

	// Flattened bridge rows for acct_ifrs_std (matches all 16 GL accounts in trialbalance.go)
	acctBridge := map[string]bridgeEntry{
		// Balance Sheet -> Assets
		"100100-Cash": {
			codes:     []string{"BS", "BS_ASSETS", "BS_CASH", "100100-Cash"},
			labels:    []string{"Balance Sheet", "Assets", "Cash & Balances at Central Banks", "100100-Cash"},
			sortOrder: 10,
		},
		"110200-AR-Trade": {
			codes:     []string{"BS", "BS_ASSETS", "BS_LOANS", "110200-AR-Trade"},
			labels:    []string{"Balance Sheet", "Assets", "Loans, Advances & Receivables", "110200-AR-Trade"},
			sortOrder: 20,
		},
		"120500-Prepaid": {
			codes:     []string{"BS", "BS_ASSETS", "BS_LOANS", "120500-Prepaid"},
			labels:    []string{"Balance Sheet", "Assets", "Loans, Advances & Receivables", "120500-Prepaid"},
			sortOrder: 21,
		},
		"150100-FixedAssets": {
			codes:     []string{"BS", "BS_ASSETS", "BS_FIXED", "150100-FixedAssets"},
			labels:    []string{"Balance Sheet", "Assets", "Property, Plant & Fixed Assets", "150100-FixedAssets"},
			sortOrder: 30,
		},
		// Balance Sheet -> Liabilities
		"200100-AP-Trade": {
			codes:     []string{"BS", "BS_LIAB", "BS_DEPOSITS", "200100-AP-Trade"},
			labels:    []string{"Balance Sheet", "Liabilities", "Customer Accounts & Payables", "200100-AP-Trade"},
			sortOrder: 40,
		},
		"230100-DeferredRev": {
			codes:     []string{"BS", "BS_LIAB", "BS_DEPOSITS", "230100-DeferredRev"},
			labels:    []string{"Balance Sheet", "Liabilities", "Customer Accounts & Payables", "230100-DeferredRev"},
			sortOrder: 41,
		},
		"210400-AccruedExp": {
			codes:     []string{"BS", "BS_LIAB", "BS_DEBT", "210400-AccruedExp"},
			labels:    []string{"Balance Sheet", "Liabilities", "Debt Securities & Accruals", "210400-AccruedExp"},
			sortOrder: 50,
		},
		"250000-DebtLT": {
			codes:     []string{"BS", "BS_LIAB", "BS_DEBT", "250000-DebtLT"},
			labels:    []string{"Balance Sheet", "Liabilities", "Debt Securities & Accruals", "250000-DebtLT"},
			sortOrder: 51,
		},
		// Balance Sheet -> Equity
		"300100-RetainedEarn": {
			codes:     []string{"BS", "BS_EQUITY", "BS_RETAINED", "300100-RetainedEarn"},
			labels:    []string{"Balance Sheet", "Equity", "Retained Earnings & Reserves", "300100-RetainedEarn"},
			sortOrder: 60,
		},
		// Income Statement -> Operating Income
		"400100-RevCore": {
			codes:     []string{"IS", "IS_INCOME", "IS_NII", "400100-RevCore"},
			labels:    []string{"Income Statement", "Operating Income", "Net Interest & Core Banking Income", "400100-RevCore"},
			sortOrder: 100,
		},
		"400200-RevAdvisory": {
			codes:     []string{"IS", "IS_INCOME", "IS_FEES", "400200-RevAdvisory"},
			labels:    []string{"Income Statement", "Operating Income", "Net Fee & Advisory Income", "400200-RevAdvisory"},
			sortOrder: 110,
		},
		"410100-RevFX": {
			codes:     []string{"IS", "IS_INCOME", "IS_TRADING", "410100-RevFX"},
			labels:    []string{"Income Statement", "Operating Income", "Net Trading & FX Income", "410100-RevFX"},
			sortOrder: 120,
		},
		// Income Statement -> Operating Expenses
		"500100-COGS": {
			codes:     []string{"IS", "IS_OPEX", "IS_COGS", "500100-COGS"},
			labels:    []string{"Income Statement", "Operating Expenses", "Direct Costs & COGS", "500100-COGS"},
			sortOrder: 130,
		},
		"610100-Payroll": {
			codes:     []string{"IS", "IS_OPEX", "IS_STAFF", "610100-Payroll"},
			labels:    []string{"Income Statement", "Operating Expenses", "Employee Compensation & Benefits", "610100-Payroll"},
			sortOrder: 140,
		},
		"620300-CloudInfra": {
			codes:     []string{"IS", "IS_OPEX", "IS_GNA", "620300-CloudInfra"},
			labels:    []string{"Income Statement", "Operating Expenses", "Technology & General Expenses", "620300-CloudInfra"},
			sortOrder: 150,
		},
		"640100-ProfFees": {
			codes:     []string{"IS", "IS_OPEX", "IS_GNA", "640100-ProfFees"},
			labels:    []string{"Income Statement", "Operating Expenses", "Technology & General Expenses", "640100-ProfFees"},
			sortOrder: 151,
		},
	}

	// Flattened bridge rows for cc_org_tree (matches all 8 cost centers in trialbalance.go)
	ccBridge := map[string]bridgeEntry{
		"CC100": {
			codes:     []string{"DIV_CIB", "SUB_FIN", "CC100"},
			labels:    []string{"Corporate & Institutional Banking", "Finance & Treasury", "CC100 — Group Treasury"},
			sortOrder: 10,
		},
		"CC110": {
			codes:     []string{"DIV_CIB", "SUB_FIN", "CC110"},
			labels:    []string{"Corporate & Institutional Banking", "Finance & Treasury", "CC110 — Regulatory Reporting"},
			sortOrder: 11,
		},
		"CC200": {
			codes:     []string{"DIV_CIB", "SUB_MKT", "CC200"},
			labels:    []string{"Corporate & Institutional Banking", "Global Markets & Commercial", "CC200 — Global Markets"},
			sortOrder: 20,
		},
		"CC215": {
			codes:     []string{"DIV_CIB", "SUB_MKT", "CC215"},
			labels:    []string{"Corporate & Institutional Banking", "Global Markets & Commercial", "CC215 — Commercial Lending"},
			sortOrder: 21,
		},
		"CC300": {
			codes:     []string{"DIV_WPB", "SUB_RET", "CC300"},
			labels:    []string{"Wealth & Personal Banking", "Retail & Cards", "CC300 — Retail Banking"},
			sortOrder: 30,
		},
		"CC410": {
			codes:     []string{"DIV_WPB", "SUB_RET", "CC410"},
			labels:    []string{"Wealth & Personal Banking", "Retail & Cards", "CC410 — Private Wealth"},
			sortOrder: 31,
		},
		"CC500": {
			codes:     []string{"DIV_OPS", "SUB_TECH", "CC500"},
			labels:    []string{"Group Operations & Technology", "Cloud & Risk Platform", "CC500 — Core Ledger Tech"},
			sortOrder: 40,
		},
		"CC620": {
			codes:     []string{"DIV_OPS", "SUB_TECH", "CC620"},
			labels:    []string{"Group Operations & Technology", "Cloud & Risk Platform", "CC620 — Enterprise Risk"},
			sortOrder: 41,
		},
	}

	repo := &InMemoryHierarchyRepo{
		defs: map[string]domain.HierarchyDefinition{
			acctDef.ID: acctDef,
			ccDef.ID:   ccDef,
		},
		order: []string{acctDef.ID, ccDef.ID},
		bridges: map[string]map[string]bridgeEntry{
			acctDef.ID: acctBridge,
			ccDef.ID:   ccBridge,
		},
		labelIndex: make(map[string]map[string]string),
	}

	// Pre-index node labels for fast breadcrumb resolution
	for hID, bMap := range repo.bridges {
		lbls := make(map[string]string)
		for _, entry := range bMap {
			for i := range entry.codes {
				lbls[entry.codes[i]] = entry.labels[i]
			}
		}
		repo.labelIndex[hID] = lbls
	}

	return repo
}

func (r *InMemoryHierarchyRepo) ListHierarchies(_ context.Context, segmentField string) ([]domain.HierarchyDefinition, error) {
	out := make([]domain.HierarchyDefinition, 0, len(r.order))
	for _, id := range r.order {
		def := r.defs[id]
		if segmentField != "" && def.SegmentField != segmentField {
			continue
		}
		out = append(out, def)
	}
	return out, nil
}

func (r *InMemoryHierarchyRepo) GetHierarchy(_ context.Context, id string) (domain.HierarchyDefinition, error) {
	def, ok := r.defs[id]
	if !ok {
		return domain.HierarchyDefinition{}, fmt.Errorf("unknown hierarchy %q", id)
	}
	return def, nil
}

// ResolveSteps flattens an ordered stack of hierarchy IDs (e.g. ["acct_ifrs_std", "cc_org_tree"])
// into a single linear list of drill-down depths.
func (r *InMemoryHierarchyRepo) ResolveSteps(hierarchyIDs []string) ([]HierarchyStep, error) {
	if len(hierarchyIDs) == 0 {
		hierarchyIDs = []string{"acct_ifrs_std"}
	}
	steps := make([]HierarchyStep, 0, 8)
	seen := make(map[string]bool)
	for _, id := range hierarchyIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		def, ok := r.defs[id]
		if !ok {
			return nil, fmt.Errorf("unknown hierarchy %q", id)
		}
		for _, lvl := range def.Levels {
			steps = append(steps, HierarchyStep{
				GlobalDepth:  len(steps),
				HierarchyID:  def.ID,
				SegmentField: def.SegmentField,
				LevelDepth:   lvl.Depth,
				LevelKey:     lvl.Key,
				LevelLabel:   lvl.Label,
			})
		}
	}
	return steps, nil
}

func segmentValueForRow(row domain.TrialBalanceRow, segmentField string) string {
	switch segmentField {
	case "seg1Company":
		return row.Seg1Company
	case "seg2Account":
		return row.Seg2Account
	case "seg3CostCenter":
		return row.Seg3CostCenter
	case "seg4Department":
		return row.Seg4Department
	case "seg5Product":
		return row.Seg5Product
	case "seg6Region":
		return row.Seg6Region
	case "seg7Intercompany":
		return row.Seg7Intercompany
	case "seg8Project":
		return row.Seg8Project
	default:
		return ""
	}
}

func (r *InMemoryHierarchyRepo) EvaluateStep(row domain.TrialBalanceRow, step HierarchyStep) (string, string, int) {
	leafVal := segmentValueForRow(row, step.SegmentField)
	if bMap, ok := r.bridges[step.HierarchyID]; ok {
		if entry, found := bMap[leafVal]; found && step.LevelDepth < len(entry.codes) {
			return entry.codes[step.LevelDepth], entry.labels[step.LevelDepth], entry.sortOrder
		}
	}
	if leafVal == "" {
		return "UNMAPPED", "Unmapped", 9999
	}
	return leafVal, leafVal, 9999
}

// MatchesPath returns true if row belongs to every ancestor node in path.
func (r *InMemoryHierarchyRepo) MatchesPath(row domain.TrialBalanceRow, steps []HierarchyStep, path []string) bool {
	for i, targetCode := range path {
		if i >= len(steps) {
			break
		}
		code, _, _ := r.EvaluateStep(row, steps[i])
		if code != targetCode {
			return false
		}
	}
	return true
}

func (r *InMemoryHierarchyRepo) BuildBreadcrumbs(steps []HierarchyStep, path []string) []domain.Breadcrumb {
	crumbs := make([]domain.Breadcrumb, 0, len(path))
	for i, code := range path {
		if i >= len(steps) {
			break
		}
		step := steps[i]
		label := code
		if lblMap, ok := r.labelIndex[step.HierarchyID]; ok {
			if l, found := lblMap[code]; found {
				label = l
			}
		}
		subPath := make([]string, i+1)
		copy(subPath, path[:i+1])
		crumbs = append(crumbs, domain.Breadcrumb{
			NodeID:      code,
			Code:        code,
			Label:       label,
			HierarchyID: step.HierarchyID,
			LevelLabel:  step.LevelLabel,
			Path:        subPath,
		})
	}
	return crumbs
}

// SortHierarchyNodes orders aggregated pivot nodes by explicit user sort or
// authentic statement sortOrder (e.g., Balance Sheet before Income Statement;
// Assets -> Liabilities -> Equity).
func SortHierarchyNodes(nodes []domain.HierarchyNode, sortBy, sortDir string) {
	desc := sortDir == "desc"
	sort.SliceStable(nodes, func(i, j int) bool {
		a, b := nodes[i], nodes[j]
		switch sortBy {
		case "label", "code":
			less := a.Label < b.Label
			if desc {
				return !less
			}
			return less
		case "openingBalance":
			less := a.OpeningBalance < b.OpeningBalance
			if desc {
				return !less
			}
			return less
		case "debit":
			less := a.Debit < b.Debit
			if desc {
				return !less
			}
			return less
		case "credit":
			less := a.Credit < b.Credit
			if desc {
				return !less
			}
			return less
		case "closingBalance":
			less := a.ClosingBalance < b.ClosingBalance
			if desc {
				return !less
			}
			return less
		case "leafRowCount":
			less := a.LeafRowCount < b.LeafRowCount
			if desc {
				return !less
			}
			return less
		default:
			if a.SortOrder != b.SortOrder {
				return a.SortOrder < b.SortOrder
			}
			return a.Label < b.Label
		}
	})
}
