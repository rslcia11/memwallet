package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestEpisodeRepo_SaveAndList(t *testing.T) {
	st := openTempDB(t)
	if err := st.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	ctx := context.Background()
	prRepo := NewProjectRepo(st.DB())
	proj, err := prRepo.UpsertProject(ctx, "personal", `C:\repo\personal`)
	if err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	epRepo := NewEpisodeRepo(st.DB())

	ep1, err := epRepo.SaveEpisode(ctx, SaveEpisodeParams{
		ProjectID:   proj.ID,
		Kind:        "friction",
		Severity:    "high",
		Summary:     "error repetido al correr go test",
		SignalCount: 3,
		SignalsJSON: `[{"kind":"repeated_error","count":3}]`,
	})
	if err != nil {
		t.Fatalf("SaveEpisode ep1: %v", err)
	}
	if ep1.ID <= 0 || ep1.Severity != "high" || ep1.SignalCount != 3 {
		t.Fatalf("ep1 inesperado: %+v", ep1)
	}

	ep2, err := epRepo.SaveEpisode(ctx, SaveEpisodeParams{
		ProjectID:   proj.ID,
		Kind:        "breakthrough",
		Summary:     "se resolvió bloqueo de migración",
		SignalCount: 1,
		Resolved:    true,
	})
	if err != nil {
		t.Fatalf("SaveEpisode ep2: %v", err)
	}
	if !ep2.Resolved || ep2.Severity != "medium" {
		t.Fatalf("ep2 inesperado: %+v", ep2)
	}

	list, err := epRepo.ListEpisodes(ctx, proj.ID, 10)
	if err != nil {
		t.Fatalf("ListEpisodes: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("len(list) = %d, want 2", len(list))
	}
	if list[0].ID != ep2.ID || list[1].ID != ep1.ID {
		t.Fatalf("orden inesperado: %+v", list)
	}

	// Validación de errores de dominio.
	if _, err := epRepo.SaveEpisode(ctx, SaveEpisodeParams{ProjectID: proj.ID, Kind: "bad", Summary: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad kind, got %v", err)
	}
	if _, err := epRepo.SaveEpisode(ctx, SaveEpisodeParams{ProjectID: proj.ID, Kind: "friction", Summary: "   "}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty summary, got %v", err)
	}
}

func TestMemoryRepo_SupersedeHistoryAndHash(t *testing.T) {
	st := openTempDB(t)
	if err := st.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	ctx := context.Background()
	prRepo := NewProjectRepo(st.DB())
	proj, err := prRepo.UpsertProject(ctx, "personal", `C:\repo\personal`)
	if err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	other, err := prRepo.UpsertProject(ctx, "other", `C:\repo\other`)
	if err != nil {
		t.Fatalf("UpsertProject other: %v", err)
	}
	memRepo := NewMemoryRepo(st.DB())

	m1, err := memRepo.SaveMemory(ctx, SaveMemoryParams{
		ProjectID: proj.ID, Type: "decision", Scope: "project", Source: "manual", Content: "usar JSON en disco",
	})
	if err != nil {
		t.Fatalf("SaveMemory m1: %v", err)
	}
	if m1.ContentHash == "" {
		t.Fatal("ContentHash vacío tras SaveMemory")
	}
	exists, err := memRepo.ExistsByHash(ctx, proj.ID, m1.ContentHash)
	if err != nil || !exists {
		t.Fatalf("ExistsByHash = (%v, %v), want (true, nil)", exists, err)
	}
	existsOther, err := memRepo.ExistsByHash(ctx, other.ID, m1.ContentHash)
	if err != nil || existsOther {
		t.Fatalf("ExistsByHash other project = (%v, %v), want (false, nil)", existsOther, err)
	}

	m2, err := memRepo.SaveMemory(ctx, SaveMemoryParams{
		ProjectID: proj.ID, Type: "decision", Scope: "project", Source: "manual", Content: "usar SQLite modernc",
	})
	if err != nil {
		t.Fatalf("SaveMemory m2: %v", err)
	}
	m3, err := memRepo.SaveMemory(ctx, SaveMemoryParams{
		ProjectID: proj.ID, Type: "decision", Scope: "project", Source: "manual", Content: "usar SQLite WAL + FTS5",
	})
	if err != nil {
		t.Fatalf("SaveMemory m3: %v", err)
	}
	mOther, err := memRepo.SaveMemory(ctx, SaveMemoryParams{
		ProjectID: other.ID, Type: "decision", Scope: "project", Source: "manual", Content: "otro proyecto",
	})
	if err != nil {
		t.Fatalf("SaveMemory mOther: %v", err)
	}

	now := time.Now().UTC()
	if err := memRepo.SupersedeMemory(ctx, m1.ID, m2.ID, now); err != nil {
		t.Fatalf("Supersede m1->m2: %v", err)
	}
	if err := memRepo.SupersedeMemory(ctx, m2.ID, m3.ID, now.Add(time.Second)); err != nil {
		t.Fatalf("Supersede m2->m3: %v", err)
	}
	// Re-invalidar m1 debe fallar con ErrInvalid.
	if err := memRepo.SupersedeMemory(ctx, m1.ID, m3.ID, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on already invalidated memory, got %v", err)
	}
	// Invalidar entre proyectos distintos debe fallar con ErrInvalid.
	if err := memRepo.SupersedeMemory(ctx, m3.ID, mOther.ID, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid across projects, got %v", err)
	}

	hist, err := memRepo.MemoryHistory(ctx, m2.ID)
	if err != nil {
		t.Fatalf("MemoryHistory: %v", err)
	}
	if len(hist) != 3 {
		t.Fatalf("len(hist) = %d, want 3", len(hist))
	}
	if hist[0].ID != m1.ID || hist[1].ID != m2.ID || hist[2].ID != m3.ID {
		t.Fatalf("cadena de historial inesperada: [%d, %d, %d]", hist[0].ID, hist[1].ID, hist[2].ID)
	}

	active, err := memRepo.ProjectMemories(ctx, proj.ID, false)
	if err != nil {
		t.Fatalf("ProjectMemories active: %v", err)
	}
	if len(active) != 1 || active[0].ID != m3.ID {
		t.Fatalf("ProjectMemories active = %+v, want solo m3", active)
	}
	all, err := memRepo.ProjectMemories(ctx, proj.ID, true)
	if err != nil || len(all) != 3 {
		t.Fatalf("ProjectMemories all = (%d, %v), want (3, nil)", len(all), err)
	}
}

func TestMemoryRepo_MemoryHistoryCycleGuard(t *testing.T) {
	st := openTempDB(t)
	if err := st.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	ctx := context.Background()
	proj, err := NewProjectRepo(st.DB()).UpsertProject(ctx, "personal", `C:\repo\personal`)
	if err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	memRepo := NewMemoryRepo(st.DB())
	a, err := memRepo.SaveMemory(ctx, SaveMemoryParams{ProjectID: proj.ID, Type: "fact", Scope: "project", Source: "manual", Content: "A"})
	if err != nil {
		t.Fatalf("SaveMemory A: %v", err)
	}
	b, err := memRepo.SaveMemory(ctx, SaveMemoryParams{ProjectID: proj.ID, Type: "fact", Scope: "project", Source: "manual", Content: "B"})
	if err != nil {
		t.Fatalf("SaveMemory B: %v", err)
	}
	// Simula ciclo sintético directo en DB.
	if _, err := st.DB().Exec(`UPDATE memories SET invalidated_at = ?, invalidated_by = ? WHERE id = ?`, "2026-12-18T10:00:00Z", b.ID, a.ID); err != nil {
		t.Fatalf("update a: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE memories SET invalidated_at = ?, invalidated_by = ? WHERE id = ?`, "2026-12-18T10:00:01Z", a.ID, b.ID); err != nil {
		t.Fatalf("update b: %v", err)
	}
	hist, err := memRepo.MemoryHistory(ctx, a.ID)
	if err != nil {
		t.Fatalf("MemoryHistory cycle: %v", err)
	}
	if len(hist) != 2 {
		t.Fatalf("len(hist) = %d, want 2", len(hist))
	}
}
