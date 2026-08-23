package opencode

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// db_test.go — fixtures y tests de la lectura read-only de opencode.db
// (ADR-0016): el esquema mínimo replicado acá es el verificado empíricamente
// contra la base real del founder (session.directory/time_updated,
// message.data JSON con tokens desagregados).

type fxSession struct {
	id        string
	directory string
	updated   time.Time
}

type fxMessage struct {
	id                                              string
	sessionID                                       string
	model                                           string
	role                                            string
	completed                                       time.Time // zero → "time.completed" ausente (mensaje sin terminar)
	input, output, reasoning, cacheRead, cacheWrite int
	rawOverride                                     string // si != "", ignora los demás campos y usa este JSON crudo
}

// buildFixtureDB crea una opencode.db de prueba con el esquema mínimo real
// (session + message) en un temp dir y devuelve su path. Una sola conexión,
// cerrada antes de devolver (evita contención con el OpenReadOnly del test).
func buildFixtureDB(t *testing.T, sessions []fxSession, messages []fxMessage) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open(driverName, "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("sql.Open(%q): %v", path, err)
	}
	defer db.Close()

	const schema = `
CREATE TABLE session (
	id text PRIMARY KEY, project_id text NOT NULL, directory text NOT NULL,
	title text NOT NULL, time_created integer NOT NULL, time_updated integer NOT NULL
);
CREATE TABLE message (
	id text PRIMARY KEY, session_id text NOT NULL,
	time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL
);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("crear esquema fixture: %v", err)
	}
	for _, s := range sessions {
		if _, err := db.Exec(
			`INSERT INTO session (id, project_id, directory, title, time_created, time_updated) VALUES (?, 'p1', ?, 'test', ?, ?)`,
			s.id, s.directory, s.updated.UnixMilli(), s.updated.UnixMilli()); err != nil {
			t.Fatalf("insert session %s: %v", s.id, err)
		}
	}
	for _, m := range messages {
		raw := m.rawOverride
		if raw == "" {
			role := m.role
			if role == "" {
				role = "assistant"
			}
			var completedPart string
			if !m.completed.IsZero() {
				completedPart = fmt.Sprintf(`,"completed":%d`, m.completed.UnixMilli())
			}
			raw = fmt.Sprintf(
				`{"role":%q,"modelID":%q,"time":{"created":1%s},"tokens":{"input":%d,"output":%d,"reasoning":%d,"cache":{"read":%d,"write":%d}}}`,
				role, m.model, completedPart, m.input, m.output, m.reasoning, m.cacheRead, m.cacheWrite)
		}
		ts := m.completed
		if ts.IsZero() {
			ts = time.UnixMilli(1)
		}
		if _, err := db.Exec(
			`INSERT INTO message (id, session_id, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?)`,
			m.id, m.sessionID, ts.UnixMilli(), ts.UnixMilli(), raw); err != nil {
			t.Fatalf("insert message %s: %v", m.id, err)
		}
	}
	return path
}

func TestOpenReadOnlyRequiereArchivoExistente(t *testing.T) {
	_, err := OpenReadOnly(filepath.Join(t.TempDir(), "no-existe.db"))
	if err == nil {
		t.Fatal("OpenReadOnly() de un archivo inexistente = nil error, want error")
	}
}

func TestSessionsOrdenaPorActividad(t *testing.T) {
	t0 := time.UnixMilli(1_700_000_000_000).UTC()
	path := buildFixtureDB(t, []fxSession{
		{id: "ses_b", directory: `C:\proj\b`, updated: t0.Add(2 * time.Hour)},
		{id: "ses_a", directory: `C:\proj\a`, updated: t0},
	}, nil)

	db, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly() error = %v", err)
	}
	defer db.Close()

	sessions, err := db.Sessions(context.Background())
	if err != nil {
		t.Fatalf("Sessions() error = %v", err)
	}
	if len(sessions) != 2 {
		t.Fatalf("Sessions() = %d filas, want 2", len(sessions))
	}
	if sessions[0].ID != "ses_a" || sessions[1].ID != "ses_b" {
		t.Errorf("orden = [%s, %s], want [ses_a, ses_b] (más vieja primero)", sessions[0].ID, sessions[1].ID)
	}
	if !sessions[0].TimeUpdated.Equal(t0) {
		t.Errorf("TimeUpdated = %v, want %v", sessions[0].TimeUpdated, t0)
	}
}

// TestAssistantTurnsFiltraYParsea cubre REQ del scanner: solo turnos
// assistant completados y con JSON válido cuentan; el resto se ignora sin
// romper el scan (best-effort — opencode.db es la base de OTRO programa).
func TestAssistantTurnsFiltraYParsea(t *testing.T) {
	completed := time.UnixMilli(1_786_520_726_114).UTC()
	path := buildFixtureDB(t, []fxSession{{id: "ses_1", directory: `C:\proj`, updated: completed}}, []fxMessage{
		// turno real (datos verificados contra la base del founder).
		{id: "msg_1", sessionID: "ses_1", model: "big-pickle", completed: completed,
			input: 42, output: 573, reasoning: 456, cacheRead: 33664, cacheWrite: 0},
		// role=user: se ignora.
		{id: "msg_2", sessionID: "ses_1", role: "user", completed: completed, input: 999},
		// sin time.completed (streaming/abortado): se ignora.
		{id: "msg_3", sessionID: "ses_1", model: "big-pickle", input: 10, output: 10},
		// JSON corrupto: se ignora sin romper el resto del scan.
		{id: "msg_4", sessionID: "ses_1", rawOverride: `{"role":"assistant",`},
		// turno de otra sesión: no debe aparecer.
		{id: "msg_5", sessionID: "ses_other", model: "big-pickle", completed: completed, input: 1, output: 1},
	})

	db, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly() error = %v", err)
	}
	defer db.Close()

	turns, err := db.AssistantTurns(context.Background(), "ses_1")
	if err != nil {
		t.Fatalf("AssistantTurns() error = %v", err)
	}
	if len(turns) != 1 {
		t.Fatalf("AssistantTurns() = %d turnos, want 1 (got %+v)", len(turns), turns)
	}
	got := turns[0]
	if got.MessageID != "msg_1" || got.Model != "big-pickle" {
		t.Errorf("turn = %+v, want msg_1/big-pickle", got)
	}
	if got.Tokens.Input != 42 || got.Tokens.Output != 573 || got.Tokens.Reasoning != 456 ||
		got.Tokens.Cache.Read != 33664 || got.Tokens.Cache.Write != 0 {
		t.Errorf("tokens = %+v, want input=42 output=573 reasoning=456 cache.read=33664 cache.write=0", got.Tokens)
	}
	if !got.Timestamp.Equal(completed) {
		t.Errorf("Timestamp = %v, want %v", got.Timestamp, completed)
	}
}
