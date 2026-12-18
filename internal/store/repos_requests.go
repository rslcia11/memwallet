package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// RequestRepo implementa AddRequest (RF-1).
type RequestRepo struct {
	db *sql.DB
}

// NewRequestRepo construye el repo sobre la conexión del Store.
func NewRequestRepo(db *sql.DB) *RequestRepo {
	return &RequestRepo{db: db}
}

// AddRequest persiste un request de tokens de una sesión (RF-1):
// timestamp, tokens, costo calculado y cache_hit. El costo lo calcula el
// wallet (T-8+) y llega como *float64 (nil = modelo sin tarifa → NULL).
// Errores: ErrInvalid (tokens/costo negativos), ErrNotFound (sesión
// inexistente), ErrAlreadyClosed (sesión cerrada).
func (r *RequestRepo) AddRequest(ctx context.Context, p AddRequestParams) (Request, error) {
	if p.InputTokens < 0 || p.OutputTokens < 0 || p.CachedTokens < 0 || p.CacheWriteTokens < 0 {
		return Request{}, fmt.Errorf("%w: tokens no pueden ser negativos (in=%d out=%d cached=%d write=%d)",
			ErrInvalid, p.InputTokens, p.OutputTokens, p.CachedTokens, p.CacheWriteTokens)
	}
	if p.CostUSD != nil && *p.CostUSD < 0 {
		return Request{}, fmt.Errorf("%w: cost_usd negativo: %v", ErrInvalid, *p.CostUSD)
	}

	ts := p.TS
	if ts.IsZero() {
		ts = time.Now().UTC()
	}

	// La sesión debe existir y estar abierta (RF-1 asocia a su sesión).
	var endedAt sql.NullString
	err := r.db.QueryRowContext(ctx,
		`SELECT ended_at FROM sessions WHERE id = ?`, p.SessionID).Scan(&endedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, fmt.Errorf("%w: sesión %d", ErrNotFound, p.SessionID)
	}
	if err != nil {
		return Request{}, fmt.Errorf("store: leer sesión %d: %w", p.SessionID, err)
	}
	if endedAt.Valid {
		return Request{}, fmt.Errorf("%w: sesión %d", ErrAlreadyClosed, p.SessionID)
	}

	cacheHit := 0
	if p.CacheHit {
		cacheHit = 1
	}
	var req Request
	err = r.db.QueryRowContext(ctx, `
		INSERT INTO requests (session_id, ts, input_tokens, output_tokens, cached_tokens, cache_write_tokens, cost_usd, cache_hit)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id`, p.SessionID, encodeTime(ts), p.InputTokens, p.OutputTokens,
		p.CachedTokens, p.CacheWriteTokens, p.CostUSD, cacheHit,
	).Scan(&req.ID)
	if err != nil {
		return Request{}, fmt.Errorf("store: insert request: %w", err)
	}
	req.SessionID = p.SessionID
	req.TS = ts.UTC()
	req.InputTokens = p.InputTokens
	req.OutputTokens = p.OutputTokens
	req.CachedTokens = p.CachedTokens
	req.CacheWriteTokens = p.CacheWriteTokens
	req.CostUSD = p.CostUSD
	req.CacheHit = p.CacheHit
	return req, nil
}
