package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSprintRepoLifecycleAndAutoAttach(t *testing.T) {
	s := setupStore(t)
	ctx := context.Background()
	sessRepo := NewSessionRepo(s.DB())
	reqRepo := NewRequestRepo(s.DB())
	memRepo := NewMemoryRepo(s.DB())
	sprintRepo := NewSprintRepo(s.DB())

	// Crear proyecto sin sprint activo → sesión queda con SprintID nil (REQ-S2).
	sNoSprint := mustSession(t, sessRepo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "opencode", Model: "kimi-k3",
	})
	if sNoSprint.SprintID != nil {
		t.Fatalf("SprintID = %v, want nil cuando no hay sprint activo", sNoSprint.SprintID)
	}

	// Iniciar sprint activo (REQ-S1).
	sp, err := sprintRepo.StartSprint(ctx, sNoSprint.ProjectID, "Cerrar Fase 3A", time.Now().UTC())
	if err != nil {
		t.Fatalf("StartSprint() error = %v", err)
	}
	if sp.Status != "active" || sp.Goal != "Cerrar Fase 3A" {
		t.Errorf("sprint = %+v, want active", sp)
	}

	// Segundo sprint activo en el mismo proyecto → ErrActiveSprintExists (REQ-S1).
	if _, err := sprintRepo.StartSprint(ctx, sNoSprint.ProjectID, "Otro sprint", time.Now().UTC()); !errors.Is(err, ErrActiveSprintExists) {
		t.Errorf("segundo StartSprint error = %v, want ErrActiveSprintExists", err)
	}

	// Nueva sesión se auto-asocia al sprint activo (REQ-S2).
	sInSprint := mustSession(t, sessRepo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "claude-code", Model: "claude-opus-4-8",
	})
	if sInSprint.SprintID == nil || *sInSprint.SprintID != sp.ID {
		t.Fatalf("sess.SprintID = %v, want %d", sInSprint.SprintID, sp.ID)
	}

	cost := 0.50
	_ = mustRequest(t, reqRepo, AddRequestParams{
		SessionID: sInSprint.ID, InputTokens: 100_000, OutputTokens: 2_000,
		CachedTokens: 80_000, CacheWriteTokens: 5_000, CostUSD: &cost, CacheHit: true,
	})

	// Memoria creada durante el sprint se auto-asocia a sp.ID.
	m := mustMemory(t, memRepo, SaveMemoryParams{
		ProjectID: sNoSprint.ProjectID, SessionID: &sInSprint.ID,
		Type: "lesson", Scope: "session", Source: "manual",
		Content: "FTS5 en SQLite soporta diacríticos en español",
	})
	if m.SprintID == nil || *m.SprintID != sp.ID {
		t.Fatalf("mem.SprintID = %v, want %d", m.SprintID, sp.ID)
	}

	// Reporte agrega métricas del sprint (REQ-S3).
	rep, err := sprintRepo.SprintReport(ctx, sp.ID)
	if err != nil {
		t.Fatalf("SprintReport() error = %v", err)
	}
	if rep.Requests != 1 || rep.InputTokens != 100_000 || rep.OutputTokens != 2_000 ||
		rep.CachedTokens != 80_000 || rep.CacheWriteTokens != 5_000 || !almostEqual(rep.InputOutputRatio, 50.0) {
		t.Errorf("report = %+v", rep)
	}
	if len(rep.BySession) != 1 || rep.BySession[0].SessionID != sInSprint.ID {
		t.Errorf("by_session = %+v", rep.BySession)
	}

	// Cerrar sprint y verificar que se puede abrir uno nuevo después.
	closed, err := sprintRepo.CloseSprint(ctx, sp.ID, time.Now().UTC())
	if err != nil {
		t.Fatalf("CloseSprint() error = %v", err)
	}
	if closed.Status != "closed" || closed.ClosedAt == nil {
		t.Errorf("closed = %+v, want status=closed", closed)
	}
	if _, err := sprintRepo.CloseSprint(ctx, sp.ID, time.Now().UTC()); !errors.Is(err, ErrAlreadyClosed) {
		t.Errorf("doble CloseSprint error = %v, want ErrAlreadyClosed", err)
	}
	if _, err := sprintRepo.StartSprint(ctx, sNoSprint.ProjectID, "Sprint 2", time.Now().UTC()); err != nil {
		t.Errorf("nuevo StartSprint tras cerrar error = %v", err)
	}
}

func TestMemoryRepoFTS5SanitizerAndLifecycle(t *testing.T) {
	s := setupStore(t)
	ctx := context.Background()
	sessRepo := NewSessionRepo(s.DB())
	memRepo := NewMemoryRepo(s.DB())

	sess := mustSession(t, sessRepo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "opencode", Model: "kimi-k3",
	})

	m1 := mustMemory(t, memRepo, SaveMemoryParams{
		ProjectID: sess.ProjectID, SessionID: &sess.ID,
		Type: "lesson", Scope: "session", Source: "manual",
		Content: "La sesión anterior resolvió WAL y diacríticos", Tags: []string{"sqlite", "fts5"},
	})
	m2 := mustMemory(t, memRepo, SaveMemoryParams{
		ProjectID: sess.ProjectID, SessionID: &sess.ID,
		Type: "fact", Scope: "session", Source: "manual",
		Content: "Memoria obsoleta de sesión",
	})

	// Diacrítico insensible: "sesion" matchea "sesión" (REQ-M3).
	hits, err := memRepo.SearchMemories(ctx, MemorySearchQuery{Query: "sesion sqlite", ProjectID: &sess.ProjectID})
	if err != nil {
		t.Fatalf("SearchMemories('sesion sqlite') error = %v", err)
	}
	if len(hits) != 1 || hits[0].Memory.ID != m1.ID || hits[0].BM25 <= 0 {
		t.Errorf("hits = %+v, want m1 con BM25 > 0", hits)
	}

	// Puntuación malformada de FTS5 nunca falla (REQ-M3).
	for _, q := range []string{`-"foo":bar*`, `OR AND NOT ()`, `"""`, `   `} {
		if _, err := memRepo.SearchMemories(ctx, MemorySearchQuery{Query: q}); err != nil {
			t.Errorf("SearchMemories(%q) error = %v, want nil", q, err)
		}
	}

	// RecordHits incrementa hits y actualiza vitalidad.
	if err := memRepo.RecordHits(ctx, map[int64]float64{m1.ID: 0.91}, time.Now().UTC()); err != nil {
		t.Fatalf("RecordHits() error = %v", err)
	}
	if err := memRepo.PromoteMemory(ctx, m1.ID, 0.91); err != nil {
		t.Fatalf("PromoteMemory() error = %v", err)
	}
	if err := memRepo.ArchiveMemory(ctx, m2.ID, 0.10, time.Now().UTC()); err != nil {
		t.Fatalf("ArchiveMemory() error = %v", err)
	}

	// m2 archivada queda excluida de búsqueda y StableMemories trae solo m1.
	hitsObs, err := memRepo.SearchMemories(ctx, MemorySearchQuery{Query: "obsoleta"})
	if err != nil {
		t.Fatalf("SearchMemories('obsoleta') error = %v", err)
	}
	if len(hitsObs) != 0 {
		t.Errorf("hits obsoleta = %d, want 0 (archivada)", len(hitsObs))
	}
	stable, err := memRepo.StableMemories(ctx, sess.ProjectID, 5)
	if err != nil {
		t.Fatalf("StableMemories() error = %v", err)
	}
	if len(stable) != 1 || stable[0].ID != m1.ID || stable[0].Hits != 1 {
		t.Errorf("stable = %+v, want m1 con Hits=1", stable)
	}
}
