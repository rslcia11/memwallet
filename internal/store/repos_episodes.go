package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// EpisodeRepo persiste y consulta episodios detectados en un proyecto.
type EpisodeRepo struct {
	db *sql.DB
}

// NewEpisodeRepo construye el repo de episodios sobre la conexión del Store.
func NewEpisodeRepo(db *sql.DB) *EpisodeRepo {
	return &EpisodeRepo{db: db}
}

var (
	validEpisodeKinds = map[string]bool{
		"friction":     true,
		"breakthrough": true,
		"decision":     true,
	}
	validEpisodeSeverities = map[string]bool{
		"low":    true,
		"medium": true,
		"high":   true,
	}
)

// SaveEpisode inserta un episodio validado y asigna sprint_id activo si viene nil.
func (r *EpisodeRepo) SaveEpisode(ctx context.Context, p SaveEpisodeParams) (Episode, error) {
	if p.ProjectID <= 0 {
		return Episode{}, fmt.Errorf("%w: project_id requerido", ErrInvalid)
	}
	if !validEpisodeKinds[p.Kind] {
		return Episode{}, fmt.Errorf("%w: kind inválido %q", ErrInvalid, p.Kind)
	}
	sev := strings.TrimSpace(p.Severity)
	if sev == "" {
		sev = "medium"
	}
	if !validEpisodeSeverities[sev] {
		return Episode{}, fmt.Errorf("%w: severity inválida %q", ErrInvalid, sev)
	}
	summary := strings.TrimSpace(p.Summary)
	if summary == "" {
		return Episode{}, fmt.Errorf("%w: summary vacío", ErrInvalid)
	}
	if p.SignalCount < 0 {
		return Episode{}, fmt.Errorf("%w: signal_count negativo", ErrInvalid)
	}
	signalsJSON := strings.TrimSpace(p.SignalsJSON)
	if signalsJSON == "" {
		signalsJSON = "[]"
	}

	sprintID := p.SprintID
	if sprintID == nil {
		sid, err := activeSprintIDForProject(ctx, r.db, p.ProjectID)
		if err != nil {
			return Episode{}, fmt.Errorf("store: sprint activo episodio %d: %w", p.ProjectID, err)
		}
		sprintID = sid
	}

	now := time.Now().UTC()
	resolvedInt := 0
	if p.Resolved {
		resolvedInt = 1
	}

	var id int64
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO episodes (project_id, session_id, sprint_id, kind, severity, summary, signal_count, signals_json, resolved, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id`,
		p.ProjectID, p.SessionID, sprintID, p.Kind, sev, summary, p.SignalCount, signalsJSON, resolvedInt, encodeTime(now),
	).Scan(&id)
	if err != nil {
		return Episode{}, fmt.Errorf("store: insert episode: %w", err)
	}

	return Episode{
		ID:          id,
		ProjectID:   p.ProjectID,
		SessionID:   p.SessionID,
		SprintID:    sprintID,
		Kind:        p.Kind,
		Severity:    sev,
		Summary:     summary,
		SignalCount: p.SignalCount,
		SignalsJSON: signalsJSON,
		Resolved:    p.Resolved,
		CreatedAt:   now,
	}, nil
}

// ListEpisodes devuelve los episodios más recientes del proyecto.
func (r *EpisodeRepo) ListEpisodes(ctx context.Context, projectID int64, limit int) ([]Episode, error) {
	if projectID <= 0 {
		return nil, fmt.Errorf("%w: project_id requerido", ErrInvalid)
	}
	if limit <= 0 {
		limit = 20
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, project_id, session_id, sprint_id, kind, severity, summary, signal_count, signals_json, resolved, created_at
		FROM episodes
		WHERE project_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list episodes proyecto %d: %w", projectID, err)
	}
	defer rows.Close()

	var out []Episode
	for rows.Next() {
		var (
			ep        Episode
			sessionID sql.NullInt64
			sprintID  sql.NullInt64
			resolved  int
			createdAt string
		)
		if err := rows.Scan(
			&ep.ID, &ep.ProjectID, &sessionID, &sprintID,
			&ep.Kind, &ep.Severity, &ep.Summary, &ep.SignalCount, &ep.SignalsJSON, &resolved, &createdAt,
		); err != nil {
			return nil, fmt.Errorf("store: scan episode: %w", err)
		}
		if sessionID.Valid {
			ep.SessionID = &sessionID.Int64
		}
		if sprintID.Valid {
			ep.SprintID = &sprintID.Int64
		}
		ep.Resolved = resolved != 0
		if ep.CreatedAt, err = decodeTime(createdAt); err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	return out, rows.Err()
}
