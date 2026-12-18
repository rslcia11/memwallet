package sprint

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

func setupSprintService(t *testing.T, nowFn func() time.Time) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "sprint-test.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	pricing, err := wallet.LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}
	svc := New(Deps{
		Sprints:  store.NewSprintRepo(st.DB()),
		Memories: store.NewMemoryRepo(st.DB()),
		Projects: store.NewProjectRepo(st.DB()),
		Pricing:  pricing,
		Now:      nowFn,
	})
	return svc, st
}

func TestSprintServiceRetrospectiveAndReport(t *testing.T) {
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now := base
	svc, st := setupSprintService(t, func() time.Time { return now })
	ctx := context.Background()

	sp, err := svc.Start(ctx, "personal", `C:\projects\personal`, "Fase 3A")
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	// Conflicto si se intenta abrir un segundo sprint activo.
	if _, err := svc.Start(ctx, "personal", `C:\projects\personal`, "Duplicado"); !errors.Is(err, store.ErrActiveSprintExists) {
		t.Errorf("Start(duplicado) error = %v, want ErrActiveSprintExists", err)
	}

	// Sesión asociada automáticamente + request con cache hit en kimi-k3.
	sessRepo := store.NewSessionRepo(st.DB())
	sess, err := sessRepo.CreateSession(ctx, store.CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "opencode", Model: "kimi-k3",
	})
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	cost := 0.129
	if _, err := store.NewRequestRepo(st.DB()).AddRequest(ctx, store.AddRequestParams{
		SessionID: sess.ID, InputTokens: 1_000_000, OutputTokens: 20_000,
		CachedTokens: 900_000, CostUSD: &cost, CacheHit: true,
	}); err != nil {
		t.Fatalf("AddRequest() error = %v", err)
	}

	// Tres memorias:
	// - hot: hits=3 reciente → se promueve a scope='project'
	// - cold: hits=0 vieja (6 días atrás → vitality < 0.25) → se archiva lógicamente
	// - warm: hits=1 reciente → se mantiene intacta
	memRepo := store.NewMemoryRepo(st.DB())
	hot, _ := memRepo.SaveMemory(ctx, store.SaveMemoryParams{
		ProjectID: sess.ProjectID, SessionID: &sess.ID, Type: "lesson", Scope: "session", Source: "manual",
		Content: "patrón muy usado",
	})
	cold, _ := memRepo.SaveMemory(ctx, store.SaveMemoryParams{
		ProjectID: sess.ProjectID, SessionID: &sess.ID, Type: "fact", Scope: "session", Source: "shim",
		Content: "nota vieja nunca releída",
	})
	warm, _ := memRepo.SaveMemory(ctx, store.SaveMemoryParams{
		ProjectID: sess.ProjectID, SessionID: &sess.ID, Type: "fact", Scope: "session", Source: "manual",
		Content: "nota tibia",
	})

	// Ajustar timestamps y hits para simular el paso de 6 días al cerrar.
	now = base.Add(6 * 24 * time.Hour)
	if _, err := st.DB().Exec(`UPDATE memories SET created_at = ? WHERE id = ?`,
		base.Format(time.RFC3339Nano), cold.ID); err != nil {
		t.Fatalf("update cold created_at: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE memories SET hits = 3, last_hit_at = ? WHERE id = ?`,
		now.Add(-2*time.Hour).Format(time.RFC3339Nano), hot.ID); err != nil {
		t.Fatalf("update hot hits: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE memories SET hits = 1, last_hit_at = ? WHERE id = ?`,
		now.Add(-1*time.Hour).Format(time.RFC3339Nano), warm.ID); err != nil {
		t.Fatalf("update warm hits: %v", err)
	}

	closed, err := svc.Close(ctx, sp.ID)
	if err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if len(closed.PromotedIDs) != 1 || closed.PromotedIDs[0] != hot.ID {
		t.Errorf("PromotedIDs = %v, want [%d]", closed.PromotedIDs, hot.ID)
	}
	if len(closed.ArchivedIDs) != 1 || closed.ArchivedIDs[0] != cold.ID {
		t.Errorf("ArchivedIDs = %v, want [%d]", closed.ArchivedIDs, cold.ID)
	}
	if closed.KeptCount != 1 {
		t.Errorf("KeptCount = %d, want 1", closed.KeptCount)
	}

	// Verificar ahorro estimado: 900k cached de kimi-k3 ($3.00 - $0.30 = $2.70/MTok) = $2.43.
	if math.Abs(closed.Report.EstimatedCacheSavingsUSD-2.43) > 1e-6 {
		t.Errorf("EstimatedCacheSavingsUSD = %v, want 2.43", closed.Report.EstimatedCacheSavingsUSD)
	}
	if closed.Report.PromotedCount != 1 || closed.Report.ArchivedCount != 1 {
		t.Errorf("report counts promoted=%d archived=%d, want 1/1",
			closed.Report.PromotedCount, closed.Report.ArchivedCount)
	}
}
