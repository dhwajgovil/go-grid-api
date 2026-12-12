package httpapi

import (
	"fmt"
	"net/http"

	"example.com/go-grid-api/internal/domain"
	"example.com/go-grid-api/internal/exportsvc"
)

// streamCSV writes rows directly to the HTTP response for synchronous page/quick CSV downloads.
func streamCSV(w http.ResponseWriter, filename string, cols []domain.ColumnConfig, streamFn func(emit func(domain.TrialBalanceRow) error) error) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	_, err := exportsvc.WriteCSV(w, cols, streamFn)
	return err
}
