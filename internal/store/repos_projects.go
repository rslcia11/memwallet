package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ProjectRepo son los repos concretos de proyectos (RF-4). Es una
// ADICIÓN del Batch 4 (T-15/T-17) por necesidad real del daemon: los
// endpoints GET /v1/context?root_path= y POST /v1/memories necesitan
// resolver el proyecto sin crear una sesión (el daemon nunca toca SQL —
// ADR-0011). Aditivo: no modifica repos existentes.

// ProjectRepo implementa la resolución por root_path/name y el upsert.
type ProjectRepo struct {
	db *sql.DB
}

// NewProjectRepo construye el repo sobre la conexión del Store.
func NewProjectRepo(db *sql.DB) *ProjectRepo {
	return &ProjectRepo{db: db}
}

// ProjectByID devuelve el proyecto por id (adición Batch 4): el endpoint
// GET /v1/memories?project_id= lo usa para responder 404 cuando el
// proyecto filtrado no existe (design §3, "404 proyecto"). Error:
// ErrNotFound.
func (r *ProjectRepo) ProjectByID(ctx context.Context, id int64) (Project, error) {
	return r.projectWhere(ctx, "id = ?", id)
}

// ProjectByRootPath devuelve el proyecto con root_path exacto. root_path
// es UNIQUE en el esquema (0001_init) — la resolución es no ambigua.
// Errores: ErrInvalid (root_path vacío), ErrNotFound (no existe).
func (r *ProjectRepo) ProjectByRootPath(ctx context.Context, rootPath string) (Project, error) {
	if rootPath == "" {
		return Project{}, fmt.Errorf("%w: root_path vacío", ErrInvalid)
	}
	return r.projectWhere(ctx, "root_path = ?", rootPath)
}

// ProjectByName devuelve el proyecto con name exacto. projects.name NO
// es UNIQUE en v0.1 (nota apply B1 #3): si hay varios, devuelve el más
// reciente (ORDER BY created_at DESC, id DESC LIMIT 1). El daemon lo usa
// como fallback cuando el cliente solo envía project_name (el CLI pasa
// root_path=cwd para evitar la ambigüedad). Errores: ErrInvalid (name
// vacío), ErrNotFound (no existe).
func (r *ProjectRepo) ProjectByName(ctx context.Context, name string) (Project, error) {
	if name == "" {
		return Project{}, fmt.Errorf("%w: name vacío", ErrInvalid)
	}
	// El WHERE lleva ORDER BY: la consulta base es la misma, solo cambia
	// el filtro (constante interna, nunca input del usuario — sin
	// inyección posible; los valores van como parámetros).
	return r.projectWhere(ctx, "name = ? ORDER BY created_at DESC, id DESC LIMIT 1", name)
}

// UpsertProject crea el proyecto si no existe (por root_path) o actualiza
// su name al último valor — la misma semántica del upsert de
// CreateSession, expuesta para POST /v1/memories con root_path (B1 #3:
// el CLI pasa root_path=cwd; sin esto una nota anterior a la primera
// sesión no tendría proyecto al cual attacharse).
func (r *ProjectRepo) UpsertProject(ctx context.Context, name, rootPath string) (Project, error) {
	if name == "" || rootPath == "" {
		return Project{}, fmt.Errorf("%w: name/root_path son requeridos", ErrInvalid)
	}
	var p Project
	var created string
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO projects (name, root_path, created_at) VALUES (?, ?, ?)
		ON CONFLICT(root_path) DO UPDATE SET name = excluded.name
		RETURNING id, name, root_path, created_at`, name, rootPath, encodeTime(time.Now().UTC()),
	).Scan(&p.ID, &p.Name, &p.RootPath, &created)
	if err != nil {
		return Project{}, fmt.Errorf("store: upsert proyecto %q: %w", rootPath, err)
	}
	if p.CreatedAt, err = decodeTime(created); err != nil {
		return Project{}, err
	}
	return p, nil
}

// projectWhere ejecuta la consulta base de proyectos con el WHERE dado.
// La consulta se valida en la migración 0001 (id/name/root_path NOT NULL).
func (r *ProjectRepo) projectWhere(ctx context.Context, where string, arg any) (Project, error) {
	var p Project
	var created string
	err := r.db.QueryRowContext(ctx,
		`SELECT id, name, root_path, created_at FROM projects WHERE `+where, arg,
	).Scan(&p.ID, &p.Name, &p.RootPath, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, fmt.Errorf("%w: proyecto", ErrNotFound)
	}
	if err != nil {
		return Project{}, fmt.Errorf("store: buscar proyecto: %w", err)
	}
	if p.CreatedAt, err = decodeTime(created); err != nil {
		return Project{}, err
	}
	return p, nil
}
