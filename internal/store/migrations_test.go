package store

import (
	"path/filepath"
	"testing"
)

// openTempDB abre una base nueva sobre un archivo temporal (las pruebas de
// PRAGMA WAL requieren archivo real, no :memory:).
func openTempDB(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "memwallet-test.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestOpenPragmas verifica los pragmas canónicos de conexión (RNF-11,
// ADR-0002): journal_mode=WAL, foreign_keys=1, busy_timeout=5000.
func TestOpenPragmas(t *testing.T) {
	s := openTempDB(t)

	tests := []struct {
		name string
		sql  string
		want string
	}{
		{"journal_mode WAL", `PRAGMA journal_mode`, "wal"},
		{"foreign_keys activas", `PRAGMA foreign_keys`, "1"},
		{"busy_timeout 5000ms", `PRAGMA busy_timeout`, "5000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			if err := s.db.QueryRow(tt.sql).Scan(&got); err != nil {
				t.Fatalf("query %q error = %v", tt.sql, err)
			}
			if got != tt.want {
				t.Errorf("%s = %q, want %q", tt.sql, got, tt.want)
			}
		})
	}
}

// TestMigrateFromScratch aplica las migraciones sobre una DB nueva (ES-9,
// RNF-3): sin error, versión registrada, esquema completo.
func TestMigrateFromScratch(t *testing.T) {
	s := openTempDB(t)
	if err := s.Migrate(); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}

	// La versión 0001 quedó registrada una sola vez.
	var version int64
	var name string
	if err := s.db.QueryRow(
		`SELECT version, name FROM schema_migrations ORDER BY version`,
	).Scan(&version, &name); err != nil {
		t.Fatalf("schema_migrations vacía: %v", err)
	}
	if version != 1 || name != "0001_init" {
		t.Errorf("schema_migrations = (%d, %q), want (1, \"0001_init\")", version, name)
	}

	// Todas las tablas del design §2 (más schema_migrations del runner).
	wantTables := []string{
		"schema_migrations", "projects", "sprints", "sessions",
		"requests", "memories",
	}
	for _, tbl := range wantTables {
		var cnt int
		err := s.db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl,
		).Scan(&cnt)
		if err != nil {
			t.Fatalf("query tabla %s: %v", tbl, err)
		}
		if cnt != 1 {
			t.Errorf("tabla %s no existe (sqlite_master count = %d)", tbl, cnt)
		}
	}

	// Los 6 índices explícitos del design §2.
	wantIndexes := []string{
		"idx_sessions_project", "idx_requests_session", "idx_requests_ts",
		"idx_memories_project", "idx_memories_session", "idx_memories_invalid",
	}
	for _, idx := range wantIndexes {
		var cnt int
		err := s.db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx,
		).Scan(&cnt)
		if err != nil {
			t.Fatalf("query índice %s: %v", idx, err)
		}
		if cnt != 1 {
			t.Errorf("índice %s no existe", idx)
		}
	}
}

// schemaSnapshot devuelve el conjunto de tablas+índices (nombres) de la DB.
func schemaSnapshot(t *testing.T, s *Store) map[string]bool {
	t.Helper()
	rows, err := s.db.Query(
		`SELECT name FROM sqlite_master WHERE type IN ('table','index') ORDER BY name`)
	if err != nil {
		t.Fatalf("sqlite_master query error = %v", err)
	}
	defer rows.Close()
	snap := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("scan error = %v", err)
		}
		snap[n] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows error = %v", err)
	}
	return snap
}

// TestMigrateIdempotent re-aplica las migraciones N veces y sobre una
// conexión nueva al MISMO archivo: sin error, sin duplicación, esquema
// estable (ES-9, RNF-3).
func TestMigrateIdempotent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "memwallet-idem.db")

	s1, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if err := s1.Migrate(); err != nil {
		t.Fatalf("Migrate() inicial error = %v", err)
	}
	base := schemaSnapshot(t, s1)

	// Re-aplicar N veces sobre la misma conexión.
	for i := 0; i < 5; i++ {
		if err := s1.Migrate(); err != nil {
			t.Fatalf("Migrate() re-aplicación %d error = %v", i, err)
		}
	}
	if got := schemaSnapshot(t, s1); !equalSnapshots(base, got) {
		t.Errorf("esquema cambió tras re-aplicar migraciones:\nbase=%v\nactual=%v", base, got)
	}
	_ = s1.Close()

	// Re-aplicar con una conexión nueva al mismo archivo (proceso distinto).
	s2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() 2da conexión error = %v", err)
	}
	defer s2.Close()
	if err := s2.Migrate(); err != nil {
		t.Fatalf("Migrate() 2da conexión error = %v", err)
	}
	if got := schemaSnapshot(t, s2); !equalSnapshots(base, got) {
		t.Errorf("esquema cambió tras re-abrir:\nbase=%v\nactual=%v", base, got)
	}

	// Sin duplicación: sigue habiendo exactamente 1 fila por versión.
	var n int
	if err := s2.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("count schema_migrations error = %v", err)
	}
	if n != 1 {
		t.Errorf("schema_migrations tiene %d filas, want 1", n)
	}
}

// TestMigrateKeepsData verifica que re-aplicar migraciones no borra datos
// existentes (RNF-3: nunca recrear esquema).
func TestMigrateKeepsData(t *testing.T) {
	s := openTempDB(t)
	if err := s.Migrate(); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if _, err := s.db.Exec(
		`INSERT INTO projects (name, root_path, created_at) VALUES (?, ?, ?)`,
		"personal", `C:\projects\personal`, "2026-08-05T21:00:00Z",
	); err != nil {
		t.Fatalf("insert proyecto error = %v", err)
	}

	for i := 0; i < 3; i++ {
		if err := s.Migrate(); err != nil {
			t.Fatalf("Migrate() re-aplicación %d error = %v", i, err)
		}
	}
	var got string
	if err := s.db.QueryRow(
		`SELECT root_path FROM projects WHERE name = 'personal'`,
	).Scan(&got); err != nil {
		t.Fatalf("select proyecto error = %v", err)
	}
	if got != `C:\projects\personal` {
		t.Errorf("root_path = %q, want datos intactos", got)
	}
}

// TestMigrateClosesDB vuelve a abrir y verifica que Migrate() sigue siendo
// idempotente después de Close (sanity de ciclo de vida del Store).
func TestMigrateAfterReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "memwallet-reopen.db")
	s1, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if err := s1.Migrate(); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	_ = s1.Close()

	s2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() tras close error = %v", err)
	}
	defer s2.Close()
	if err := s2.Migrate(); err != nil {
		t.Fatalf("Migrate() tras reopen error = %v", err)
	}
}

func equalSnapshots(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}
