package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MemoryRepo implementa SaveMemory, LatestContext y ListMemories.
type MemoryRepo struct {
	db *sql.DB
}

// NewMemoryRepo construye el repo sobre la conexión del Store.
func NewMemoryRepo(db *sql.DB) *MemoryRepo {
	return &MemoryRepo{db: db}
}

// memoryColumns es la proyección canónica de la tabla memories: el orden
// DEBE coincidir con scanMemory y con todo SELECT que use memoryColumns.
const memoryColumns = `id, project_id, session_id, type, scope, source, content, ` +
	`tags, snippet, confidence, hits, last_hit_at, vitality, created_at, ` +
	`invalidated_at, invalidated_by`

// Valores válidos del dominio (los CHECKs de la migración 0001 los
// refuerzan en la DB; validar acá da errores limpios → 422 en el daemon).
var (
	validMemoryTypes   = map[string]bool{"fact": true, "pattern": true, "lesson": true, "decision": true}
	validMemoryScopes  = map[string]bool{"project": true, "sprint": true, "session": true}
	validMemorySources = map[string]bool{"shim": true, "manual": true, "claude-code": true}
)

// SaveMemory persiste una memoria. El content ya llega redactado desde el
// dominio (RF-13, ADR-0006): el store es un pasante de bytes, nunca redacta.
func (r *MemoryRepo) SaveMemory(ctx context.Context, p SaveMemoryParams) (Memory, error) {
	if strings.TrimSpace(p.Content) == "" {
		return Memory{}, fmt.Errorf("%w: content es requerido", ErrInvalid)
	}
	if !validMemoryTypes[p.Type] {
		return Memory{}, fmt.Errorf("%w: type %q inválido (fact|pattern|lesson|decision)", ErrInvalid, p.Type)
	}
	if !validMemoryScopes[p.Scope] {
		return Memory{}, fmt.Errorf("%w: scope %q inválido (project|sprint|session)", ErrInvalid, p.Scope)
	}
	if !validMemorySources[p.Source] {
		return Memory{}, fmt.Errorf("%w: source %q inválido (shim|manual)", ErrInvalid, p.Source)
	}
	if p.Confidence < 0 || p.Confidence > 1 {
		return Memory{}, fmt.Errorf("%w: confidence %v fuera de [0,1]", ErrInvalid, p.Confidence)
	}
	confidence := p.Confidence
	if confidence == 0 {
		confidence = 1.0 // default del esquema (la DB solo aplica defaults si se omite la columna)
	}

	// tags → JSON array (NULL si no hay tags).
	var tagsArg any
	if len(p.Tags) > 0 {
		b, err := json.Marshal(p.Tags)
		if err != nil {
			return Memory{}, fmt.Errorf("store: marshal tags: %w", err)
		}
		tagsArg = string(b)
	}
	now := time.Now().UTC()

	var m Memory
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO memories (project_id, session_id, type, scope, source, content, tags, snippet, confidence, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id`, p.ProjectID, p.SessionID, p.Type, p.Scope, p.Source,
		p.Content, tagsArg, p.Snippet, confidence, encodeTime(now),
	).Scan(&m.ID)
	if err != nil {
		return Memory{}, fmt.Errorf("store: insert memoria: %w", err)
	}
	m.ProjectID = p.ProjectID
	m.SessionID = p.SessionID
	m.Type = p.Type
	m.Scope = p.Scope
	m.Source = p.Source
	m.Content = p.Content
	m.Tags = p.Tags
	m.Snippet = p.Snippet
	m.Confidence = confidence
	m.CreatedAt = now
	return m, nil
}

// LatestContext devuelve la última nota fact/session no invalidada del
// proyecto (RF-6): ORDER BY created_at DESC, id DESC LIMIT 1. Si no hay
// ninguna → ErrNoContext (el endpoint /v1/context responde 404 no_context).
func (r *MemoryRepo) LatestContext(ctx context.Context, projectID int64) (Memory, error) {
	var m Memory
	err := scanMemory(r.db.QueryRowContext(ctx, `
		SELECT `+memoryColumns+` FROM memories
		WHERE project_id = ? AND type = 'fact' AND scope = 'session' AND invalidated_at IS NULL
		ORDER BY created_at DESC, id DESC LIMIT 1`, projectID), &m)
	if errors.Is(err, sql.ErrNoRows) {
		return Memory{}, fmt.Errorf("%w: proyecto %d", ErrNoContext, projectID)
	}
	if err != nil {
		return Memory{}, fmt.Errorf("store: latest context proyecto %d: %w", projectID, err)
	}
	return m, nil
}

// ListMemories lista memorias con filtros type/scope/proyecto/sesión y
// paginación, devolviendo la página + el total de filas que matchean.
func (r *MemoryRepo) ListMemories(ctx context.Context, q MemoryQuery) (MemoryList, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	where, args := memoryWhere(q)

	var out MemoryList
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memories`+where, args...).Scan(&out.Total); err != nil {
		return out, fmt.Errorf("store: count memorias: %w", err)
	}

	rows, err := r.db.QueryContext(ctx,
		`SELECT `+memoryColumns+` FROM memories`+where+
			` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return out, fmt.Errorf("store: listar memorias: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var m Memory
		if err := scanMemory(rows, &m); err != nil {
			return out, fmt.Errorf("store: scan memoria: %w", err)
		}
		out.Memories = append(out.Memories, m)
	}
	return out, rows.Err()
}

// memoryWhere construye el WHERE dinámico de ListMemories (filtros fijos,
// sin inyección: los valores van como parámetros).
func memoryWhere(q MemoryQuery) (string, []any) {
	var conds []string
	var args []any
	if q.ProjectID != nil {
		conds = append(conds, "project_id = ?")
		args = append(args, *q.ProjectID)
	}
	if q.SessionID != nil {
		conds = append(conds, "session_id = ?")
		args = append(args, *q.SessionID)
	}
	if q.Type != "" {
		conds = append(conds, "type = ?")
		args = append(args, q.Type)
	}
	if q.Scope != "" {
		conds = append(conds, "scope = ?")
		args = append(args, q.Scope)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// scanMemory mapea una fila de memoryColumns a Memory.
func scanMemory(sc rowScanner, m *Memory) error {
	var (
		sessionID     sql.NullInt64
		tagsRaw       sql.NullString
		snippet       sql.NullString
		lastHitAt     sql.NullString
		invalidatedAt sql.NullString
		invalidatedBy sql.NullInt64
		createdAt     string
	)
	err := sc.Scan(
		&m.ID, &m.ProjectID, &sessionID, &m.Type, &m.Scope, &m.Source, &m.Content,
		&tagsRaw, &snippet, &m.Confidence, &m.Hits, &lastHitAt, &m.Vitality,
		&createdAt, &invalidatedAt, &invalidatedBy,
	)
	if err != nil {
		return err
	}
	if sessionID.Valid {
		m.SessionID = &sessionID.Int64
	}
	if tagsRaw.Valid && tagsRaw.String != "" {
		if err := json.Unmarshal([]byte(tagsRaw.String), &m.Tags); err != nil {
			return fmt.Errorf("store: unmarshal tags %q: %w", tagsRaw.String, err)
		}
	}
	if snippet.Valid {
		m.Snippet = &snippet.String
	}
	if m.LastHitAt, err = decodeNullableTime(lastHitAt); err != nil {
		return err
	}
	if m.InvalidatedAt, err = decodeNullableTime(invalidatedAt); err != nil {
		return err
	}
	if invalidatedBy.Valid {
		m.InvalidatedBy = &invalidatedBy.Int64
	}
	if m.CreatedAt, err = decodeTime(createdAt); err != nil {
		return err
	}
	return nil
}
