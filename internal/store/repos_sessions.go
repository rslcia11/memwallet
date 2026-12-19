package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	// ADR-0002: driver SQLite puro Go. Error implementa Code() (código
	// extendido de SQLite); se usa en isUniqueConstraint (guarda-races G4,
	// D4). El alias sqlite3 es el patrón del design.
	sqlite3 "modernc.org/sqlite"
	// lib expone las constantes de result codes (2067 = UNIQUE constraint).
	lib "modernc.org/sqlite/lib"
)

// SessionRepo son los repos concretos de sesiones (RF-4, RF-5). Las
// INTERFACES que el daemon consume se definen en internal/daemon (design
// §4): aquí vive solo el SQL.

// SessionRepo implementa CreateSession y CloseSession.
type SessionRepo struct {
	db *sql.DB
}

// NewSessionRepo construye el repo sobre la conexión del Store.
func NewSessionRepo(db *sql.DB) *SessionRepo {
	return &SessionRepo{db: db}
}

// CreateSession registra una sesión (RF-4) con upsert del proyecto por
// root_path: mismo root → mismo proyecto (name actualizado al último valor),
// sesión nueva. started_at = p.StartedAt si no es zero, si no time.Now()
// (G1: el syncer de CC pasa el timestamp real del primer turno, T-2).
// Ante un UNIQUE constraint en external_id (guarda-races G4, D4), si la
// sesión existe por re-consulta → ErrAlreadySynced (el que perdió la
// carrera no agrega turnos).
func (r *SessionRepo) CreateSession(ctx context.Context, p CreateSessionParams) (Session, error) {
	if p.ProjectName == "" || p.RootPath == "" || p.Agent == "" || p.Model == "" {
		return Session{}, fmt.Errorf("%w: project_name/root_path/agent/model son requeridos", ErrInvalid)
	}
	started := p.StartedAt.UTC()
	if p.StartedAt.IsZero() {
		started = time.Now().UTC()
	}
	now := time.Now().UTC()

	normRoot := NormalizeRootPath(p.RootPath)
	var (
		projectID int64
		err       error
	)
	if IsWindowsPath(normRoot) {
		err = r.db.QueryRowContext(ctx,
			`SELECT id FROM projects WHERE LOWER(REPLACE(root_path, '/', '\')) = LOWER(?) ORDER BY id ASC LIMIT 1`,
			normRoot,
		).Scan(&projectID)
		if err == nil {
			_, _ = r.db.ExecContext(ctx, `UPDATE projects SET name = ? WHERE id = ?`, p.ProjectName, projectID)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return Session{}, fmt.Errorf("store: buscar proyecto windows %q: %w", normRoot, err)
		}
	}
	if projectID == 0 {
		err = r.db.QueryRowContext(ctx, `
			INSERT INTO projects (name, root_path, created_at) VALUES (?, ?, ?)
			ON CONFLICT(root_path) DO UPDATE SET name = excluded.name
			RETURNING id`, p.ProjectName, normRoot, encodeTime(now)).Scan(&projectID)
		if err != nil {
			return Session{}, fmt.Errorf("store: upsert proyecto %q: %w", normRoot, err)
		}
	}

	sprintID := p.SprintID
	if sprintID == nil {
		sid, sErr := activeSprintIDForProject(ctx, r.db, projectID)
		if sErr != nil {
			return Session{}, fmt.Errorf("store: buscar sprint activo proyecto %d: %w", projectID, sErr)
		}
		sprintID = sid
	}

	var sess Session
	sess.ProjectID = projectID
	sess.SprintID = sprintID
	sess.Agent = p.Agent
	sess.Model = p.Model
	sess.ExternalID = p.ExternalID
	sess.StartedAt = started
	err = r.db.QueryRowContext(ctx, `
		INSERT INTO sessions (project_id, sprint_id, agent, model, external_id, started_at) VALUES (?, ?, ?, ?, ?, ?)
		RETURNING id`, projectID, sprintID, p.Agent, p.Model, p.ExternalID, encodeTime(started)).Scan(&sess.ID)
	if err != nil {
		if isUniqueConstraint(err) && p.ExternalID != nil {
			if _, err2 := r.SessionByExternalID(ctx, *p.ExternalID); err2 == nil {
				return Session{}, fmt.Errorf("%w: external_id %q", ErrAlreadySynced, *p.ExternalID)
			}
		}
		return Session{}, fmt.Errorf("store: insert sesión: %w", err)
	}
	return sess, nil
}

// isUniqueConstraint detecta el UNIQUE constraint failure del driver
// modernc.org/sqlite (v1.54.0): *Error con Code() = código extendido;
// UNIQUE constraint = lib.SQLITE_CONSTRAINT_UNIQUE (2067). Patrón D4.
func isUniqueConstraint(err error) bool {
	var se *sqlite3.Error
	return errors.As(err, &se) && se.Code() == lib.SQLITE_CONSTRAINT_UNIQUE
}

// sessionSelect es la proyección canónica de la tabla sessions (incluye
// external_id desde 0003): el orden DEBE coincidir con sessionScan.
const sessionSelect = `SELECT id, project_id, sprint_id, agent, model, external_id, started_at, ended_at
	FROM sessions`

// sessionScan mapea una fila de sessionSelect a Session.
func sessionScan(sc rowScanner) (Session, error) {
	var (
		sess     Session
		sprintID sql.NullInt64
		extID    sql.NullString
		started  string
		ended    sql.NullString
	)
	err := sc.Scan(
		&sess.ID, &sess.ProjectID, &sprintID, &sess.Agent, &sess.Model,
		&extID, &started, &ended,
	)
	if err != nil {
		return Session{}, err
	}
	if sprintID.Valid {
		sess.SprintID = &sprintID.Int64
	}
	if extID.Valid {
		sess.ExternalID = &extID.String
	}
	if sess.StartedAt, err = decodeTime(started); err != nil {
		return Session{}, err
	}
	if sess.EndedAt, err = decodeNullableTime(ended); err != nil {
		return Session{}, err
	}
	return sess, nil
}

// SessionByID devuelve la sesión completa (RF-4). Es una ADICIÓN del
// Batch 4 (T-15): el endpoint POST /v1/sessions/{id}/requests la usa
// para conocer el MODEL de la sesión (el request no duplica model, design
// §2) y el estado abierto/cerrado antes de precio. Error: ErrNotFound.
func (r *SessionRepo) SessionByID(ctx context.Context, id int64) (Session, error) {
	sess, err := sessionScan(r.db.QueryRowContext(ctx,
		sessionSelect+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("%w: sesión %d", ErrNotFound, id)
	}
	if err != nil {
		return Session{}, fmt.Errorf("store: leer sesión %d: %w", id, err)
	}
	return sess, nil
}

// SessionByExternalID devuelve la sesión cuyo external_id matchea (D1,
// REQ-14.3): dedupe por sessionId del transcript de CC. Error: ErrNotFound
// si no existe (el índice UNIQUE parcial de 0003 excluye los NULLs).
func (r *SessionRepo) SessionByExternalID(ctx context.Context, externalID string) (Session, error) {
	sess, err := sessionScan(r.db.QueryRowContext(ctx,
		sessionSelect+` WHERE external_id = ?`, externalID))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("%w: external_id %q", ErrNotFound, externalID)
	}
	if err != nil {
		return Session{}, fmt.Errorf("store: leer sesión por external_id %q: %w", externalID, err)
	}
	return sess, nil
}

// CloseSession cierra la sesión (ended_at) y, si note != "", persiste la
// nota de contexto como memoria fact/session/source=shim (RF-5). La nota
// llega YA redactada desde el dominio (RF-13): el store no redacta.
// Error: ErrNotFound si la sesión no existe; ErrAlreadyClosed si ya cerró.
func (r *SessionRepo) CloseSession(ctx context.Context, id int64, note string) (ContextNote, error) {
	var projectID int64
	var endedAt sql.NullString
	err := r.db.QueryRowContext(ctx,
		`SELECT project_id, ended_at FROM sessions WHERE id = ?`, id,
	).Scan(&projectID, &endedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ContextNote{}, fmt.Errorf("%w: sesión %d", ErrNotFound, id)
	}
	if err != nil {
		return ContextNote{}, fmt.Errorf("store: leer sesión %d: %w", id, err)
	}
	if endedAt.Valid {
		return ContextNote{}, fmt.Errorf("%w: sesión %d", ErrAlreadyClosed, id)
	}

	now := time.Now().UTC()
	if _, err := r.db.ExecContext(ctx,
		`UPDATE sessions SET ended_at = ? WHERE id = ?`, encodeTime(now), id,
	); err != nil {
		return ContextNote{}, fmt.Errorf("store: cerrar sesión %d: %w", id, err)
	}

	noteRow := ContextNote{SessionID: id, ProjectID: projectID, CreatedAt: now}
	if note == "" {
		return noteRow, nil
	}
	var mID int64
	sprintID, sErr := activeSprintIDForProject(ctx, r.db, projectID)
	if sErr != nil {
		return ContextNote{}, fmt.Errorf("store: sprint activo para nota: %w", sErr)
	}
	err = r.db.QueryRowContext(ctx, `
		INSERT INTO memories (project_id, session_id, sprint_id, type, scope, source, content, created_at)
		VALUES (?, ?, ?, 'fact', 'session', 'shim', ?, ?)
		RETURNING id`, projectID, id, sprintID, note, encodeTime(now)).Scan(&mID)
	if err != nil {
		return ContextNote{}, fmt.Errorf("store: guardar nota de contexto: %w", err)
	}
	noteRow.ID = mID
	noteRow.Content = note
	return noteRow, nil
}
