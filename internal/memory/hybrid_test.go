package memory

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"memwallet/internal/store"
)

type stubEmbedder struct {
	enabled bool
	model   string
	err     error
	vectors map[string][]float32
}

func (s *stubEmbedder) Enabled() bool { return s.enabled }
func (s *stubEmbedder) Model() string { return s.model }
func (s *stubEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	if s.err != nil {
		return nil, s.err
	}
	low := strings.ToLower(text)
	for k, v := range s.vectors {
		if strings.Contains(low, strings.ToLower(k)) {
			return v, nil
		}
	}
	return []float32{0, 0, 1}, nil
}

func TestCosineSimilarityAndFuseRRF(t *testing.T) {
	if got := CosineSimilarity([]float32{1, 0}, []float32{1, 0}); math.Abs(got-1) > 1e-9 {
		t.Fatalf("cosine idénticos = %f, want 1", got)
	}
	if got := CosineSimilarity([]float32{1, 0}, []float32{0, 1}); math.Abs(got) > 1e-9 {
		t.Fatalf("cosine ortogonales = %f, want 0", got)
	}
	if got := CosineSimilarity([]float32{1, 0}, []float32{1}); got != 0 {
		t.Fatalf("cosine dims distintas = %f, want 0", got)
	}
	rrf := FuseRRF([]int64{10, 20}, []int64{20, 30})
	if !(rrf[20] > rrf[10] && rrf[10] > rrf[30]) {
		t.Fatalf("orden RRF inesperado: %+v", rrf)
	}
}

func TestService_HybridSearchAndFallback(t *testing.T) {
	svc, st := setupService(t)
	ctx := context.Background()
	proj, err := store.NewProjectRepo(st.DB()).UpsertProject(ctx, "personal", `C:\repo\personal`)
	if err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	embedder := &stubEmbedder{
		enabled: true,
		model:   "stub-embed",
		vectors: map[string][]float32{
			"jwt":           {1, 0, 0},
			"autenticación": {0.99, 0.1, 0},
			"docker":        {0, 1, 0},
		},
	}
	svc.WithEmbedder(embedder, store.NewEmbeddingRepo(st.DB()))

	mJWT, err := svc.SaveMemory(ctx, store.SaveMemoryParams{
		ProjectID: proj.ID, Type: "lesson", Scope: "project", Source: "manual",
		Content: "configurar JWT en middleware HTTP",
	})
	if err != nil {
		t.Fatalf("SaveMemory jwt: %v", err)
	}
	if _, err := svc.SaveMemory(ctx, store.SaveMemoryParams{
		ProjectID: proj.ID, Type: "fact", Scope: "project", Source: "manual",
		Content: "usar alpine para contenedores docker",
	}); err != nil {
		t.Fatalf("SaveMemory docker: %v", err)
	}

	// Búsqueda semántica sin coincidencia lexical en FTS5 → RRF recupera mJWT.
	hits, err := svc.Search(ctx, store.MemorySearchQuery{
		ProjectID: &proj.ID,
		Query:     "autenticación API",
		Limit:     5,
	})
	if err != nil {
		t.Fatalf("Search híbrido: %v", err)
	}
	if len(hits) == 0 || hits[0].Memory.ID != mJWT.ID || hits[0].Score <= 0 {
		t.Fatalf("esperaba mJWT #%d en primer lugar, got %+v", mJWT.ID, hits)
	}

	// Fallo del embedder (HTTP 500) degrada limpio a FTS5.
	embedder.err = errors.New("embed http status 500")
	fallbackHits, err := svc.Search(ctx, store.MemorySearchQuery{
		ProjectID: &proj.ID,
		Query:     "JWT",
		Limit:     5,
	})
	if err != nil || len(fallbackHits) != 1 || fallbackHits[0].Memory.ID != mJWT.ID {
		t.Fatalf("fallback FTS5 falló: (%+v, %v)", fallbackHits, err)
	}
}
