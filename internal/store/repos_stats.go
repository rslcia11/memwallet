package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// StatsRepo implementa Stats (RF-11).
type StatsRepo struct {
	db *sql.DB
}

// NewStatsRepo construye el repo sobre la conexión del Store.
func NewStatsRepo(db *sql.DB) *StatsRepo {
	return &StatsRepo{db: db}
}

// Stats calcula el agregado de RF-11: totals, cache_hit_rate, by_session y
// by_project, filtrable por proyecto y rango de tiempo (ts del request).
// cache_hit_rate = fracción de requests con cache_hit=1 sobre el total.
func (r *StatsRepo) Stats(ctx context.Context, q StatsQuery) (Stats, error) {
	where, args := statsWhere(q)

	var st Stats
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(r.id),
		       COALESCE(SUM(r.input_tokens), 0),
		       COALESCE(SUM(r.output_tokens), 0),
		       COALESCE(SUM(r.cached_tokens), 0),
		       COALESCE(SUM(r.cost_usd), 0),
		       COALESCE(AVG(r.cache_hit), 0)
		FROM requests r
		JOIN sessions s ON s.id = r.session_id`+where,
		args...).Scan(&st.Totals.Requests, &st.Totals.InputTokens, &st.Totals.OutputTokens,
		&st.Totals.CachedTokens, &st.Totals.CostUSD, &st.CacheHitRate)
	if err != nil {
		return st, fmt.Errorf("store: totals: %w", err)
	}

	if st.BySession, err = r.statsBySession(ctx, where, args); err != nil {
		return st, err
	}
	if st.ByProject, err = r.statsByProject(ctx, where, args); err != nil {
		return st, err
	}
	return st, nil
}

// statsBySession agrega costo/requests por sesión (solo sesiones con
// requests), en orden de id.
func (r *StatsRepo) statsBySession(ctx context.Context, where string, args []any) ([]SessionStat, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT s.id, s.model, COALESCE(SUM(r.cost_usd), 0), COUNT(r.id)
		FROM requests r
		JOIN sessions s ON s.id = r.session_id`+where+`
		GROUP BY s.id, s.model
		ORDER BY s.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: stats by_session: %w", err)
	}
	defer rows.Close()

	var out []SessionStat
	for rows.Next() {
		var ss SessionStat
		if err := rows.Scan(&ss.SessionID, &ss.Model, &ss.CostUSD, &ss.Requests); err != nil {
			return nil, fmt.Errorf("store: scan by_session: %w", err)
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

// statsByProject agrega costo por proyecto (solo proyectos con requests).
func (r *StatsRepo) statsByProject(ctx context.Context, where string, args []any) ([]ProjectStat, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT p.id, p.name, COALESCE(SUM(r.cost_usd), 0)
		FROM requests r
		JOIN sessions s ON s.id = r.session_id
		JOIN projects p ON p.id = s.project_id`+where+`
		GROUP BY p.id, p.name
		ORDER BY p.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: stats by_project: %w", err)
	}
	defer rows.Close()

	var out []ProjectStat
	for rows.Next() {
		var ps ProjectStat
		if err := rows.Scan(&ps.ProjectID, &ps.Name, &ps.CostUSD); err != nil {
			return nil, fmt.Errorf("store: scan by_project: %w", err)
		}
		out = append(out, ps)
	}
	return out, rows.Err()
}

// statsWhere construye el WHERE dinámico de Stats. Los filtros referencian
// s.project_id (sesión) y r.ts (request) — todas las queries agregan el
// JOIN a sessions, por eso los prefijos son válidos en las 3 consultas.
func statsWhere(q StatsQuery) (string, []any) {
	var conds []string
	var args []any
	if q.ProjectID != nil {
		conds = append(conds, "s.project_id = ?")
		args = append(args, *q.ProjectID)
	}
	if q.From != nil {
		conds = append(conds, "r.ts >= ?")
		args = append(args, encodeTime(*q.From))
	}
	if q.To != nil {
		conds = append(conds, "r.ts <= ?")
		args = append(args, encodeTime(*q.To))
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// DailyStats devuelve el agregado diario UTC estilo ccusage ordenado por fecha ascendente.
func (r *StatsRepo) DailyStats(ctx context.Context, q DailyStatsQuery) ([]DailyStat, error) {
	sq := StatsQuery{ProjectID: q.ProjectID, From: q.From, To: q.To}
	if q.Days > 0 && sq.From == nil {
		now := time.Now().UTC()
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -(q.Days - 1))
		sq.From = &start
	}
	where, args := statsWhere(sq)
	rows, err := r.db.QueryContext(ctx, `
		SELECT substr(r.ts, 1, 10) AS day,
		       COUNT(r.id),
		       COALESCE(SUM(r.input_tokens), 0),
		       COALESCE(SUM(r.output_tokens), 0),
		       COALESCE(SUM(r.cached_tokens), 0),
		       COALESCE(SUM(r.cache_write_tokens), 0),
		       COALESCE(SUM(r.cost_usd), 0),
		       COALESCE(AVG(r.cache_hit), 0)
		FROM requests r
		JOIN sessions s ON s.id = r.session_id`+where+`
		GROUP BY day
		ORDER BY day ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: daily stats: %w", err)
	}
	defer rows.Close()

	var out []DailyStat
	for rows.Next() {
		var ds DailyStat
		if err := rows.Scan(
			&ds.Date, &ds.Requests, &ds.InputTokens, &ds.OutputTokens,
			&ds.CachedTokens, &ds.CacheWriteTokens, &ds.CostUSD, &ds.CacheHitRate,
		); err != nil {
			return nil, fmt.Errorf("store: scan daily stat: %w", err)
		}
		if ds.OutputTokens > 0 {
			ds.IORatio = float64(ds.InputTokens) / float64(ds.OutputTokens)
		}
		out = append(out, ds)
	}
	return out, rows.Err()
}
