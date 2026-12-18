package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SprintRepo persiste el ciclo SCRUM (sprints) y calcula sus métricas
// agregadas de economía de tokens (REQ-S1, REQ-S3).
type SprintRepo struct {
	db *sql.DB
}

// NewSprintRepo construye un SprintRepo sobre la conexión del Store.
func NewSprintRepo(db *sql.DB) *SprintRepo {
	return &SprintRepo{db: db}
}

const sprintSelect = `SELECT id, project_id, COALESCE(goal, ''), status, started_at, closed_at FROM sprints`

func scanSprint(sc rowScanner) (Sprint, error) {
	var (
		sp        Sprint
		startedAt sql.NullString
		closedAt  sql.NullString
	)
	if err := sc.Scan(&sp.ID, &sp.ProjectID, &sp.Goal, &sp.Status, &startedAt, &closedAt); err != nil {
		return Sprint{}, err
	}
	var err error
	if sp.StartedAt, err = decodeNullableTime(startedAt); err != nil {
		return Sprint{}, err
	}
	if sp.ClosedAt, err = decodeNullableTime(closedAt); err != nil {
		return Sprint{}, err
	}
	return sp, nil
}

// StartSprint abre un sprint activo para projectID. El índice UNIQUE parcial
// idx_sprints_active_project garantiza a lo sumo un sprint activo por proyecto
// (REQ-S1): si ya existe uno, devuelve ErrActiveSprintExists.
func (r *SprintRepo) StartSprint(ctx context.Context, projectID int64, goal string, startedAt time.Time) (Sprint, error) {
	goal = strings.TrimSpace(goal)
	if projectID <= 0 || goal == "" {
		return Sprint{}, fmt.Errorf("%w: project_id y goal son requeridos", ErrInvalid)
	}
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	} else {
		startedAt = startedAt.UTC()
	}

	var sp Sprint
	sp.ProjectID = projectID
	sp.Goal = goal
	sp.Status = "active"
	sp.StartedAt = &startedAt

	err := r.db.QueryRowContext(ctx, `
		INSERT INTO sprints (project_id, goal, status, started_at)
		VALUES (?, ?, 'active', ?)
		RETURNING id`, projectID, goal, encodeTime(startedAt)).Scan(&sp.ID)
	if err != nil {
		if isUniqueConstraint(err) {
			return Sprint{}, fmt.Errorf("%w: proyecto %d", ErrActiveSprintExists, projectID)
		}
		return Sprint{}, fmt.Errorf("store: start sprint proyecto %d: %w", projectID, err)
	}
	return sp, nil
}

// ActiveSprint devuelve el sprint con status='active' de projectID, o
// ErrNotFound si no hay ninguno activo.
func (r *SprintRepo) ActiveSprint(ctx context.Context, projectID int64) (Sprint, error) {
	sp, err := scanSprint(r.db.QueryRowContext(ctx,
		sprintSelect+` WHERE project_id = ? AND status = 'active' LIMIT 1`, projectID))
	if errors.Is(err, sql.ErrNoRows) {
		return Sprint{}, fmt.Errorf("%w: sprint activo para proyecto %d", ErrNotFound, projectID)
	}
	if err != nil {
		return Sprint{}, fmt.Errorf("store: active sprint proyecto %d: %w", projectID, err)
	}
	return sp, nil
}

// SprintByID devuelve un sprint por su id (ErrNotFound si no existe).
func (r *SprintRepo) SprintByID(ctx context.Context, id int64) (Sprint, error) {
	sp, err := scanSprint(r.db.QueryRowContext(ctx,
		sprintSelect+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Sprint{}, fmt.Errorf("%w: sprint %d", ErrNotFound, id)
	}
	if err != nil {
		return Sprint{}, fmt.Errorf("store: leer sprint %d: %w", id, err)
	}
	return sp, nil
}

// CloseSprint pasa un sprint activo a 'closed' fijando closed_at. Devuelve
// ErrNotFound si no existe o ErrAlreadyClosed si ya estaba cerrado.
func (r *SprintRepo) CloseSprint(ctx context.Context, id int64, closedAt time.Time) (Sprint, error) {
	sp, err := r.SprintByID(ctx, id)
	if err != nil {
		return Sprint{}, err
	}
	if sp.Status == "closed" {
		return Sprint{}, fmt.Errorf("%w: sprint %d", ErrAlreadyClosed, id)
	}
	if closedAt.IsZero() {
		closedAt = time.Now().UTC()
	} else {
		closedAt = closedAt.UTC()
	}

	if _, err := r.db.ExecContext(ctx,
		`UPDATE sprints SET status = 'closed', closed_at = ? WHERE id = ?`,
		encodeTime(closedAt), id,
	); err != nil {
		return Sprint{}, fmt.Errorf("store: cerrar sprint %d: %w", id, err)
	}
	sp.Status = "closed"
	sp.ClosedAt = &closedAt
	return sp, nil
}

// SprintReport agrega tokens, costos, sesiones, modelos cacheados y conteos
// de memorias del sprint (REQ-S3).
func (r *SprintRepo) SprintReport(ctx context.Context, sprintID int64) (SprintReport, error) {
	sp, err := r.SprintByID(ctx, sprintID)
	if err != nil {
		return SprintReport{}, err
	}

	rep := SprintReport{Sprint: sp}
	if err := r.db.QueryRowContext(ctx,
		`SELECT name FROM projects WHERE id = ?`, sp.ProjectID,
	).Scan(&rep.ProjectName); err != nil {
		return SprintReport{}, fmt.Errorf("store: proyecto de sprint %d: %w", sprintID, err)
	}

	err = r.db.QueryRowContext(ctx, `
		SELECT COUNT(r.id),
		       COALESCE(SUM(r.input_tokens), 0),
		       COALESCE(SUM(r.output_tokens), 0),
		       COALESCE(SUM(r.cached_tokens), 0),
		       COALESCE(SUM(r.cache_write_tokens), 0),
		       COALESCE(SUM(r.cost_usd), 0),
		       COALESCE(AVG(r.cache_hit), 0)
		FROM requests r
		JOIN sessions s ON s.id = r.session_id
		WHERE s.sprint_id = ?`, sprintID).Scan(
		&rep.Requests, &rep.InputTokens, &rep.OutputTokens,
		&rep.CachedTokens, &rep.CacheWriteTokens, &rep.CostUSD, &rep.CacheHitRate,
	)
	if err != nil {
		return SprintReport{}, fmt.Errorf("store: totals sprint %d: %w", sprintID, err)
	}
	if rep.OutputTokens > 0 {
		rep.InputOutputRatio = float64(rep.InputTokens) / float64(rep.OutputTokens)
	}

	if rep.BySession, err = r.reportBySession(ctx, sprintID); err != nil {
		return SprintReport{}, err
	}
	if rep.CachedByModel, err = r.reportCachedByModel(ctx, sprintID); err != nil {
		return SprintReport{}, err
	}
	if err := r.fillMemoryCounts(ctx, sp.ProjectID, sprintID, &rep); err != nil {
		return SprintReport{}, err
	}
	return rep, nil
}

func (r *SprintRepo) reportBySession(ctx context.Context, sprintID int64) ([]SprintSessionStat, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT s.id, s.model, COALESCE(SUM(r.cost_usd), 0), COUNT(r.id)
		FROM sessions s
		LEFT JOIN requests r ON r.session_id = s.id
		WHERE s.sprint_id = ?
		GROUP BY s.id, s.model
		ORDER BY s.id`, sprintID)
	if err != nil {
		return nil, fmt.Errorf("store: sprint %d by_session: %w", sprintID, err)
	}
	defer rows.Close()

	var out []SprintSessionStat
	for rows.Next() {
		var ss SprintSessionStat
		if err := rows.Scan(&ss.SessionID, &ss.Model, &ss.CostUSD, &ss.Requests); err != nil {
			return nil, fmt.Errorf("store: scan sprint session: %w", err)
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

func (r *SprintRepo) reportCachedByModel(ctx context.Context, sprintID int64) ([]ModelCachedTokens, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT s.model, COALESCE(SUM(r.cached_tokens), 0)
		FROM requests r
		JOIN sessions s ON s.id = r.session_id
		WHERE s.sprint_id = ? AND r.cached_tokens > 0
		GROUP BY s.model
		ORDER BY s.model`, sprintID)
	if err != nil {
		return nil, fmt.Errorf("store: sprint %d cached_by_model: %w", sprintID, err)
	}
	defer rows.Close()

	var out []ModelCachedTokens
	for rows.Next() {
		var mc ModelCachedTokens
		if err := rows.Scan(&mc.Model, &mc.CachedTokens); err != nil {
			return nil, fmt.Errorf("store: scan cached_by_model: %w", err)
		}
		out = append(out, mc)
	}
	return out, rows.Err()
}

func (r *SprintRepo) fillMemoryCounts(ctx context.Context, projectID, sprintID int64, rep *SprintReport) error {
	err := r.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN scope = 'project' AND invalidated_at IS NULL
				AND (sprint_id = ? OR session_id IN (SELECT id FROM sessions WHERE sprint_id = ?))
				THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN invalidated_at IS NOT NULL
				AND (sprint_id = ? OR session_id IN (SELECT id FROM sessions WHERE sprint_id = ?))
				THEN 1 ELSE 0 END), 0)
		FROM memories
		WHERE project_id = ?`,
		sprintID, sprintID, sprintID, sprintID, projectID,
	).Scan(&rep.PromotedCount, &rep.ArchivedCount)
	if err != nil {
		return fmt.Errorf("store: memory counts sprint %d: %w", sprintID, err)
	}
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memories WHERE project_id = ? AND invalidated_at IS NULL`,
		projectID,
	).Scan(&rep.ActiveMemoriesCount); err != nil {
		return fmt.Errorf("store: active memories count proyecto %d: %w", projectID, err)
	}
	return nil
}

// activeSprintIDForProject devuelve el id del sprint activo o nil si no existe.
func activeSprintIDForProject(ctx context.Context, db *sql.DB, projectID int64) (*int64, error) {
	var id int64
	err := db.QueryRowContext(ctx,
		`SELECT id FROM sprints WHERE project_id = ? AND status = 'active' LIMIT 1`,
		projectID,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}
