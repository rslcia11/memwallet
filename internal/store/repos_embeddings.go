package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"time"
)

// MemoryEmbedding almacena el vector float32 compacto asociado a una memoria.
type MemoryEmbedding struct {
	MemoryID  int64
	Model     string
	Dims      int
	Vector    []float32
	CreatedAt time.Time
}

// EncodeVector serializa un slice float32 en bytes little-endian compactos.
func EncodeVector(v []float32) []byte {
	buf := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	return buf
}

// DecodeVector reconstruye un slice float32 desde su representación little-endian.
func DecodeVector(b []byte) ([]float32, error) {
	if len(b)%4 != 0 {
		return nil, fmt.Errorf("store: vector blob inválido (%d bytes no es múltiplo de 4)", len(b))
	}
	n := len(b) / 4
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out, nil
}

// EmbeddingRepo persiste y consulta embeddings en SQLite puro Go (sin CGo).
type EmbeddingRepo struct {
	db *sql.DB
}

// NewEmbeddingRepo construye el repo sobre la conexión del Store.
func NewEmbeddingRepo(db *sql.DB) *EmbeddingRepo {
	return &EmbeddingRepo{db: db}
}

// UpsertEmbedding inserta o actualiza el vector de una memoria.
func (r *EmbeddingRepo) UpsertEmbedding(ctx context.Context, memoryID int64, model string, vector []float32) error {
	model = strings.TrimSpace(model)
	if memoryID <= 0 || model == "" || len(vector) == 0 {
		return fmt.Errorf("%w: memory_id, model y vector no vacío son requeridos", ErrInvalid)
	}
	now := encodeTime(time.Now().UTC())
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO memory_embeddings (memory_id, model, dims, vector, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(memory_id) DO UPDATE SET
			model = excluded.model,
			dims = excluded.dims,
			vector = excluded.vector,
			created_at = excluded.created_at`,
		memoryID, model, len(vector), EncodeVector(vector), now,
	)
	if err != nil {
		return fmt.Errorf("store: upsert embedding memoria %d: %w", memoryID, err)
	}
	return nil
}

// ListEmbeddingsByProject devuelve los embeddings de memorias activas (o todas si includeInvalidated)
// filtrados opcionalmente por proyecto y modelo.
func (r *EmbeddingRepo) ListEmbeddingsByProject(ctx context.Context, projectID *int64, model string, includeInvalidated bool) ([]MemoryEmbedding, error) {
	var conds []string
	var args []any
	if !includeInvalidated {
		conds = append(conds, "m.invalidated_at IS NULL")
	}
	if projectID != nil {
		conds = append(conds, "m.project_id = ?")
		args = append(args, *projectID)
	}
	if trimmed := strings.TrimSpace(model); trimmed != "" {
		conds = append(conds, "e.model = ?")
		args = append(args, trimmed)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT e.memory_id, e.model, e.dims, e.vector, e.created_at
		FROM memory_embeddings e
		JOIN memories m ON m.id = e.memory_id`+where+`
		ORDER BY e.memory_id ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list embeddings: %w", err)
	}
	defer rows.Close()

	var out []MemoryEmbedding
	for rows.Next() {
		var (
			me        MemoryEmbedding
			blob      []byte
			createdAt string
		)
		if err := rows.Scan(&me.MemoryID, &me.Model, &me.Dims, &blob, &createdAt); err != nil {
			return nil, fmt.Errorf("store: scan embedding: %w", err)
		}
		vec, err := DecodeVector(blob)
		if err != nil {
			return nil, err
		}
		if me.CreatedAt, err = decodeTime(createdAt); err != nil {
			return nil, err
		}
		me.Vector = vec
		out = append(out, me)
	}
	return out, rows.Err()
}
