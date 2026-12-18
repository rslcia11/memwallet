package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

// ComputeContentHash calcula el hash SHA-256 hex determinista de una memoria
// normalizando saltos de línea y espacios extremos para deduplicación multi-OS.
func ComputeContentHash(memType, scope, content string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(content), "\r\n", "\n")
	sum := sha256.Sum256([]byte(memType + "\x00" + scope + "\x00" + norm))
	return hex.EncodeToString(sum[:])
}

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
const memoryColumns = `id, project_id, session_id, sprint_id, episode_id, type, scope, source, content, ` +
	`tags, snippet, confidence, hits, last_hit_at, vitality, created_at, ` +
	`invalidated_at, invalidated_by, content_hash`

const memoryColumnsPrefixed = `m.id, m.project_id, m.session_id, m.sprint_id, m.episode_id, m.type, m.scope, m.source, m.content, ` +
	`m.tags, m.snippet, m.confidence, m.hits, m.last_hit_at, m.vitality, m.created_at, ` +
	`m.invalidated_at, m.invalidated_by, m.content_hash`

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

	sprintID := p.SprintID
	if sprintID == nil {
		sid, sErr := activeSprintIDForProject(ctx, r.db, p.ProjectID)
		if sErr != nil {
			return Memory{}, fmt.Errorf("store: sprint activo proyecto %d: %w", p.ProjectID, sErr)
		}
		sprintID = sid
	}

	contentHash := strings.TrimSpace(p.ContentHash)
	if contentHash == "" {
		contentHash = ComputeContentHash(p.Type, p.Scope, p.Content)
	}

	var m Memory
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO memories (project_id, session_id, sprint_id, episode_id, type, scope, source, content, tags, snippet, confidence, vitality, created_at, content_hash)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id`, p.ProjectID, p.SessionID, sprintID, p.EpisodeID, p.Type, p.Scope, p.Source,
		p.Content, tagsArg, p.Snippet, confidence, 1.0, encodeTime(now), contentHash,
	).Scan(&m.ID)
	if err != nil {
		return Memory{}, fmt.Errorf("store: insert memoria: %w", err)
	}
	m.ProjectID = p.ProjectID
	m.SessionID = p.SessionID
	m.SprintID = sprintID
	m.EpisodeID = p.EpisodeID
	m.Type = p.Type
	m.Scope = p.Scope
	m.Source = p.Source
	m.Content = p.Content
	m.Tags = p.Tags
	m.Snippet = p.Snippet
	m.Confidence = confidence
	m.Vitality = 1.0
	m.CreatedAt = now
	m.ContentHash = contentHash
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
		sprintID      sql.NullInt64
		episodeID     sql.NullInt64
		tagsRaw       sql.NullString
		snippet       sql.NullString
		lastHitAt     sql.NullString
		invalidatedAt sql.NullString
		invalidatedBy sql.NullInt64
		createdAt     string
		contentHash   sql.NullString
	)
	err := sc.Scan(
		&m.ID, &m.ProjectID, &sessionID, &sprintID, &episodeID, &m.Type, &m.Scope, &m.Source, &m.Content,
		&tagsRaw, &snippet, &m.Confidence, &m.Hits, &lastHitAt, &m.Vitality,
		&createdAt, &invalidatedAt, &invalidatedBy, &contentHash,
	)
	if err != nil {
		return err
	}
	if sessionID.Valid {
		m.SessionID = &sessionID.Int64
	}
	if sprintID.Valid {
		m.SprintID = &sprintID.Int64
	}
	if episodeID.Valid {
		m.EpisodeID = &episodeID.Int64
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
	if contentHash.Valid {
		m.ContentHash = contentHash.String
	}
	return nil
}

// RecordHits incrementa hits, actualiza last_hit_at y persiste la vitalidad
// calculada para las memorias recuperadas en una lectura de contexto (REQ-M1).
func (r *MemoryRepo) RecordHits(ctx context.Context, updates map[int64]float64, hitAt time.Time) error {
	if len(updates) == 0 {
		return nil
	}
	if hitAt.IsZero() {
		hitAt = time.Now().UTC()
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin record hits: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	ts := encodeTime(hitAt)
	for id, vitality := range updates {
		if _, err := tx.ExecContext(ctx,
			`UPDATE memories SET hits = hits + 1, last_hit_at = ?, vitality = ? WHERE id = ?`,
			ts, vitality, id,
		); err != nil {
			return fmt.Errorf("store: record hit memoria %d: %w", id, err)
		}
	}
	return tx.Commit()
}

// StableMemories devuelve las memorias activas de scope='project' ordenadas
// por vitalidad e hits descendentes para poblar el prefijo estable cache-aware.
func (r *MemoryRepo) StableMemories(ctx context.Context, projectID int64, limit int) ([]Memory, error) {
	if limit <= 0 {
		limit = 5
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+memoryColumns+` FROM memories
		WHERE project_id = ? AND scope = 'project' AND invalidated_at IS NULL
		ORDER BY vitality DESC, hits DESC, created_at DESC, id DESC
		LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: stable memories proyecto %d: %w", projectID, err)
	}
	defer rows.Close()

	var out []Memory
	for rows.Next() {
		var m Memory
		if err := scanMemory(rows, &m); err != nil {
			return nil, fmt.Errorf("store: scan stable memory: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SprintMemories lista las memorias activas asociadas al sprint (directo vía
// sprint_id o vía sesiones del sprint) para evaluar promoción/archivo al cerrar.
func (r *MemoryRepo) SprintMemories(ctx context.Context, projectID, sprintID int64) ([]Memory, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+memoryColumns+` FROM memories
		WHERE project_id = ? AND invalidated_at IS NULL
		  AND (sprint_id = ? OR session_id IN (SELECT id FROM sessions WHERE sprint_id = ?))
		ORDER BY id`, projectID, sprintID, sprintID)
	if err != nil {
		return nil, fmt.Errorf("store: sprint memories %d: %w", sprintID, err)
	}
	defer rows.Close()

	var out []Memory
	for rows.Next() {
		var m Memory
		if err := scanMemory(rows, &m); err != nil {
			return nil, fmt.Errorf("store: scan sprint memory: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PromoteMemory promueve una memoria a scope='project' y actualiza su vitalidad
// (REQ-M2).
func (r *MemoryRepo) PromoteMemory(ctx context.Context, id int64, vitality float64) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE memories SET scope = 'project', vitality = ? WHERE id = ? AND invalidated_at IS NULL`,
		vitality, id,
	)
	if err != nil {
		return fmt.Errorf("store: promote memoria %d: %w", id, err)
	}
	return nil
}

// ArchiveMemory archiva lógicamente una memoria fría marcando invalidated_at
// (nunca DELETE físico, REQ-M2).
func (r *MemoryRepo) ArchiveMemory(ctx context.Context, id int64, vitality float64, archivedAt time.Time) error {
	if archivedAt.IsZero() {
		archivedAt = time.Now().UTC()
	}
	_, err := r.db.ExecContext(ctx,
		`UPDATE memories SET invalidated_at = ?, vitality = ? WHERE id = ? AND invalidated_at IS NULL`,
		encodeTime(archivedAt), vitality, id,
	)
	if err != nil {
		return fmt.Errorf("store: archive memoria %d: %w", id, err)
	}
	return nil
}

// SanitizeFTSQuery tokeniza una consulta libre en palabras alfanuméricas
// envueltas en comillas dobles para FTS5 MATCH — evita errores de sintaxis con
// operadores o puntuación (-, :, *, ", OR, NEAR).
func SanitizeFTSQuery(raw string) string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(fields) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(fields))
	for _, f := range fields {
		quoted = append(quoted, `"`+f+`"`)
	}
	return strings.Join(quoted, " ")
}

// SanitizeFTSQueryAny tokeniza una consulta libre uniendo tokens con OR
// para recuperar candidatos similares ordenados por relevancia BM25.
func SanitizeFTSQueryAny(raw string, minRuneLen, maxTerms int) string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(fields) == 0 {
		return ""
	}
	seen := make(map[string]bool, len(fields))
	var quoted []string
	for _, f := range fields {
		low := strings.ToLower(f)
		if minRuneLen > 0 && len([]rune(low)) < minRuneLen {
			continue
		}
		if seen[low] {
			continue
		}
		seen[low] = true
		quoted = append(quoted, `"`+f+`"`)
		if maxTerms > 0 && len(quoted) >= maxTerms {
			break
		}
	}
	if len(quoted) == 0 {
		return SanitizeFTSQuery(raw)
	}
	return strings.Join(quoted, " OR ")
}

// SearchMemories ejecuta búsqueda FTS5 BM25 sobre memories(content, tags) con
// query sanitizada (REQ-M3).
func (r *MemoryRepo) SearchMemories(ctx context.Context, q MemorySearchQuery) ([]MemorySearchHit, error) {
	var matchExpr string
	if q.MatchAny {
		matchExpr = SanitizeFTSQueryAny(q.Query, 3, 12)
	} else {
		matchExpr = SanitizeFTSQuery(q.Query)
	}
	if matchExpr == "" {
		return []MemorySearchHit{}, nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}

	conds := []string{"memories_fts MATCH ?"}
	args := []any{matchExpr}
	if !q.IncludeInvalidated {
		conds = append(conds, "m.invalidated_at IS NULL")
	}
	if q.ProjectID != nil {
		conds = append(conds, "m.project_id = ?")
		args = append(args, *q.ProjectID)
	}
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, `
		SELECT `+memoryColumnsPrefixed+`, -bm25(memories_fts) AS score
		FROM memories_fts
		JOIN memories m ON m.id = memories_fts.rowid
		WHERE `+strings.Join(conds, " AND ")+`
		ORDER BY bm25(memories_fts) ASC, m.id DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: search memories: %w", err)
	}
	defer rows.Close()

	var out []MemorySearchHit
	for rows.Next() {
		var (
			m     Memory
			score float64
		)
		if err := scanMemoryWithScore(rows, &m, &score); err != nil {
			return nil, fmt.Errorf("store: scan search memory: %w", err)
		}
		out = append(out, MemorySearchHit{Memory: m, BM25: score})
	}
	return out, rows.Err()
}

func scanMemoryWithScore(rows *sql.Rows, m *Memory, score *float64) error {
	var (
		sessionID     sql.NullInt64
		sprintID      sql.NullInt64
		episodeID     sql.NullInt64
		tagsRaw       sql.NullString
		snippet       sql.NullString
		lastHitAt     sql.NullString
		invalidatedAt sql.NullString
		invalidatedBy sql.NullInt64
		createdAt     string
		contentHash   sql.NullString
	)
	err := rows.Scan(
		&m.ID, &m.ProjectID, &sessionID, &sprintID, &episodeID, &m.Type, &m.Scope, &m.Source, &m.Content,
		&tagsRaw, &snippet, &m.Confidence, &m.Hits, &lastHitAt, &m.Vitality,
		&createdAt, &invalidatedAt, &invalidatedBy, &contentHash, score,
	)
	if err != nil {
		return err
	}
	if sessionID.Valid {
		m.SessionID = &sessionID.Int64
	}
	if sprintID.Valid {
		m.SprintID = &sprintID.Int64
	}
	if episodeID.Valid {
		m.EpisodeID = &episodeID.Int64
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
	if contentHash.Valid {
		m.ContentHash = contentHash.String
	}
	return nil
}

// MemoryByID devuelve una memoria por su ID o ErrNotFound si no existe.
func (r *MemoryRepo) MemoryByID(ctx context.Context, id int64) (Memory, error) {
	if id <= 0 {
		return Memory{}, fmt.Errorf("%w: memory id inválido %d", ErrInvalid, id)
	}
	var m Memory
	err := scanMemory(r.db.QueryRowContext(ctx,
		`SELECT `+memoryColumns+` FROM memories WHERE id = ?`, id), &m)
	if errors.Is(err, sql.ErrNoRows) {
		return Memory{}, fmt.Errorf("%w: memoria %d", ErrNotFound, id)
	}
	if err != nil {
		return Memory{}, fmt.Errorf("store: memory by id %d: %w", id, err)
	}
	return m, nil
}

// ProjectMemories devuelve las memorias de un proyecto en orden cronológico determinista.
func (r *MemoryRepo) ProjectMemories(ctx context.Context, projectID int64, includeInvalidated bool) ([]Memory, error) {
	if projectID <= 0 {
		return nil, fmt.Errorf("%w: project_id requerido", ErrInvalid)
	}
	q := `SELECT ` + memoryColumns + ` FROM memories WHERE project_id = ?`
	if !includeInvalidated {
		q += ` AND invalidated_at IS NULL`
	}
	q += ` ORDER BY created_at ASC, id ASC`

	rows, err := r.db.QueryContext(ctx, q, projectID)
	if err != nil {
		return nil, fmt.Errorf("store: project memories %d: %w", projectID, err)
	}
	defer rows.Close()

	var out []Memory
	for rows.Next() {
		var m Memory
		if err := scanMemory(rows, &m); err != nil {
			return nil, fmt.Errorf("store: scan project memory: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ExistsByHash indica si ya existe una memoria con el mismo content_hash en el proyecto.
func (r *MemoryRepo) ExistsByHash(ctx context.Context, projectID int64, hash string) (bool, error) {
	h := strings.TrimSpace(hash)
	if projectID <= 0 || h == "" {
		return false, nil
	}
	var exists int
	err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM memories WHERE project_id = ? AND content_hash = ?)`,
		projectID, h,
	).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("store: exists by hash proyecto %d: %w", projectID, err)
	}
	return exists == 1, nil
}

// SupersedeMemory marca oldID como invalidada por newID dentro de una transacción
// verificando existencia, mismo proyecto y ausencia de invalidación previa.
func (r *MemoryRepo) SupersedeMemory(ctx context.Context, oldID, newID int64, at time.Time) error {
	if oldID <= 0 || newID <= 0 || oldID == newID {
		return fmt.Errorf("%w: ids inválidos para superseder (%d -> %d)", ErrInvalid, oldID, newID)
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin supersede: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		oldProj int64
		oldInv  sql.NullString
	)
	err = tx.QueryRowContext(ctx, `SELECT project_id, invalidated_at FROM memories WHERE id = ?`, oldID).Scan(&oldProj, &oldInv)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: memoria %d", ErrNotFound, oldID)
	}
	if err != nil {
		return fmt.Errorf("store: lookup old memoria %d: %w", oldID, err)
	}
	if oldInv.Valid {
		return fmt.Errorf("%w: memoria %d ya fue invalidada", ErrInvalid, oldID)
	}

	var newProj int64
	err = tx.QueryRowContext(ctx, `SELECT project_id FROM memories WHERE id = ?`, newID).Scan(&newProj)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: memoria nueva %d", ErrNotFound, newID)
	}
	if err != nil {
		return fmt.Errorf("store: lookup new memoria %d: %w", newID, err)
	}
	if oldProj != newProj {
		return fmt.Errorf("%w: no se puede invalidar entre proyectos distintos (%d vs %d)", ErrInvalid, oldProj, newProj)
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE memories SET invalidated_at = ?, invalidated_by = ? WHERE id = ? AND invalidated_at IS NULL`,
		encodeTime(at), newID, oldID,
	)
	if err != nil {
		return fmt.Errorf("store: supersede %d -> %d: %w", oldID, newID, err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("%w: memoria %d ya fue invalidada", ErrInvalid, oldID)
	}
	return tx.Commit()
}

const maxHistoryDepth = 50

// MemoryHistory reconstruye la cadena de evolución (predecesoras y sucesoras) de
// una memoria sin entrar en bucles ante ciclos y con tope de profundidad.
func (r *MemoryRepo) MemoryHistory(ctx context.Context, id int64) ([]Memory, error) {
	root, err := r.MemoryByID(ctx, id)
	if err != nil {
		return nil, err
	}

	visited := map[int64]bool{root.ID: true}
	queue := []Memory{root}
	var out []Memory

	for len(queue) > 0 && len(out) < maxHistoryDepth {
		cur := queue[0]
		queue = queue[1:]
		out = append(out, cur)

		if cur.InvalidatedBy != nil && !visited[*cur.InvalidatedBy] && len(out)+len(queue) < maxHistoryDepth {
			next, err := r.MemoryByID(ctx, *cur.InvalidatedBy)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			if err == nil {
				visited[next.ID] = true
				queue = append(queue, next)
			}
		}

		rows, err := r.db.QueryContext(ctx,
			`SELECT `+memoryColumns+` FROM memories WHERE invalidated_by = ? ORDER BY created_at ASC, id ASC`,
			cur.ID,
		)
		if err != nil {
			return nil, fmt.Errorf("store: history predecessors %d: %w", cur.ID, err)
		}
		for rows.Next() {
			var prev Memory
			if scanErr := scanMemory(rows, &prev); scanErr != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("store: scan predecessor: %w", scanErr)
			}
			if !visited[prev.ID] && len(out)+len(queue) < maxHistoryDepth {
				visited[prev.ID] = true
				queue = append(queue, prev)
			}
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return nil, rowsErr
		}
		_ = rows.Close()
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
