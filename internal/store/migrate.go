package store

import (
	"context"
	"embed"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ADR-0003: migraciones versionadas idempotentes.
// - Archivos numerados NNNN_nombre.sql en migrations/, embebidos con go:embed.
// - Cada migración se aplica en UNA transacción que incluye el INSERT de la
//   versión en schema_migrations: si falla → rollback completo y la versión
//   NO queda registrada (reintento limpio, sin dirty-flag).
// - Versión ya aplicada = skip. Nunca se recrea el esquema (RNF-3).

//go:embed migrations/*.sql
var migrationsFS embed.FS

// migrationsTable es la tabla de versiones aplicadas (design §2).
const createMigrationsTable = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL,
    applied_at TEXT    NOT NULL
);`

// migrationFile es una migración cargada del FS embebido.
type migrationFile struct {
	version int64
	name    string // nombre sin extensión, p.ej. "0001_init"
	path    string
}

// loadMigrations lista las migraciones embebidas, en orden de versión.
func loadMigrations() ([]migrationFile, error) {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return nil, fmt.Errorf("store: leer migraciones: %w", err)
	}
	var files []migrationFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		version, name, ok := parseMigrationName(e.Name())
		if !ok {
			return nil, fmt.Errorf("store: migración %q: prefijo de versión inválido", e.Name())
		}
		files = append(files, migrationFile{version: version, name: name, path: "migrations/" + e.Name()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].version < files[j].version })
	return files, nil
}

// parseMigrationName extrae versión y nombre de "0001_init.sql" → (1, "0001_init").
func parseMigrationName(filename string) (int64, string, bool) {
	base := strings.TrimSuffix(filename, ".sql")
	prefix := base
	if idx := strings.IndexByte(base, '_'); idx >= 0 {
		prefix = base[:idx]
	}
	n, err := strconv.ParseInt(prefix, 10, 64)
	if err != nil || n < 1 {
		return 0, "", false
	}
	return n, base, true
}

// Migrate aplica las migraciones pendientes (idempotente, RNF-3/ES-9).
func (s *Store) Migrate() error {
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, createMigrationsTable); err != nil {
		return fmt.Errorf("store: crear schema_migrations: %w", err)
	}

	files, err := loadMigrations()
	if err != nil {
		return err
	}

	applied, err := s.appliedVersions(ctx)
	if err != nil {
		return err
	}

	for _, m := range files {
		if applied[m.version] {
			continue // versión ya aplicada = skip (idempotente)
		}
		if err := s.applyMigration(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// appliedVersions devuelve el conjunto de versiones ya aplicadas.
func (s *Store) appliedVersions(ctx context.Context) (map[int64]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("store: leer schema_migrations: %w", err)
	}
	defer rows.Close()

	applied := map[int64]bool{}
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("store: scan schema_migrations: %w", err)
		}
		applied[v] = true
	}
	return applied, rows.Err()
}

// applyMigration ejecuta UNA migración completa en una transacción:
// DDL + INSERT de versión. Falla → rollback total (sin dirty-flag).
func (s *Store) applyMigration(ctx context.Context, m migrationFile) error {
	sqlBytes, err := migrationsFS.ReadFile(m.path)
	if err != nil {
		return fmt.Errorf("store: leer %s: %w", m.path, err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin tx %s: %w", m.name, err)
	}
	defer func() { _ = tx.Rollback() }() // no-op tras Commit

	if _, err := tx.ExecContext(ctx, string(sqlBytes)); err != nil {
		return fmt.Errorf("store: aplicar migración %s: %w", m.name, err)
	}
	now := encodeTime(time.Now())
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
		m.version, m.name, now,
	); err != nil {
		return fmt.Errorf("store: registrar migración %s: %w", m.name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit migración %s: %w", m.name, err)
	}
	return nil
}
