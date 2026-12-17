package domain

// HierarchyLevel describes one tier of a chart-segment hierarchy.
type HierarchyLevel struct {
	Depth int    `json:"depth"`
	Key   string `json:"key"`   // "l0" | "l1" | "l2" | "leaf"
	Label string `json:"label"` // e.g. "Financial Statement", "Statement Section", "Reporting Line", "Operational GL Account"
}

// HierarchyDefinition describes a named hierarchy attached to a Chart of Accounts segment.
type HierarchyDefinition struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Description  string           `json:"description"`
	SegmentField string           `json:"segmentField"` // e.g. "seg2Account", "seg3CostCenter"
	Levels       []HierarchyLevel `json:"levels"`
}

// DrilldownConfig persists a user's preferred hierarchy stack on a ReportConfig.
type DrilldownConfig struct {
	Enabled     bool     `json:"enabled"`
	Hierarchies []string `json:"hierarchies,omitempty"` // ordered stack e.g. ["acct_ifrs_std", "cc_org_tree"]
}

// DrilldownRequest specifies the hierarchy stack and current expansion path
// for POST /api/v1/reports/{reportId}/query (or scoped S3 export via /runs).
type DrilldownRequest struct {
	Hierarchies []string `json:"hierarchies"` // e.g. ["acct_ifrs_std"] or ["acct_ifrs_std", "cc_org_tree"]
	Path        []string `json:"path"`        // e.g. [] for root, ["BS", "BS_ASSETS"] for Reporting Lines under Assets
}

// Breadcrumb identifies one ancestor node in the current drill-down path.
type Breadcrumb struct {
	NodeID      string   `json:"nodeId"`
	Code        string   `json:"code"`
	Label       string   `json:"label"`
	HierarchyID string   `json:"hierarchyId"`
	LevelLabel  string   `json:"levelLabel"`
	Path        []string `json:"path"`
}

// DrilldownMeta accompanies hierarchy-mode query responses.
type DrilldownMeta struct {
	Hierarchies        []string     `json:"hierarchies"`
	Path               []string     `json:"path"`
	CurrentHierarchyID string       `json:"currentHierarchyId,omitempty"`
	CurrentLevelLabel  string       `json:"currentLevelLabel"`
	Depth              int          `json:"depth"`
	IsLeafLevel        bool         `json:"isLeafLevel"`
	Breadcrumbs        []Breadcrumb `json:"breadcrumbs"`
}

// HierarchyNode represents a single aggregated pivot row returned when drilling down.
type HierarchyNode struct {
	NodeID         string   `json:"nodeId"`
	Code           string   `json:"code"`
	Label          string   `json:"label"`
	HierarchyID    string   `json:"hierarchyId"`
	SegmentField   string   `json:"segmentField"`
	LevelName      string   `json:"levelName"`
	Depth          int      `json:"depth"`
	Path           []string `json:"path"`
	HasChildren    bool     `json:"hasChildren"`
	ChildCount     int      `json:"childCount"`
	LeafRowCount   int      `json:"leafRowCount"`
	Currency       string   `json:"currency"`
	OpeningBalance float64  `json:"openingBalance"`
	Debit          float64  `json:"debit"`
	Credit         float64  `json:"credit"`
	ClosingBalance float64  `json:"closingBalance"`
	SortOrder      int      `json:"-"`
}
