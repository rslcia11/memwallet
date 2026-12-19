package store

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestNormalizeRootPath(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: `c:/Users/Dev/kadapa-connect/`, want: `C:\Users\Dev\kadapa-connect`},
		{in: `C:\\Users\\Dev\\kadapa-connect\\`, want: `C:\Users\Dev\kadapa-connect`},
		{in: `d:/`, want: `D:\`},
		{in: `/home/Dev/Repo/`, want: `/home/Dev/Repo`},
		{in: `/`, want: `/`},
		{in: `   `, want: ``},
	}
	for _, tc := range tests {
		if got := NormalizeRootPath(tc.in); got != tc.want {
			t.Errorf("NormalizeRootPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWindowsPathDedupAndListProjects(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	pr := NewProjectRepo(st.DB())
	sr := NewSessionRepo(st.DB())

	p1, err := pr.UpsertProject(ctx, "kadapa-connect", `c:/Users/Dev/kadapa-connect/`)
	if err != nil {
		t.Fatalf("UpsertProject 1: %v", err)
	}
	p2, err := pr.UpsertProject(ctx, "kadapa-connect", `C:\Users\Dev\kadapa-connect`)
	if err != nil {
		t.Fatalf("UpsertProject 2: %v", err)
	}
	if p1.ID != p2.ID {
		t.Fatalf("esperaba mismo project_id para variantes Windows: %d vs %d", p1.ID, p2.ID)
	}

	sess, err := sr.CreateSession(ctx, CreateSessionParams{
		ProjectName: "kadapa-connect",
		RootPath:    `c:\Users\Dev\kadapa-connect\`,
		Agent:       "opencode",
		Model:       "kimi-k3",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if sess.ProjectID != p1.ID {
		t.Fatalf("sess.ProjectID = %d, want %d", sess.ProjectID, p1.ID)
	}

	list, err := pr.ListProjects(ctx)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("esperaba 1 solo proyecto tras variantes Windows, got %d (%+v)", len(list), list)
	}
}

func TestDailyStatsAndEmbeddings(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	sr := NewSessionRepo(st.DB())
	rr := NewRequestRepo(st.DB())
	statsRepo := NewStatsRepo(st.DB())

	sess := mustSession(t, sr, CreateSessionParams{
		ProjectName: "personal",
		RootPath:    `C:\repo\personal`,
		Agent:       "claude-code",
		Model:       "kimi-k3",
	})

	day1 := time.Now().UTC().AddDate(0, 0, -2).Truncate(24 * time.Hour).Add(10 * time.Hour)
	day2 := time.Now().UTC().AddDate(0, 0, -1).Truncate(24 * time.Hour).Add(12 * time.Hour)
	c1, c2 := 1.25, 0.75
	mustRequest(t, rr, AddRequestParams{SessionID: sess.ID, TS: day1, InputTokens: 10000, OutputTokens: 250, CachedTokens: 8000, CostUSD: &c1, CacheHit: true})
	mustRequest(t, rr, AddRequestParams{SessionID: sess.ID, TS: day2, InputTokens: 6000, OutputTokens: 200, CachedTokens: 5000, CacheWriteTokens: 400, CostUSD: &c2, CacheHit: true})

	days, err := statsRepo.DailyStats(ctx, DailyStatsQuery{Days: 7})
	if err != nil {
		t.Fatalf("DailyStats: %v", err)
	}
	if len(days) != 2 {
		t.Fatalf("len(days) = %d, want 2 (%+v)", len(days), days)
	}
	if days[0].IORatio != 40 || days[1].CacheWriteTokens != 400 {
		t.Fatalf("daily stats inesperados: %+v", days)
	}

	// Embeddings encode/decode + upsert/list.
	vec := []float32{0.5, -0.25, 1.0}
	roundtrip, err := DecodeVector(EncodeVector(vec))
	if err != nil || len(roundtrip) != 3 {
		t.Fatalf("DecodeVector: (%+v, %v)", roundtrip, err)
	}
	for i := range vec {
		if math.Abs(float64(vec[i]-roundtrip[i])) > 1e-6 {
			t.Fatalf("vector[%d] = %f, want %f", i, roundtrip[i], vec[i])
		}
	}
	if _, err := DecodeVector([]byte{1, 2, 3}); err == nil {
		t.Fatal("esperaba error para blob con longitud no múltiplo de 4")
	}

	mem := mustMemory(t, NewMemoryRepo(st.DB()), SaveMemoryParams{
		ProjectID: sess.ProjectID, Type: "lesson", Scope: "project", Source: "manual", Content: "jwt auth middleware",
	})
	embRepo := NewEmbeddingRepo(st.DB())
	if err := embRepo.UpsertEmbedding(ctx, mem.ID, "text-embed-test", vec); err != nil {
		t.Fatalf("UpsertEmbedding: %v", err)
	}
	embs, err := embRepo.ListEmbeddingsByProject(ctx, &sess.ProjectID, "text-embed-test", false)
	if err != nil || len(embs) != 1 || embs[0].MemoryID != mem.ID {
		t.Fatalf("ListEmbeddingsByProject = (%+v, %v)", embs, err)
	}
}
