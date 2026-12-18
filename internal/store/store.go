// Package store es la capa de datos de memwallet: Open() de SQLite sin CGo,
// runner de migraciones versionadas y repos concretos (SQL). Importa solo
// stdlib + modernc.org/sqlite — NO depende de ningún paquete interno
// (dependencias hacia adentro, AGENTS.md).
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	// ADR-0002: driver SQLite puro Go (sin CGo, FTS5 disponible).
	// Verificado en docs oficiales vía Context7 (v1.54.0, SQLite 3.53.3).
	_ "modernc.org/sqlite"
)

// driverName es el nombre con el que se registra modernc.org/sqlite.
const driverName = "sqlite"

// Errores centinela del store. El daemon (T-15+) los mapea a códigos HTTP:
// ErrNotFound → 404, ErrAlreadyClosed → 409, ErrInvalid → 422,
// ErrNoContext → 404 no_context. ErrAlreadySynced (guarda-races G4) lo usa
// el syncer de CC para detectar un external_id duplicado insertado por un
// proceso concurrente (T-2).
var (
	ErrNotFound           = errors.New("store: no encontrado")
	ErrAlreadyClosed      = errors.New("store: sesión ya cerrada")
	ErrNoContext          = errors.New("store: sin nota de contexto previa")
	ErrInvalid            = errors.New("store: dato inválido")
	ErrAlreadySynced      = errors.New("store: sesión ya sincronizada (external_id duplicado)")
	ErrActiveSprintExists = errors.New("store: el proyecto ya tiene un sprint activo")
)

// Store envuelve la conexión a la base SQLite global.
type Store struct {
	db *sql.DB
}

// Open abre (o crea) la base en path y aplica los pragmas canónicos
// (ADR-0002, RNF-11): journal_mode=WAL, foreign_keys=1, busy_timeout=5000.
// Los pragmas se aplican por DSN (_pragma), la forma documentada del driver:
// se ejecutan en CADA conexión nueva del pool, que es lo que exige
// foreign_keys y busy_timeout (estado por conexión).
func Open(path string) (*Store, error) {
	db, err := sql.Open(driverName, dsn(path))
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// dsn construye la cadena de conexión con los pragmas del design §2
// (ADR-0002). Usa la forma file: URI para que los paths absolutos de
// Windows (C:/...) y Unix (/tmp/...) sean indistinguibles para el driver.
func dsn(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	u.RawQuery = "_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=busy_timeout(5000)"
	return u.String()
}

// Ping verifica que la conexión a la base esté viva. Lo usa el endpoint
// GET /v1/health (design §3: "500 si DB caída"). ADICIÓN del Batch 4
// (T-17).
func (s *Store) Ping() error {
	return s.db.Ping()
}

// Close cierra el pool de conexiones. Idempotente (database/sql).
func (s *Store) Close() error {
	return s.db.Close()
}

// DB expone el *sql.DB para construir los repos concretos y para tests.
// El dominio (daemon/memory) NUNCA accede a SQL directo (ADR-0011):
// consume las interfaces definidas en el daemon, implementadas por estos
// repos.
func (s *Store) DB() *sql.DB {
	return s.db
}

// --- Helpers de tiempo (design §2: TEXT ISO-8601 UTC, RFC3339Nano) -------

// encodeTime formatea un timestamp como TEXT RFC3339Nano UTC.
func encodeTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// decodeTime parsea un TEXT RFC3339Nano devuelto por SQLite.
func decodeTime(s string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, s)
}

// decodeNullableTime convierte una columna TEXT nullable en *time.Time.
func decodeNullableTime(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid || ns.String == "" {
		return nil, nil
	}
	t, err := decodeTime(ns.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// rowScanner es implementada por *sql.Row y *sql.Rows (scan unificado).
type rowScanner interface {
	Scan(dest ...any) error
}
