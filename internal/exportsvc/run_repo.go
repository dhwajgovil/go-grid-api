package exportsvc

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"example.com/go-grid-api/internal/domain"
)

// RunRepository abstracts Postgres persistence for the report_runs table.
type RunRepository interface {
	Create(ctx context.Context, run domain.ReportRun) error
	Get(ctx context.Context, runID string) (domain.ReportRun, error)
	Update(ctx context.Context, run domain.ReportRun) error
	Delete(ctx context.Context, runID string) error
	FindByIdempotency(ctx context.Context, reportID, reportingDate, key string) (domain.ReportRun, bool, error)
	ListForUser(ctx context.Context, user domain.UserProfile, reportID string, status domain.ReportRunStatus, reportingDate string) ([]domain.ReportRun, error)
	ListAll(ctx context.Context) ([]domain.ReportRun, error)
}

type InMemoryRunRepo struct {
	mu   sync.RWMutex
	runs map[string]domain.ReportRun
}

func NewInMemoryRunRepo() *InMemoryRunRepo {
	return &InMemoryRunRepo{
		runs: make(map[string]domain.ReportRun),
	}
}

func (r *InMemoryRunRepo) Create(_ context.Context, run domain.ReportRun) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.runs[run.RunID]; exists {
		return fmt.Errorf("run %q already exists", run.RunID)
	}
	r.runs[run.RunID] = cloneRun(run)
	return nil
}

func (r *InMemoryRunRepo) Get(_ context.Context, runID string) (domain.ReportRun, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	run, ok := r.runs[runID]
	if !ok {
		return domain.ReportRun{}, fmt.Errorf("report run %q not found", runID)
	}
	return cloneRun(run), nil
}

func (r *InMemoryRunRepo) Update(_ context.Context, run domain.ReportRun) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.runs[run.RunID]; !ok {
		return fmt.Errorf("report run %q not found", run.RunID)
	}
	r.runs[run.RunID] = cloneRun(run)
	return nil
}

func (r *InMemoryRunRepo) Delete(_ context.Context, runID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, runID)
	return nil
}

func (r *InMemoryRunRepo) FindByIdempotency(_ context.Context, reportID, reportingDate, key string) (domain.ReportRun, bool, error) {
	if key == "" {
		return domain.ReportRun{}, false, nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, run := range r.runs {
		if run.ReportID == reportID && run.ReportingDate == reportingDate && run.IdempotencyKey == key {
			return cloneRun(run), true, nil
		}
	}
	return domain.ReportRun{}, false, nil
}

func (r *InMemoryRunRepo) ListForUser(_ context.Context, user domain.UserProfile, reportID string, status domain.ReportRunStatus, reportingDate string) ([]domain.ReportRun, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.ReportRun, 0, len(r.runs))
	for _, run := range r.runs {
		if user.Role != "admin" && run.OwnerUserID != user.UserID {
			continue
		}
		if reportID != "" && run.ReportID != reportID {
			continue
		}
		if status != "" && run.Status != status {
			continue
		}
		if reportingDate != "" && run.ReportingDate != reportingDate {
			continue
		}
		out = append(out, cloneRun(run))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (r *InMemoryRunRepo) ListAll(_ context.Context) ([]domain.ReportRun, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.ReportRun, 0, len(r.runs))
	for _, run := range r.runs {
		out = append(out, cloneRun(run))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func cloneRun(run domain.ReportRun) domain.ReportRun {
	if len(run.Columns) > 0 {
		cols := make([]domain.ColumnConfig, len(run.Columns))
		copy(cols, run.Columns)
		run.Columns = cols
	}
	if run.StartedAt != nil {
		t := *run.StartedAt
		run.StartedAt = &t
	}
	if run.CompletedAt != nil {
		t := *run.CompletedAt
		run.CompletedAt = &t
	}
	if run.ExpiresAt != nil {
		t := *run.ExpiresAt
		run.ExpiresAt = &t
	}
	return run
}
