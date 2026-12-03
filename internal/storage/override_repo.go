package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// OverrideRepository persists optional per-campus building and room metadata overrides.
type OverrideRepository struct {
	pool *pgxpool.Pool
}

// NewOverrideRepository creates an OverrideRepository backed by pool.
func NewOverrideRepository(pool *pgxpool.Pool) *OverrideRepository {
	return &OverrideRepository{pool: pool}
}

// Upsert inserts or updates a metadata override keyed by (campus_id, entity_type, external_key).
func (r *OverrideRepository) Upsert(ctx context.Context, o domain.MetadataOverride) (domain.MetadataOverride, error) {
	const q = `
		INSERT INTO metadata_overrides (
			campus_id, entity_type, external_key,
			code_override, name_override, address_override, floors_override,
			building_code_override, floor_override, type_override
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (campus_id, entity_type, external_key) DO UPDATE SET
			code_override          = EXCLUDED.code_override,
			name_override          = EXCLUDED.name_override,
			address_override       = EXCLUDED.address_override,
			floors_override        = EXCLUDED.floors_override,
			building_code_override = EXCLUDED.building_code_override,
			floor_override         = EXCLUDED.floor_override,
			type_override          = EXCLUDED.type_override,
			updated_at             = NOW()
		RETURNING id, campus_id, entity_type, external_key,
		          code_override, name_override, address_override, floors_override,
		          building_code_override, floor_override, type_override,
		          created_at, updated_at
	`

	var out domain.MetadataOverride
	var entityType string
	err := r.pool.QueryRow(
		ctx, q,
		o.CampusID, string(o.EntityType), o.ExternalKey,
		o.CodeOverride, o.NameOverride, o.AddressOverride, o.FloorsOverride,
		o.BuildingCodeOverride, o.FloorOverride, o.TypeOverride,
	).Scan(
		&out.ID, &out.CampusID, &entityType, &out.ExternalKey,
		&out.CodeOverride, &out.NameOverride, &out.AddressOverride, &out.FloorsOverride,
		&out.BuildingCodeOverride, &out.FloorOverride, &out.TypeOverride,
		&out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.MetadataOverride{}, fmt.Errorf("upsert metadata override %q: %w", o.ExternalKey, err)
	}
	out.EntityType = domain.OverrideEntityType(entityType)
	return out, nil
}

// ListByCampus returns all metadata overrides scoped strictly to campusID.
func (r *OverrideRepository) ListByCampus(ctx context.Context, campusID string) ([]domain.MetadataOverride, error) {
	const q = `
		SELECT id, campus_id, entity_type, external_key,
		       code_override, name_override, address_override, floors_override,
		       building_code_override, floor_override, type_override,
		       created_at, updated_at
		FROM metadata_overrides
		WHERE campus_id = $1
		ORDER BY entity_type ASC, external_key ASC
	`

	rows, err := r.pool.Query(ctx, q, campusID)
	if err != nil {
		return nil, fmt.Errorf("list metadata overrides for campus %s: %w", campusID, err)
	}
	defer rows.Close()

	overrides := make([]domain.MetadataOverride, 0)
	for rows.Next() {
		var o domain.MetadataOverride
		var entityType string
		if err := rows.Scan(
			&o.ID, &o.CampusID, &entityType, &o.ExternalKey,
			&o.CodeOverride, &o.NameOverride, &o.AddressOverride, &o.FloorsOverride,
			&o.BuildingCodeOverride, &o.FloorOverride, &o.TypeOverride,
			&o.CreatedAt, &o.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan metadata override: %w", err)
		}
		o.EntityType = domain.OverrideEntityType(entityType)
		overrides = append(overrides, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate metadata overrides: %w", err)
	}
	return overrides, nil
}

// Delete removes a metadata override only if it belongs to campusID.
func (r *OverrideRepository) Delete(ctx context.Context, campusID, id string) error {
	const q = `
		DELETE FROM metadata_overrides
		WHERE campus_id = $1 AND id = $2
	`
	if _, err := r.pool.Exec(ctx, q, campusID, id); err != nil {
		return fmt.Errorf("delete metadata override %s: %w", id, err)
	}
	return nil
}
