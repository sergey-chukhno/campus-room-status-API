package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sergey-chukhno/campus-room-status-API/internal/config"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// CampusRepository persists campuses and their Google Workspace configurations.
type CampusRepository struct {
	pool *pgxpool.Pool
}

// NewCampusRepository creates a CampusRepository backed by pool.
func NewCampusRepository(pool *pgxpool.Pool) *CampusRepository {
	return &CampusRepository{pool: pool}
}

// Create inserts a new campus and returns the persisted record.
func (r *CampusRepository) Create(ctx context.Context, c domain.Campus) (domain.Campus, error) {
	if c.Timezone == "" {
		c.Timezone = "Europe/Paris"
	}

	const q = `
		INSERT INTO campuses (slug, name, timezone, is_default)
		VALUES ($1, $2, $3, $4)
		RETURNING id, slug, name, timezone, is_default, created_at, updated_at
	`

	var out domain.Campus
	err := r.pool.QueryRow(ctx, q, c.Slug, c.Name, c.Timezone, c.IsDefault).Scan(
		&out.ID, &out.Slug, &out.Name, &out.Timezone, &out.IsDefault, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.Campus{}, fmt.Errorf("insert campus %q: %w", c.Slug, err)
	}
	return out, nil
}

// GetBySlug retrieves a campus by its URL-safe slug.
func (r *CampusRepository) GetBySlug(ctx context.Context, slug string) (domain.Campus, error) {
	const q = `
		SELECT id, slug, name, timezone, is_default, created_at, updated_at
		FROM campuses
		WHERE slug = $1
	`

	var out domain.Campus
	err := r.pool.QueryRow(ctx, q, slug).Scan(
		&out.ID, &out.Slug, &out.Name, &out.Timezone, &out.IsDefault, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Campus{}, domain.ErrCampusNotFound
	}
	if err != nil {
		return domain.Campus{}, fmt.Errorf("get campus by slug %q: %w", slug, err)
	}
	return out, nil
}

// GetDefault retrieves the single default campus used when no campus parameter is specified.
func (r *CampusRepository) GetDefault(ctx context.Context) (domain.Campus, error) {
	const q = `
		SELECT id, slug, name, timezone, is_default, created_at, updated_at
		FROM campuses
		WHERE is_default = TRUE
		LIMIT 1
	`

	var out domain.Campus
	err := r.pool.QueryRow(ctx, q).Scan(
		&out.ID, &out.Slug, &out.Name, &out.Timezone, &out.IsDefault, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Campus{}, domain.ErrCampusNotFound
	}
	if err != nil {
		return domain.Campus{}, fmt.Errorf("get default campus: %w", err)
	}
	return out, nil
}

// List returns all campuses ordered with the default campus first, then by slug.
func (r *CampusRepository) List(ctx context.Context) ([]domain.Campus, error) {
	const q = `
		SELECT id, slug, name, timezone, is_default, created_at, updated_at
		FROM campuses
		ORDER BY is_default DESC, slug ASC
	`

	rows, err := r.pool.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list campuses: %w", err)
	}
	defer rows.Close()

	campuses := make([]domain.Campus, 0)
	for rows.Next() {
		var c domain.Campus
		if err := rows.Scan(&c.ID, &c.Slug, &c.Name, &c.Timezone, &c.IsDefault, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan campus: %w", err)
		}
		campuses = append(campuses, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate campuses: %w", err)
	}
	return campuses, nil
}

// UpsertWorkspaceConfig creates or updates the Google Workspace configuration for a campus.
func (r *CampusRepository) UpsertWorkspaceConfig(ctx context.Context, cfg domain.WorkspaceConfig) (domain.WorkspaceConfig, error) {
	const q = `
		INSERT INTO google_workspace_configs (
			campus_id, provider_mode, customer_id, domain,
			delegated_admin_email, credentials_ref,
			metadata_ttl_sec, events_ttl_sec, enabled
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (campus_id) DO UPDATE SET
			provider_mode         = EXCLUDED.provider_mode,
			customer_id           = EXCLUDED.customer_id,
			domain                = EXCLUDED.domain,
			delegated_admin_email = EXCLUDED.delegated_admin_email,
			credentials_ref       = EXCLUDED.credentials_ref,
			metadata_ttl_sec      = EXCLUDED.metadata_ttl_sec,
			events_ttl_sec        = EXCLUDED.events_ttl_sec,
			enabled               = EXCLUDED.enabled,
			updated_at            = NOW()
		RETURNING id, campus_id, provider_mode, customer_id, domain,
		          delegated_admin_email, credentials_ref,
		          metadata_ttl_sec, events_ttl_sec, enabled
	`

	var out domain.WorkspaceConfig
	var metaSec, eventsSec int
	err := r.pool.QueryRow(
		ctx, q,
		cfg.CampusID, cfg.ProviderMode, cfg.CustomerID, cfg.Domain,
		cfg.DelegatedAdminEmail, cfg.CredentialsRef,
		int(cfg.MetadataTTL.Seconds()), int(cfg.EventsTTL.Seconds()), cfg.Enabled,
	).Scan(
		&out.ID, &out.CampusID, &out.ProviderMode, &out.CustomerID, &out.Domain,
		&out.DelegatedAdminEmail, &out.CredentialsRef,
		&metaSec, &eventsSec, &out.Enabled,
	)
	if err != nil {
		return domain.WorkspaceConfig{}, fmt.Errorf("upsert workspace config for campus %s: %w", cfg.CampusID, err)
	}

	out.MetadataTTL = time.Duration(metaSec) * time.Second
	out.EventsTTL = time.Duration(eventsSec) * time.Second
	return out, nil
}

// GetWorkspaceConfig fetches the Google Workspace configuration for a campus.
func (r *CampusRepository) GetWorkspaceConfig(ctx context.Context, campusID string) (domain.WorkspaceConfig, error) {
	const q = `
		SELECT id, campus_id, provider_mode, customer_id, domain,
		       delegated_admin_email, credentials_ref,
		       metadata_ttl_sec, events_ttl_sec, enabled
		FROM google_workspace_configs
		WHERE campus_id = $1
	`

	var out domain.WorkspaceConfig
	var metaSec, eventsSec int
	err := r.pool.QueryRow(ctx, q, campusID).Scan(
		&out.ID, &out.CampusID, &out.ProviderMode, &out.CustomerID, &out.Domain,
		&out.DelegatedAdminEmail, &out.CredentialsRef,
		&metaSec, &eventsSec, &out.Enabled,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.WorkspaceConfig{}, domain.ErrCampusNotFound
	}
	if err != nil {
		return domain.WorkspaceConfig{}, fmt.Errorf("get workspace config for campus %s: %w", campusID, err)
	}

	out.MetadataTTL = time.Duration(metaSec) * time.Second
	out.EventsTTL = time.Duration(eventsSec) * time.Second
	return out, nil
}

// ListEnabledConfigs returns all enabled Google Workspace configurations across campuses.
func (r *CampusRepository) ListEnabledConfigs(ctx context.Context) ([]domain.WorkspaceConfig, error) {
	const q = `
		SELECT id, campus_id, provider_mode, customer_id, domain,
		       delegated_admin_email, credentials_ref,
		       metadata_ttl_sec, events_ttl_sec, enabled
		FROM google_workspace_configs
		WHERE enabled = TRUE
		ORDER BY created_at ASC
	`

	rows, err := r.pool.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list enabled workspace configs: %w", err)
	}
	defer rows.Close()

	configs := make([]domain.WorkspaceConfig, 0)
	for rows.Next() {
		var cfg domain.WorkspaceConfig
		var metaSec, eventsSec int
		if err := rows.Scan(
			&cfg.ID, &cfg.CampusID, &cfg.ProviderMode, &cfg.CustomerID, &cfg.Domain,
			&cfg.DelegatedAdminEmail, &cfg.CredentialsRef,
			&metaSec, &eventsSec, &cfg.Enabled,
		); err != nil {
			return nil, fmt.Errorf("scan workspace config: %w", err)
		}
		cfg.MetadataTTL = time.Duration(metaSec) * time.Second
		cfg.EventsTTL = time.Duration(eventsSec) * time.Second
		configs = append(configs, cfg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate workspace configs: %w", err)
	}
	return configs, nil
}

// EnsureDefaultCampus guarantees a default campus and workspace config exist on first boot.
// If a default campus already exists, it is returned untouched.
func (r *CampusRepository) EnsureDefaultCampus(ctx context.Context, appCfg config.Config) (domain.Campus, domain.WorkspaceConfig, error) {
	existing, err := r.GetDefault(ctx)
	if err == nil {
		wsCfg, wsErr := r.GetWorkspaceConfig(ctx, existing.ID)
		if wsErr == nil {
			return existing, wsCfg, nil
		}
		if !errors.Is(wsErr, domain.ErrCampusNotFound) {
			return domain.Campus{}, domain.WorkspaceConfig{}, wsErr
		}
		// Self-heal if a default campus exists without a workspace config row.
		healed, healErr := r.UpsertWorkspaceConfig(ctx, domain.WorkspaceConfig{
			CampusID:            existing.ID,
			ProviderMode:        string(appCfg.GoogleProviderMode),
			CustomerID:          appCfg.GoogleCustomerID,
			DelegatedAdminEmail: appCfg.GoogleDelegatedAdminEmail,
			CredentialsRef:      appCfg.GoogleCredentialsPath,
			MetadataTTL:         appCfg.CacheMetadataTTL,
			EventsTTL:           appCfg.CacheEventsTTL,
			Enabled:             true,
		})
		if healErr != nil {
			return domain.Campus{}, domain.WorkspaceConfig{}, healErr
		}
		return existing, healed, nil
	}
	if !errors.Is(err, domain.ErrCampusNotFound) {
		return domain.Campus{}, domain.WorkspaceConfig{}, err
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return domain.Campus{}, domain.WorkspaceConfig{}, fmt.Errorf("begin default campus tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const insertCampus = `
		INSERT INTO campuses (slug, name, timezone, is_default)
		VALUES ('default', 'Default Campus', 'Europe/Paris', TRUE)
		RETURNING id, slug, name, timezone, is_default, created_at, updated_at
	`
	var campus domain.Campus
	if err := tx.QueryRow(ctx, insertCampus).Scan(
		&campus.ID, &campus.Slug, &campus.Name, &campus.Timezone, &campus.IsDefault,
		&campus.CreatedAt, &campus.UpdatedAt,
	); err != nil {
		return domain.Campus{}, domain.WorkspaceConfig{}, fmt.Errorf("insert default campus: %w", err)
	}

	const insertWS = `
		INSERT INTO google_workspace_configs (
			campus_id, provider_mode, customer_id, delegated_admin_email,
			credentials_ref, metadata_ttl_sec, events_ttl_sec, enabled
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, TRUE)
		RETURNING id, campus_id, provider_mode, customer_id, domain,
		          delegated_admin_email, credentials_ref,
		          metadata_ttl_sec, events_ttl_sec, enabled
	`
	var ws domain.WorkspaceConfig
	var metaSec, eventsSec int
	if err := tx.QueryRow(
		ctx, insertWS,
		campus.ID, string(appCfg.GoogleProviderMode), appCfg.GoogleCustomerID,
		appCfg.GoogleDelegatedAdminEmail, appCfg.GoogleCredentialsPath,
		int(appCfg.CacheMetadataTTL.Seconds()), int(appCfg.CacheEventsTTL.Seconds()),
	).Scan(
		&ws.ID, &ws.CampusID, &ws.ProviderMode, &ws.CustomerID, &ws.Domain,
		&ws.DelegatedAdminEmail, &ws.CredentialsRef,
		&metaSec, &eventsSec, &ws.Enabled,
	); err != nil {
		return domain.Campus{}, domain.WorkspaceConfig{}, fmt.Errorf("insert default workspace config: %w", err)
	}
	ws.MetadataTTL = time.Duration(metaSec) * time.Second
	ws.EventsTTL = time.Duration(eventsSec) * time.Second

	if err := tx.Commit(ctx); err != nil {
		return domain.Campus{}, domain.WorkspaceConfig{}, fmt.Errorf("commit default campus tx: %w", err)
	}

	return campus, ws, nil
}
