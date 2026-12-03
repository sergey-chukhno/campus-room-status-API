package storage

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sergey-chukhno/campus-room-status-API/internal/config"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

func setupTestDB(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := RunMigrations(ctx, dsn); err != nil {
		t.Fatalf("run migrations: %v", err)
	}

	pool, err := NewPool(ctx, dsn)
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	t.Cleanup(pool.Close)

	// Clean all domain tables before each test for deterministic isolation.
	if _, err := pool.Exec(ctx, `TRUNCATE TABLE campuses CASCADE`); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}

	return pool, dsn
}

func strPtr(s string) *string { return &s }

func TestMigrations_UpDownUp(t *testing.T) {
	_, dsn := setupTestDB(t)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := RollbackAllMigrations(ctx, dsn); err != nil {
		t.Fatalf("rollback migrations: %v", err)
	}
	if err := RunMigrations(ctx, dsn); err != nil {
		t.Fatalf("re-apply migrations: %v", err)
	}
}

func TestCampusRepository_CRUDAndSingleDefault(t *testing.T) {
	pool, _ := setupTestDB(t)
	repo := NewCampusRepository(pool)
	ctx := context.Background()

	marseille, err := repo.Create(ctx, domain.Campus{
		Slug:      "marseille",
		Name:      "Campus Marseille",
		Timezone:  "Europe/Paris",
		IsDefault: true,
	})
	if err != nil {
		t.Fatalf("create marseille: %v", err)
	}
	if marseille.ID == "" {
		t.Fatal("expected generated UUID for campus ID")
	}

	paris, err := repo.Create(ctx, domain.Campus{
		Slug:      "paris",
		Name:      "Campus Paris",
		Timezone:  "Europe/Paris",
		IsDefault: false,
	})
	if err != nil {
		t.Fatalf("create paris: %v", err)
	}

	// Verify second default campus is rejected by partial unique index.
	if _, err := repo.Create(ctx, domain.Campus{
		Slug:      "cannes",
		Name:      "Campus Cannes",
		Timezone:  "Europe/Paris",
		IsDefault: true,
	}); err == nil {
		t.Fatal("expected error creating a second default campus, got nil")
	}

	def, err := repo.GetDefault(ctx)
	if err != nil {
		t.Fatalf("get default: %v", err)
	}
	if def.ID != marseille.ID {
		t.Errorf("GetDefault().ID = %s, want %s", def.ID, marseille.ID)
	}

	gotParis, err := repo.GetBySlug(ctx, "paris")
	if err != nil {
		t.Fatalf("get by slug: %v", err)
	}
	if gotParis.ID != paris.ID {
		t.Errorf("GetBySlug(paris).ID = %s, want %s", gotParis.ID, paris.ID)
	}

	if _, err := repo.GetBySlug(ctx, "unknown"); !errors.Is(err, domain.ErrCampusNotFound) {
		t.Errorf("GetBySlug(unknown) error = %v, want domain.ErrCampusNotFound", err)
	}

	list, err := repo.List(ctx)
	if err != nil {
		t.Fatalf("list campuses: %v", err)
	}
	if len(list) != 2 || list[0].Slug != "marseille" || list[1].Slug != "paris" {
		t.Errorf("List() = %#v, want [marseille, paris]", list)
	}
}

func TestCampusRepository_WorkspaceConfigAndTTLConstraints(t *testing.T) {
	pool, _ := setupTestDB(t)
	repo := NewCampusRepository(pool)
	ctx := context.Background()

	campus, err := repo.Create(ctx, domain.Campus{
		Slug:      "marseille",
		Name:      "Campus Marseille",
		Timezone:  "Europe/Paris",
		IsDefault: true,
	})
	if err != nil {
		t.Fatalf("create campus: %v", err)
	}

	ws, err := repo.UpsertWorkspaceConfig(ctx, domain.WorkspaceConfig{
		CampusID:            campus.ID,
		ProviderMode:        "hybrid",
		CustomerID:          "my_customer",
		Domain:              "laplateforme.io",
		DelegatedAdminEmail: "admin@laplateforme.io",
		CredentialsRef:      "GOOGLE_CREDS_MARSEILLE",
		MetadataTTL:         60 * time.Minute,
		EventsTTL:           2 * time.Minute,
		Enabled:             true,
	})
	if err != nil {
		t.Fatalf("upsert workspace config: %v", err)
	}
	if ws.MetadataTTL != 60*time.Minute || ws.EventsTTL != 2*time.Minute {
		t.Errorf("unexpected TTLs: meta=%s events=%s", ws.MetadataTTL, ws.EventsTTL)
	}

	// Update via upsert.
	ws.EventsTTL = 3 * time.Minute
	ws.ProviderMode = "google"
	updated, err := repo.UpsertWorkspaceConfig(ctx, ws)
	if err != nil {
		t.Fatalf("update workspace config: %v", err)
	}
	if updated.EventsTTL != 3*time.Minute || updated.ProviderMode != "google" {
		t.Errorf("updated config mismatch: %#v", updated)
	}

	// DB CHECK constraint must reject metadata TTL < 1h.
	badMeta := updated
	badMeta.MetadataTTL = 30 * time.Minute
	if _, err := repo.UpsertWorkspaceConfig(ctx, badMeta); err == nil {
		t.Fatal("expected DB CHECK error for metadata_ttl_sec < 3600")
	}

	// DB CHECK constraint must reject events TTL > 5m.
	badEvents := updated
	badEvents.EventsTTL = 10 * time.Minute
	if _, err := repo.UpsertWorkspaceConfig(ctx, badEvents); err == nil {
		t.Fatal("expected DB CHECK error for events_ttl_sec > 300")
	}

	enabled, err := repo.ListEnabledConfigs(ctx)
	if err != nil {
		t.Fatalf("list enabled configs: %v", err)
	}
	if len(enabled) != 1 || enabled[0].CampusID != campus.ID {
		t.Errorf("ListEnabledConfigs() = %#v, want 1 config for %s", enabled, campus.ID)
	}
}

func TestCampusRepository_EnsureDefaultCampus_Idempotent(t *testing.T) {
	pool, _ := setupTestDB(t)
	repo := NewCampusRepository(pool)
	ctx := context.Background()

	appCfg := config.Config{
		GoogleProviderMode: config.ProviderModeFake,
		GoogleCustomerID:   "my_customer",
		CacheMetadataTTL:   60 * time.Minute,
		CacheEventsTTL:     2 * time.Minute,
	}

	c1, ws1, err := repo.EnsureDefaultCampus(ctx, appCfg)
	if err != nil {
		t.Fatalf("first EnsureDefaultCampus: %v", err)
	}
	c2, ws2, err := repo.EnsureDefaultCampus(ctx, appCfg)
	if err != nil {
		t.Fatalf("second EnsureDefaultCampus: %v", err)
	}
	if c1.ID != c2.ID || ws1.ID != ws2.ID {
		t.Errorf("EnsureDefaultCampus not idempotent: (%s,%s) vs (%s,%s)", c1.ID, ws1.ID, c2.ID, ws2.ID)
	}
}

func TestOverrideRepository_CampusIsolation(t *testing.T) {
	pool, _ := setupTestDB(t)
	campusRepo := NewCampusRepository(pool)
	overrideRepo := NewOverrideRepository(pool)
	ctx := context.Background()

	campusA, err := campusRepo.Create(ctx, domain.Campus{Slug: "campus-a", Name: "Campus A", IsDefault: true})
	if err != nil {
		t.Fatalf("create campus A: %v", err)
	}
	campusB, err := campusRepo.Create(ctx, domain.Campus{Slug: "campus-b", Name: "Campus B", IsDefault: false})
	if err != nil {
		t.Fatalf("create campus B: %v", err)
	}

	ovA, err := overrideRepo.Upsert(ctx, domain.MetadataOverride{
		CampusID:     campusA.ID,
		EntityType:   domain.OverrideEntityRoom,
		ExternalKey:  "amphi-a@school.edu",
		CodeOverride: strPtr("AMPHI-A"),
		TypeOverride: strPtr("Cours magistral"),
	})
	if err != nil {
		t.Fatalf("upsert override A: %v", err)
	}

	_, err = overrideRepo.Upsert(ctx, domain.MetadataOverride{
		CampusID:        campusB.ID,
		EntityType:      domain.OverrideEntityBuilding,
		ExternalKey:     "bldg-1",
		AddressOverride: strPtr("10 rue de l'Innovation"),
		FloorsOverride:  []string{"RDC", "1", "2"},
	})
	if err != nil {
		t.Fatalf("upsert override B: %v", err)
	}

	// Update override A via upsert.
	ovAUpdated, err := overrideRepo.Upsert(ctx, domain.MetadataOverride{
		CampusID:     campusA.ID,
		EntityType:   domain.OverrideEntityRoom,
		ExternalKey:  "amphi-a@school.edu",
		CodeOverride: strPtr("AMPHI-A1"),
		TypeOverride: strPtr("TP"),
	})
	if err != nil {
		t.Fatalf("update override A: %v", err)
	}
	if ovAUpdated.ID != ovA.ID || *ovAUpdated.CodeOverride != "AMPHI-A1" {
		t.Errorf("unexpected updated override: %#v", ovAUpdated)
	}

	// Campus B cannot delete Campus A's override.
	if err := overrideRepo.Delete(ctx, campusB.ID, ovA.ID); err != nil {
		t.Fatalf("cross-campus delete: %v", err)
	}

	listA, err := overrideRepo.ListByCampus(ctx, campusA.ID)
	if err != nil {
		t.Fatalf("list A: %v", err)
	}
	if len(listA) != 1 || listA[0].ID != ovA.ID {
		t.Errorf("expected Campus A override to remain intact, got %#v", listA)
	}

	listB, err := overrideRepo.ListByCampus(ctx, campusB.ID)
	if err != nil {
		t.Fatalf("list B: %v", err)
	}
	if len(listB) != 1 || len(listB[0].FloorsOverride) != 3 {
		t.Errorf("expected 1 override with 3 floors for Campus B, got %#v", listB)
	}

	// Campus A deletes its own override.
	if err := overrideRepo.Delete(ctx, campusA.ID, ovA.ID); err != nil {
		t.Fatalf("delete A: %v", err)
	}
	listAAfter, err := overrideRepo.ListByCampus(ctx, campusA.ID)
	if err != nil {
		t.Fatalf("list A after delete: %v", err)
	}
	if len(listAAfter) != 0 {
		t.Errorf("expected 0 overrides for Campus A after delete, got %d", len(listAAfter))
	}
}
