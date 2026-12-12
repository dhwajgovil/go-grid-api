package exportsvc

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"

	"example.com/go-grid-api/internal/domain"
)

// WriteCSV streams rows in constant O(1) memory into any io.Writer (HTTP response
// or S3 multipart stream), supporting both standard 8/10-segment fields and up to
// 100 dynamic columns in row.Extra. Returns total data rows written.
func WriteCSV(w io.Writer, cols []domain.ColumnConfig, streamFn func(emit func(domain.TrialBalanceRow) error) error) (int64, error) {
	// Keep only visible columns in the user's configured layout order.
	visibleCols := make([]domain.ColumnConfig, 0, len(cols))
	for _, c := range cols {
		if !c.Hide {
			visibleCols = append(visibleCols, c)
		}
	}

	// UTF-8 BOM for seamless Excel opening of exported CSVs.
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return 0, err
	}

	cw := csv.NewWriter(w)
	headers := make([]string, len(visibleCols))
	for i, c := range visibleCols {
		headers[i] = c.HeaderName
	}
	if err := cw.Write(headers); err != nil {
		return 0, err
	}

	var rowCount int64
	record := make([]string, len(visibleCols))

	err := streamFn(func(row domain.TrialBalanceRow) error {
		for i, col := range visibleCols {
			val := cellString(row, col.Field)
			if col.Type != "currency" && col.Type != "number" {
				val = sanitizeFormula(val)
			}
			record[i] = val
		}
		if err := cw.Write(record); err != nil {
			return err
		}
		rowCount++
		return nil
	})
	cw.Flush()
	if err != nil {
		return rowCount, err
	}
	if err := cw.Error(); err != nil {
		return rowCount, err
	}
	return rowCount, nil
}

func cellString(row domain.TrialBalanceRow, field string) string {
	switch field {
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
	case "seg9ContractId":
		return row.Seg9ContractID
	case "seg10SubContract":
		return row.Seg10SubContract
	case "currency":
		return row.Currency
	case "openingBalance":
		return strconv.FormatFloat(row.OpeningBalance, 'f', 2, 64)
	case "debit":
		return strconv.FormatFloat(row.Debit, 'f', 2, 64)
	case "credit":
		return strconv.FormatFloat(row.Credit, 'f', 2, 64)
	case "closingBalance":
		return strconv.FormatFloat(row.ClosingBalance, 'f', 2, 64)
	default:
		if row.Extra != nil {
			if v, ok := row.Extra[field]; ok && v != nil {
				switch tv := v.(type) {
				case float64:
					return strconv.FormatFloat(tv, 'f', 2, 64)
				case string:
					return tv
				default:
					return fmt.Sprintf("%v", tv)
				}
			}
		}
		return ""
	}
}

func sanitizeFormula(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@':
		return "'" + s
	default:
		return s
	}
}
