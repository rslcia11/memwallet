package memory

import (
	"context"
	"math"

	"memwallet/internal/store"
)

// EmbeddingRepo define el contrato mínimo de almacenamiento de vectores consumido por Service.
type EmbeddingRepo interface {
	UpsertEmbedding(ctx context.Context, memoryID int64, model string, vector []float32) error
	ListEmbeddingsByProject(ctx context.Context, projectID *int64, model string, includeInvalidated bool) ([]store.MemoryEmbedding, error)
}

const (
	rrfK               = 60.0
	minCosineThreshold = 0.15
)

// CosineSimilarity calcula la similitud coseno exacta entre dos vectores float32.
// Retorna 0 ante dimensiones distintas, slices vacíos o norma cero.
func CosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// FuseRRF combina rankings ordenados de FTS5 y búsqueda vectorial mediante
// Reciprocal Rank Fusion (1 / (k + rank), k=60), evitando sesgos de escala.
func FuseRRF(ftsIDs, vecIDs []int64) map[int64]float64 {
	scores := make(map[int64]float64, len(ftsIDs)+len(vecIDs))
	for rank, id := range ftsIDs {
		scores[id] += 1.0 / (rrfK + float64(rank+1))
	}
	for rank, id := range vecIDs {
		scores[id] += 1.0 / (rrfK + float64(rank+1))
	}
	return scores
}
