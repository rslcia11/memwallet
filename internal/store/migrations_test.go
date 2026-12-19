package store

import (
	"path/filepath"
	"testing"
	"time"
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

	// Las versiones 0001-0005 quedaron registradas una sola vez.
	rows, err := s.db.Query(`SELECT version, name FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("query schema_migrations: %v", err)
	}
	defer rows.Close()
	wantMigrations := []struct {
		version int64
		name    string
	}{
		{1, "0001_init"},
		{2, "0002_memories_source_claude"},
		{3, "0003_sessions_external_id"},
		{4, "0004_requests_cache_write_tokens"},
		{5, "0005_fase3_sprints_fts5"},
		{6, "0006_fase3b_episodes_team"},
		{7, "0007_fase5_embeddings"},
	}
	var got int
	for rows.Next() {
		var v int64
		var n string
		if err := rows.Scan(&v, &n); err != nil {
			t.Fatalf("scan schema_migrations: %v", err)
		}
		if got >= len(wantMigrations) {
			t.Errorf("migración extra registrada: (%d, %q)", v, n)
			got++
			continue
		}
		if w := wantMigrations[got]; v != w.version || n != w.name {
			t.Errorf("schema_migrations[%d] = (%d, %q), want (%d, %q)", got, v, n, w.version, w.name)
		}
		got++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows error: %v", err)
	}
	if got != len(wantMigrations) {
		t.Errorf("schema_migrations registradas = %d, want %d", got, len(wantMigrations))
	}

	// Todas las tablas del design §2 (más schema_migrations y memories_fts).
	wantTables := []string{
		"schema_migrations", "projects", "sprints", "sessions",
		"requests", "memories", "memories_fts", "episodes", "memory_embeddings",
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

	// Los índices explícitos del design §2 + 0003 + 0005 + 0006.
	wantIndexes := []string{
		"idx_sessions_project", "idx_requests_session", "idx_requests_ts",
		"idx_memories_project", "idx_memories_session", "idx_memories_invalid",
		"idx_sessions_external_id", "idx_memories_sprint", "idx_sprints_active_project",
		"idx_episodes_project_created", "idx_episodes_session", "idx_memories_project_hash",
		"idx_memory_embeddings_model",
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
	if n != 7 {
		t.Errorf("schema_migrations tiene %d filas, want 7", n)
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

// TestMigrateUpgradeKeepsData verifica el upgrade real 0001 → 0003 (D4,
// REQ-14.6): una DB en la versión 0001 con datos, al aplicar Migrate(),
// conserva los datos (aditivo), amplía el CHECK de memories.source y deja
// el pool con PRAGMA foreign_keys=1 (restaurado tras el FK-off, GOTCHA D4).
func TestMigrateUpgradeKeepsData(t *testing.T) {
	s := openTempDB(t)

	// Aplicar SOLO la migración 0001 + registrar la versión 1 a mano.
	if _, err := s.db.Exec(createMigrationsTable); err != nil {
		t.Fatalf("crear schema_migrations: %v", err)
	}
	b, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		t.Fatalf("ReadFile(0001) error = %v", err)
	}
	if _, err := s.db.Exec(string(b)); err != nil {
		t.Fatalf("aplicar 0001 manual: %v", err)
	}
	if _, err := s.db.Exec(
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES (1, '0001_init', ?)`,
		encodeTime(time.Now()),
	); err != nil {
		t.Fatalf("registrar versión 1: %v", err)
	}

	// Insertar datos de la era 0001 (proyecto + memoria shim) con una
	// invalidación self-referencial: el rebuild de 0002 (DROP de la tabla
	// con FK self-ref) FALLA con foreign_keys=ON — por eso exige FK-off.
	if _, err := s.db.Exec(
		`INSERT INTO projects (id, name, root_path, created_at) VALUES (1, 'personal', ?, ?)`,
		`C:\projects\personal`, encodeTime(time.Now()),
	); err != nil {
		t.Fatalf("insert proyecto: %v", err)
	}
	if _, err := s.db.Exec(
		`INSERT INTO memories (id, project_id, type, scope, source, content, created_at)
		 VALUES (1, 1, 'fact', 'session', 'shim', 'nota de la era 0001', ?)`,
		encodeTime(time.Now()),
	); err != nil {
		t.Fatalf("insert memoria shim: %v", err)
	}
	// m2 invalida a m1 (invalidated_by → memories(id)): con FK ON el DROP
	// de la tabla falla; el runner FK-off es el que permite el rebuild.
	if _, err := s.db.Exec(
		`INSERT INTO memories (id, project_id, type, scope, source, content, invalidated_by, created_at)
		 VALUES (2, 1, 'fact', 'session', 'shim', 'invalida a m1', 1, ?)`,
		encodeTime(time.Now()),
	); err != nil {
		t.Fatalf("insert memoria invalidadora: %v", err)
	}

	// Migrate() aplica 0002 (rebuild con FK-off) y 0003.
	if err := s.Migrate(); err != nil {
		t.Fatalf("Migrate() upgrade error = %v", err)
	}

	// Los datos de la era 0001 siguen intactos.
	var content string
	if err := s.db.QueryRow(`SELECT content FROM memories WHERE id = 1`).Scan(&content); err != nil {
		t.Fatalf("memoria 0001 perdida: %v", err)
	}
	if content != "nota de la era 0001" {
		t.Errorf("content = %q, want intacto", content)
	}

	// El CHECK ampliado acepta 'claude-code' (REQ-14.6).
	if _, err := s.db.Exec(
		`INSERT INTO memories (project_id, type, scope, source, content, created_at)
		 VALUES (1, 'fact', 'session', 'claude-code', 'nota cc', ?)`,
		encodeTime(time.Now()),
	); err != nil {
		t.Errorf("INSERT source='claude-code' error = %v, want OK (CHECK ampliado)", err)
	}

	// Un source inválido sigue rechazado por el CHECK.
	if _, err := s.db.Exec(
		`INSERT INTO memories (project_id, type, scope, source, content, created_at)
		 VALUES (1, 'fact', 'session', 'bogus', 'x', ?)`,
		encodeTime(time.Now()),
	); err == nil {
		t.Error("INSERT source='bogus' = nil error, want CHECK constraint failure")
	}

	// El pool quedó con foreign_keys=1 (restaurado tras el FK-off, D4).
	var fk string
	if err := s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatalf("query PRAGMA foreign_keys: %v", err)
	}
	if fk != "1" {
		t.Errorf("PRAGMA foreign_keys = %q, want 1 (pool restaurado)", fk)
	}

	// La FK sigue ENFORZADA: una memoria con project_id inexistente falla.
	if _, err := s.db.Exec(
		`INSERT INTO memories (project_id, type, scope, source, content, created_at)
		 VALUES (99999, 'fact', 'session', 'shim', 'x', ?)`,
		encodeTime(time.Now()),
	); err == nil {
		t.Error("INSERT con project_id inexistente = nil error, want FK constraint failure")
	}

	// El índice UNIQUE parcial de 0003 existe y permite NULLs duplicados.
	var cnt int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_sessions_external_id'`,
	).Scan(&cnt); err != nil {
		t.Fatalf("query idx_sessions_external_id: %v", err)
	}
	if cnt != 1 {
		t.Error("idx_sessions_external_id no existe")
	}
	// Dos sesiones sin external_id (NULL) no colisionan en el UNIQUE parcial.
	if _, err := s.db.Exec(
		`INSERT INTO sessions (project_id, agent, model, started_at) VALUES (1, 'opencode', 'm', ?),
		 (1, 'opencode', 'm', ?)`,
		encodeTime(time.Now()), encodeTime(time.Now()),
	); err != nil {
		t.Errorf("INSERT sesiones NULL external_id error = %v, want OK (UNIQUE parcial)", err)
	}

	// Migración 0004: requests.cache_write_tokens existe con DEFAULT 0 y CHECK >= 0.
	if _, err := s.db.Exec(
		`INSERT INTO requests (session_id, ts, input_tokens, output_tokens, cached_tokens, cache_write_tokens)
		 VALUES (1, ?, 100, 10, 50, 25)`,
		encodeTime(time.Now()),
	); err != nil {
		t.Errorf("INSERT con cache_write_tokens error = %v, want OK", err)
	}
	if _, err := s.db.Exec(
		`INSERT INTO requests (session_id, ts, input_tokens, output_tokens, cache_write_tokens)
		 VALUES (1, ?, 100, 10, -1)`,
		encodeTime(time.Now()),
	); err == nil {
		t.Error("INSERT cache_write_tokens=-1 = nil error, want CHECK constraint failure")
	}

	// Migración 0005: la memoria preexistente de la era 0001 quedó indexada en memories_fts (rebuild).
	memRepo := NewMemoryRepo(s.db)
	hits, err := memRepo.SearchMemories(t.Context(), MemorySearchQuery{Query: "era"})
	if err != nil {
		t.Fatalf("SearchMemories() error = %v", err)
	}
	if len(hits) != 1 || hits[0].Memory.ID != 1 {
		t.Errorf("SearchMemories('era') = %+v, want memoria #1 de la era 0001", hits)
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
