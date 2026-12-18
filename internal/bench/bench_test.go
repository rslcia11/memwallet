package bench

import (
	"context"
	"errors"
	"strings"
	"testing"

	"memwallet/internal/daemon"
)

type stubLiveClient struct {
	stats    daemon.StatsResponse
	statsErr error
	mems     daemon.ListMemoriesResponse
	memsErr  error
}

func (s *stubLiveClient) Stats(context.Context, daemon.StatsQuery) (daemon.StatsResponse, error) {
	return s.stats, s.statsErr
}

func (s *stubLiveClient) ListMemories(context.Context, daemon.ListMemoriesQuery) (daemon.ListMemoriesResponse, error) {
	return s.mems, s.memsErr
}

func TestRunSyntheticPassesKPIGates(t *testing.T) {
	rep, err := RunSynthetic(context.Background())
	if err != nil {
		t.Fatalf("RunSynthetic: %v", err)
	}
	if !rep.Passed {
		t.Fatalf("esperaba Passed=true: %+v", rep)
	}
	if rep.CostReductionPct < 30 {
		t.Errorf("CostReductionPct = %.2f, want >= 30", rep.CostReductionPct)
	}
	if rep.ManagedIORatio >= 40 {
		t.Errorf("ManagedIORatio = %.2f, want < 40", rep.ManagedIORatio)
	}
	if rep.ManagedCacheHitRate <= 0.80 {
		t.Errorf("ManagedCacheHitRate = %.4f, want > 0.80", rep.ManagedCacheHitRate)
	}
	if rep.SecretLeaks != 0 {
		t.Errorf("SecretLeaks = %d, want 0", rep.SecretLeaks)
	}
	if !rep.InjectionFlagged {
		t.Error("InjectionFlagged = false, want true")
	}
	md := RenderSynthetic(rep)
	if !strings.Contains(md, "PASS") || !strings.Contains(md, "Costo total") {
		t.Fatalf("markdown inesperado: %s", md)
	}
}

func TestRunLiveAndErrors(t *testing.T) {
	rep, err := RunLive(context.Background(), &stubLiveClient{
		stats: daemon.StatsResponse{
			Totals: daemon.StatsTotals{
				Requests:     4,
				InputTokens:  40_000,
				OutputTokens: 2_000,
				CachedTokens: 34_000,
				CostUSD:      0.1234,
			},
			CacheHitRate: 0.85,
		},
		mems: daemon.ListMemoriesResponse{
			Memories: []daemon.MemoryView{
				{ID: 1, Content: "nota limpia con placeholder {{ANTHROPIC_KEY}}"},
			},
			Total: 1,
		},
	})
	if err != nil {
		t.Fatalf("RunLive: %v", err)
	}
	if rep.Requests != 4 || rep.IORatio != 20 || rep.SecretLeaks != 0 || rep.MemoriesAudited != 1 {
		t.Fatalf("LiveReport inesperado: %+v", rep)
	}
	if md := RenderLive(rep); !strings.Contains(md, "live via daemon") {
		t.Fatalf("RenderLive inesperado: %s", md)
	}

	// Daemon caído retorna error claro.
	if _, err := RunLive(context.Background(), &stubLiveClient{statsErr: errors.New("connection refused")}); err == nil {
		t.Fatal("esperaba error ante daemon inalcanzable")
	}
}
