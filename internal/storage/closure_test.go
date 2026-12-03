package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/config"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

func TestCampusRepository_EnsureDefaultCampus_HealsMissingWorkspaceConfig(t *testing.T) {
	pool, _ := setupTestDB(t)
	repo := NewCampusRepository(pool)
	ctx := context.Background()

	// Create a bare default campus with NO google_workspace_configs row.
	bare, err := repo.Create(ctx, domain.Campus{
		Slug:      "bare-default",
		Name:      "Bare Campus",
		Timezone:  "Europe/Paris",
		IsDefault: true,
	})
	if err != nil {
		t.Fatalf("create bare campus: %v", err)
	}

	appCfg := config.Config{
		GoogleProviderMode: config.ProviderModeFake,
		GoogleCustomerID:   "my_customer",
		CacheMetadataTTL:   60 * time.Minute,
		CacheEventsTTL:     2 * time.Minute,
	}

	campus, wsCfg, err := repo.EnsureDefaultCampus(ctx, appCfg)
	if err != nil {
		t.Fatalf("EnsureDefaultCampus failed to self-heal: %v", err)
	}
	if campus.ID != bare.ID || wsCfg.CampusID != bare.ID || wsCfg.ProviderMode != "fake" {
		t.Errorf("unexpected healed result: campus=%#v ws=%#v", campus, wsCfg)
	}
}

func TestClosureRepository_CreateOverlapAndIsolation(t *testing.T) {
	pool, _ := setupTestDB(t)
	campusRepo := NewCampusRepository(pool)
	closureRepo := NewClosureRepository(pool)
	ctx := context.Background()

	campusA, err := campusRepo.Create(ctx, domain.Campus{Slug: "campus-a", Name: "Campus A", IsDefault: true})
	if err != nil {
		t.Fatalf("create campus A: %v", err)
	}
	campusB, err := campusRepo.Create(ctx, domain.Campus{Slug: "campus-b", Name: "Campus B", IsDefault: false})
	if err != nil {
		t.Fatalf("create campus B: %v", err)
	}

	t0 := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	c1, err := closureRepo.Create(ctx, domain.Closure{
		CampusID:   campusA.ID,
		ScopeType:  domain.ClosureScopeRoom,
		TargetCode: "AMPHI-A",
		StartsAt:   t0,
		EndsAt:     t0.Add(3 * time.Hour),
		Reason:     "Projector repair",
		CreatedBy:  "admin",
	})
	if err != nil {
		t.Fatalf("create c1: %v", err)
	}

	// Overlapping closure on same room must be rejected with ErrClosureOverlap.
	_, err = closureRepo.Create(ctx, domain.Closure{
		CampusID:   campusA.ID,
		ScopeType:  domain.ClosureScopeRoom,
		TargetCode: "AMPHI-A",
		StartsAt:   t0.Add(2 * time.Hour),
		EndsAt:     t0.Add(4 * time.Hour),
		Reason:     "Duplicate maintenance",
	})
	if !errors.Is(err, domain.ErrClosureOverlap) {
		t.Fatalf("expected domain.ErrClosureOverlap, got %v", err)
	}

	// Back-to-back closure starting exactly when c1 ends must succeed.
	_, err = closureRepo.Create(ctx, domain.Closure{
		CampusID:   campusA.ID,
		ScopeType:  domain.ClosureScopeRoom,
		TargetCode: "AMPHI-A",
		StartsAt:   t0.Add(3 * time.Hour),
		EndsAt:     t0.Add(5 * time.Hour),
		Reason:     "Cleaning",
	})
	if err != nil {
		t.Fatalf("expected back-to-back closure to succeed, got %v", err)
	}

	// ListOverlapping returns only closures overlapping [t0+1h, t0+2h).
	overlapping, err := closureRepo.ListOverlapping(ctx, campusA.ID, t0.Add(time.Hour), t0.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("ListOverlapping: %v", err)
	}
	if len(overlapping) != 1 || overlapping[0].ID != c1.ID {
		t.Fatalf("expected 1 overlapping closure (c1), got %#v", overlapping)
	}

	// Campus B cannot delete Campus A's closure.
	if err := closureRepo.Delete(ctx, campusB.ID, c1.ID); err != nil {
		t.Fatalf("cross-campus delete: %v", err)
	}
	allA, err := closureRepo.ListByCampus(ctx, campusA.ID)
	if err != nil {
		t.Fatalf("ListByCampus A: %v", err)
	}
	if len(allA) != 2 {
		t.Fatalf("expected 2 closures still intact for Campus A, got %d", len(allA))
	}
}
