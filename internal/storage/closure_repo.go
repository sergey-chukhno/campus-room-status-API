package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// ClosureRepository persists administrative room and building closures.
type ClosureRepository struct {
	pool *pgxpool.Pool
}

// NewClosureRepository creates a ClosureRepository backed by pool.
func NewClosureRepository(pool *pgxpool.Pool) *ClosureRepository {
	return &ClosureRepository{pool: pool}
}

// Create atomically checks for overlapping closures on the same (campus, scope_type, target_code)
// inside a PostgreSQL transaction using an advisory transaction lock, returning
// domain.ErrClosureOverlap if a conflict exists.
func (r *ClosureRepository) Create(ctx context.Context, c domain.Closure) (domain.Closure, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return domain.Closure{}, fmt.Errorf("begin closure tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	lockKey := fmt.Sprintf("closure:%s:%s:%s", c.CampusID, c.ScopeType, c.TargetCode)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, lockKey); err != nil {
		return domain.Closure{}, fmt.Errorf("acquire closure advisory lock: %w", err)
	}

	const checkOverlap = `
		SELECT EXISTS (
			SELECT 1
			FROM closures
			WHERE campus_id = $1
			  AND scope_type = $2
			  AND target_code = $3
			  AND starts_at < $5
			  AND ends_at > $4
		)
	`
	var overlaps bool
	if err := tx.QueryRow(ctx, checkOverlap, c.CampusID, string(c.ScopeType), c.TargetCode, c.StartsAt.UTC(), c.EndsAt.UTC()).Scan(&overlaps); err != nil {
		return domain.Closure{}, fmt.Errorf("check closure overlap: %w", err)
	}
	if overlaps {
		return domain.Closure{}, domain.ErrClosureOverlap
	}

	const insertQ = `
		INSERT INTO closures (campus_id, scope_type, target_code, starts_at, ends_at, reason, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, campus_id, scope_type, target_code, starts_at, ends_at, reason, created_by, created_at
	`
	var out domain.Closure
	var scope string
	if err := tx.QueryRow(
		ctx, insertQ,
		c.CampusID, string(c.ScopeType), c.TargetCode,
		c.StartsAt.UTC(), c.EndsAt.UTC(), c.Reason, c.CreatedBy,
	).Scan(
		&out.ID, &out.CampusID, &scope, &out.TargetCode,
		&out.StartsAt, &out.EndsAt, &out.Reason, &out.CreatedBy, &out.CreatedAt,
	); err != nil {
		return domain.Closure{}, fmt.Errorf("insert closure: %w", err)
	}
	out.ScopeType = domain.ClosureScope(scope)

	if err := tx.Commit(ctx); err != nil {
		return domain.Closure{}, fmt.Errorf("commit closure tx: %w", err)
	}
	return out, nil
}

// ListByCampus returns all closures scoped to campusID ordered by starts_at descending.
func (r *ClosureRepository) ListByCampus(ctx context.Context, campusID string) ([]domain.Closure, error) {
	const q = `
		SELECT id, campus_id, scope_type, target_code, starts_at, ends_at, reason, created_by, created_at
		FROM closures
		WHERE campus_id = $1
		ORDER BY starts_at DESC, created_at DESC
	`
	rows, err := r.pool.Query(ctx, q, campusID)
	if err != nil {
		return nil, fmt.Errorf("list closures for campus %s: %w", campusID, err)
	}
	defer rows.Close()

	return scanClosures(rows)
}

// ListOverlapping implements room.ClosureProvider, returning all closures for campusID
// overlapping the half-open interval [from, to).
func (r *ClosureRepository) ListOverlapping(ctx context.Context, campusID string, from, to time.Time) ([]domain.Closure, error) {
	const q = `
		SELECT id, campus_id, scope_type, target_code, starts_at, ends_at, reason, created_by, created_at
		FROM closures
		WHERE campus_id = $1
		  AND starts_at < $3
		  AND ends_at > $2
		ORDER BY starts_at ASC
	`
	rows, err := r.pool.Query(ctx, q, campusID, from.UTC(), to.UTC())
	if err != nil {
		return nil, fmt.Errorf("list overlapping closures for campus %s: %w", campusID, err)
	}
	defer rows.Close()

	return scanClosures(rows)
}

// Delete removes a closure only if it belongs to campusID.
func (r *ClosureRepository) Delete(ctx context.Context, campusID, id string) error {
	const q = `
		DELETE FROM closures
		WHERE campus_id = $1 AND id = $2
	`
	if _, err := r.pool.Exec(ctx, q, campusID, id); err != nil {
		return fmt.Errorf("delete closure %s: %w", id, err)
	}
	return nil
}

type closureRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func scanClosures(rows closureRows) ([]domain.Closure, error) {
	items := make([]domain.Closure, 0)
	for rows.Next() {
		var c domain.Closure
		var scope string
		if err := rows.Scan(
			&c.ID, &c.CampusID, &scope, &c.TargetCode,
			&c.StartsAt, &c.EndsAt, &c.Reason, &c.CreatedBy, &c.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan closure: %w", err)
		}
		c.ScopeType = domain.ClosureScope(scope)
		items = append(items, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate closures: %w", err)
	}
	return items, nil
}
