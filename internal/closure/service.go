package closure

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

const maxReasonLen = 500

// Repository defines the persistence operations required by the closure service.
type Repository interface {
	Create(ctx context.Context, c domain.Closure) (domain.Closure, error)
	ListByCampus(ctx context.Context, campusID string) ([]domain.Closure, error)
	Delete(ctx context.Context, campusID, id string) error
}

// OnChangedFunc is an optional hook invoked when a closure is created or deleted
// so downstream modules (M5 SSE/webhooks) can react without coupling closure to realtime.
type OnChangedFunc func(ctx context.Context, campusID string, action string, c *domain.Closure)

// CreateInput holds validated parameters to create an administrative closure.
type CreateInput struct {
	ScopeType  domain.ClosureScope
	TargetCode string
	StartsAt   time.Time
	EndsAt     time.Time
	Reason     string
	CreatedBy  string
}

// Service implements administrative closure validation and persistence.
type Service struct {
	repo      Repository
	onChanged OnChangedFunc
}

// NewService constructs a closure Service.
func NewService(repo Repository, onChanged OnChangedFunc) *Service {
	return &Service{repo: repo, onChanged: onChanged}
}

// Create validates input and persists a non-overlapping closure for campusID.
func (s *Service) Create(ctx context.Context, campusID string, in CreateInput) (domain.Closure, error) {
	scope := domain.ClosureScope(strings.ToLower(strings.TrimSpace(string(in.ScopeType))))
	if scope != domain.ClosureScopeRoom && scope != domain.ClosureScopeBuilding {
		return domain.Closure{}, fmt.Errorf("%w: scope_type must be room or building", domain.ErrInvalidPeriod)
	}

	target := strings.TrimSpace(in.TargetCode)
	if target == "" {
		return domain.Closure{}, fmt.Errorf("%w: target_code is required", domain.ErrInvalidPeriod)
	}

	if in.StartsAt.IsZero() || in.EndsAt.IsZero() || !in.EndsAt.After(in.StartsAt) {
		return domain.Closure{}, fmt.Errorf("%w: ends_at must be strictly after starts_at", domain.ErrInvalidPeriod)
	}

	reason := strings.TrimSpace(in.Reason)
	if len(reason) > maxReasonLen {
		return domain.Closure{}, fmt.Errorf("%w: reason exceeds %d characters", domain.ErrInvalidPeriod, maxReasonLen)
	}

	createdBy := strings.TrimSpace(in.CreatedBy)
	if createdBy == "" {
		createdBy = "admin"
	}

	created, err := s.repo.Create(ctx, domain.Closure{
		CampusID:   campusID,
		ScopeType:  scope,
		TargetCode: target,
		StartsAt:   in.StartsAt.UTC(),
		EndsAt:     in.EndsAt.UTC(),
		Reason:     reason,
		CreatedBy:  createdBy,
	})
	if err != nil {
		return domain.Closure{}, err
	}

	if s.onChanged != nil {
		cCopy := created
		s.onChanged(ctx, campusID, "created", &cCopy)
	}
	return created, nil
}

// List returns all administrative closures for campusID.
func (s *Service) List(ctx context.Context, campusID string) ([]domain.Closure, error) {
	return s.repo.ListByCampus(ctx, campusID)
}

// Delete removes a closure belonging to campusID.
func (s *Service) Delete(ctx context.Context, campusID, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: closure id is required", domain.ErrInvalidPeriod)
	}
	if err := s.repo.Delete(ctx, campusID, id); err != nil {
		return err
	}
	if s.onChanged != nil {
		s.onChanged(ctx, campusID, "deleted", &domain.Closure{ID: id, CampusID: campusID})
	}
	return nil
}
