package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"
)

// --- helpers -------------------------------------------------------------

func setupStore(t *testing.T) *Store {
	t.Helper()
	s := openTempDB(t)
	if err := s.Migrate(); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	return s
}

func mustSession(t *testing.T, repo *SessionRepo, p CreateSessionParams) Session {
	t.Helper()
	s, err := repo.CreateSession(context.Background(), p)
	if err != nil {
		t.Fatalf("CreateSession(%+v) error = %v", p, err)
	}
	return s
}

func mustRequest(t *testing.T, repo *RequestRepo, p AddRequestParams) Request {
	t.Helper()
	r, err := repo.AddRequest(context.Background(), p)
	if err != nil {
		t.Fatalf("AddRequest(%+v) error = %v", p, err)
	}
	return r
}

func mustMemory(t *testing.T, repo *MemoryRepo, p SaveMemoryParams) Memory {
	t.Helper()
	m, err := repo.SaveMemory(context.Background(), p)
	if err != nil {
		t.Fatalf("SaveMemory(%+v) error = %v", p, err)
	}
	return m
}

func almostEqual(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func i64p(v int64) *int64 { return &v }

// TestErrAlreadySyncedSentinel verifica que ErrAlreadySynced existe y que
// errors.Is lo detecta a través de un wrapper (T-1, guarda-races G4): el
// syncer de CC lo usa para detectar un external_id duplicado insertado por
// un proceso concurrente.
func TestErrAlreadySyncedSentinel(t *testing.T) {
	err := fmt.Errorf("wrap: %w", ErrAlreadySynced)
	if !errors.Is(err, ErrAlreadySynced) {
		t.Errorf("errors.Is(%v, ErrAlreadySynced) = false, want true", err)
	}
	if errors.Is(err, ErrInvalid) {
		t.Errorf("errors.Is(%v, ErrInvalid) = true, want false (sentinel distinto)", err)
	}
}

// TestTimeRoundTrip verifica el formato canónico de timestamps
// (design §2: RFC3339Nano UTC, TEXT).
func TestTimeRoundTrip(t *testing.T) {
	inputs := []time.Time{
		time.Date(2026, 8, 5, 21, 0, 0, 0, time.UTC),
		time.Date(2026, 8, 5, 21, 0, 0, 123456789, time.UTC),
		time.Now().UTC(),
	}
	for _, in := range inputs {
		got, err := decodeTime(encodeTime(in))
		if err != nil {
			t.Fatalf("decodeTime(%q) error = %v", encodeTime(in), err)
		}
		if !got.Equal(in) {
			t.Errorf("round-trip = %v, want %v", got, in)
		}
	}
	// El formato almacenado debe ser UTC explícito (sufijo Z).
	if s := encodeTime(inputs[0]); s != "2026-08-05T21:00:00Z" {
		t.Errorf("encodeTime = %q, want %q", s, "2026-08-05T21:00:00Z")
	}
}

// --- SessionRepo ---------------------------------------------------------

// TestCreateSession cubre RF-4: registro de sesión + upsert de proyecto
// por root_path.
func TestCreateSession(t *testing.T) {
	s := setupStore(t)
	repo := NewSessionRepo(s.DB())

	t.Run("crea proyecto y sesión", func(t *testing.T) {
		sess := mustSession(t, repo, CreateSessionParams{
			ProjectName: "personal", RootPath: `C:\projects\personal`,
			Agent: "opencode", Model: "kimi-k3",
		})
		if sess.ID == 0 || sess.ProjectID == 0 {
			t.Fatalf("ids sin asignar: %+v", sess)
		}
		if sess.Agent != "opencode" || sess.Model != "kimi-k3" {
			t.Errorf("sesión = %+v, want agent/model correctos", sess)
		}
		if sess.StartedAt.IsZero() {
			t.Error("started_at sin asignar")
		}
		// Verificado en SQL directo (test): formato RFC3339Nano UTC.
		var raw string
		if err := s.DB().QueryRow(
			`SELECT started_at FROM sessions WHERE id = ?`, sess.ID).Scan(&raw); err != nil {
			t.Fatalf("select started_at: %v", err)
		}
		if _, err := time.Parse(time.RFC3339Nano, raw); err != nil {
			t.Errorf("started_at %q no es RFC3339Nano: %v", raw, err)
		}
	})

	t.Run("mismo root_path reutiliza el proyecto (upsert)", func(t *testing.T) {
		s1 := mustSession(t, repo, CreateSessionParams{
			ProjectName: "personal", RootPath: `C:\projects\personal`,
			Agent: "claude-code", Model: "claude-sonnet-5",
		})
		s2 := mustSession(t, repo, CreateSessionParams{
			ProjectName: "personal (renombrado)", RootPath: `C:\projects\personal`,
			Agent: "opencode", Model: "kimi-k3",
		})
		if s1.ProjectID != s2.ProjectID {
			t.Errorf("project_id cambió: %d vs %d, want mismo proyecto", s1.ProjectID, s2.ProjectID)
		}
		if s1.ID == s2.ID {
			t.Error("sesiones distintas deberían tener id distinto")
		}
		// El nombre del proyecto se actualiza al último valor (upsert).
		var name string
		if err := s.DB().QueryRow(
			`SELECT name FROM projects WHERE id = ?`, s1.ProjectID).Scan(&name); err != nil {
			t.Fatalf("select name: %v", err)
		}
		if name != "personal (renombrado)" {
			t.Errorf("name = %q, want actualizado por upsert", name)
		}
	})

	t.Run("root_path distinto crea proyecto distinto", func(t *testing.T) {
		a := mustSession(t, repo, CreateSessionParams{
			ProjectName: "a", RootPath: `C:\projects\a`, Agent: "opencode", Model: "m",
		})
		b := mustSession(t, repo, CreateSessionParams{
			ProjectName: "b", RootPath: `C:\projects\b`, Agent: "opencode", Model: "m",
		})
		if a.ProjectID == b.ProjectID {
			t.Error("root_path distintos deberían dar proyectos distintos")
		}
	})

	t.Run("params incompletos dan ErrInvalid", func(t *testing.T) {
		if _, err := repo.CreateSession(context.Background(), CreateSessionParams{
			ProjectName: "x", RootPath: `C:\x`, Agent: "opencode",
		}); !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid (model vacío)", err)
		}
	})
}

// TestSessionByExternalID cubre el dedupe por external_id (D1, REQ-14.3):
// lookup con ErrNotFound, NULLs fuera del índice, UNIQUE parcial como
// guarda-races de dos SessionEnd concurrentes.
func TestSessionByExternalID(t *testing.T) {
	s := setupStore(t)
	repo := NewSessionRepo(s.DB())

	ext := "d3f1d7e2-1111-4a5b-9c0d-000000000001"
	sess := mustSession(t, repo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "claude-code", Model: "claude-opus-4-8", ExternalID: &ext,
	})

	t.Run("encuentra por external_id", func(t *testing.T) {
		got, err := repo.SessionByExternalID(context.Background(), ext)
		if err != nil {
			t.Fatalf("SessionByExternalID() error = %v", err)
		}
		if got.ID != sess.ID || got.Agent != "claude-code" || got.Model != "claude-opus-4-8" {
			t.Errorf("sesión = %+v, want id %d agent claude-code", got, sess.ID)
		}
		if got.ExternalID == nil || *got.ExternalID != ext {
			t.Errorf("external_id = %v, want %q", got.ExternalID, ext)
		}
	})

	t.Run("external_id inexistente da ErrNotFound", func(t *testing.T) {
		if _, err := repo.SessionByExternalID(context.Background(), "no-existe"); !errors.Is(err, ErrNotFound) {
			t.Errorf("error = %v, want ErrNotFound", err)
		}
	})

	t.Run("sin external_id no matchea (NULL excluido del índice)", func(t *testing.T) {
		if _, err := repo.SessionByExternalID(context.Background(), ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("error = %v, want ErrNotFound", err)
		}
	})

	t.Run("external_id duplicado da ErrAlreadySynced (guarda-races G4, D4)", func(t *testing.T) {
		_, err := repo.CreateSession(context.Background(), CreateSessionParams{
			ProjectName: "personal", RootPath: `C:\projects\personal`,
			Agent: "claude-code", Model: "claude-opus-4-8", ExternalID: &ext,
		})
		if !errors.Is(err, ErrAlreadySynced) {
			t.Errorf("error = %v, want ErrAlreadySynced (re-consulta OK → sentinel)", err)
		}
	})

	t.Run("shim sin external_id la crea y la reporta nil", func(t *testing.T) {
		shim := mustSession(t, repo, CreateSessionParams{
			ProjectName: "personal", RootPath: `C:\projects\personal`,
			Agent: "opencode", Model: "kimi-k3",
		})
		if shim.ExternalID != nil {
			t.Errorf("external_id = %v, want nil (shim)", shim.ExternalID)
		}
		got, err := repo.SessionByID(context.Background(), shim.ID)
		if err != nil {
			t.Fatalf("SessionByID() error = %v", err)
		}
		if got.ExternalID != nil {
			t.Errorf("SessionByID external_id = %v, want nil", got.ExternalID)
		}
	})
}

// TestCreateSessionStartedAt cubre el timestamp real de inicio (G1, T-2):
// StartedAt explícito persiste el valor exacto; zero → time.Now().
func TestCreateSessionStartedAt(t *testing.T) {
	s := setupStore(t)
	repo := NewSessionRepo(s.DB())

	expl := time.Date(2026, 8, 5, 21, 0, 0, 123456789, time.UTC)

	tests := []struct {
		name      string
		startedAt time.Time
		explicit  bool // true → debe persistir el valor exacto de expl
	}{
		{name: "StartedAt explícito persiste", startedAt: expl, explicit: true},
		{name: "StartedAt zero → Now", startedAt: time.Time{}, explicit: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext := "started-" + tt.name
			sess := mustSession(t, repo, CreateSessionParams{
				ProjectName: "personal", RootPath: `C:\projects\personal`,
				Agent: "claude-code", Model: "claude-opus-4-8",
				ExternalID: &ext, StartedAt: tt.startedAt,
			})
			got, err := repo.SessionByID(context.Background(), sess.ID)
			if err != nil {
				t.Fatalf("SessionByID() error = %v", err)
			}
			if tt.explicit {
				if !got.StartedAt.Equal(expl) {
					t.Errorf("started_at = %v, want %v", got.StartedAt, expl)
				}
				return
			}
			// zero → Now: debe ser reciente y distinto del epoch.
			if got.StartedAt.IsZero() {
				t.Fatal("started_at zero, want Now")
			}
			if d := time.Since(got.StartedAt); d < -time.Minute || d > time.Minute {
				t.Errorf("started_at = %v, want cercano a now (Δ=%v)", got.StartedAt, d)
			}
		})
	}
}

// TestCloseSession cubre RF-5: cierre con nota de contexto (fact/session/shim)
// o sin nota.
func TestCloseSession(t *testing.T) {
	s := setupStore(t)
	repo := NewSessionRepo(s.DB())
	sess := mustSession(t, repo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "opencode", Model: "kimi-k3",
	})

	t.Run("cierra con nota de contexto", func(t *testing.T) {
		note, err := repo.CloseSession(context.Background(), sess.ID, "resumen del trabajo")
		if err != nil {
			t.Fatalf("CloseSession() error = %v", err)
		}
		if note.ID == 0 {
			t.Error("context_note_id sin asignar")
		}
		if note.SessionID != sess.ID || note.ProjectID != sess.ProjectID {
			t.Errorf("nota = %+v, want session %d / project %d", note, sess.ID, sess.ProjectID)
		}
		if note.Content != "resumen del trabajo" {
			t.Errorf("content = %q", note.Content)
		}
		// ended_at persistido.
		var ended sql.NullString
		if err := s.DB().QueryRow(`SELECT ended_at FROM sessions WHERE id = ?`, sess.ID).Scan(&ended); err != nil {
			t.Fatalf("select ended_at: %v", err)
		}
		if !ended.Valid {
			t.Error("ended_at NULL, want valor")
		}
		// La nota quedó como memoria fact/session/source shim.
		var mType, mScope, mSource string
		if err := s.DB().QueryRow(
			`SELECT type, scope, source FROM memories WHERE id = ?`, note.ID,
		).Scan(&mType, &mScope, &mSource); err != nil {
			t.Fatalf("select memoria: %v", err)
		}
		if mType != "fact" || mScope != "session" || mSource != "shim" {
			t.Errorf("memoria = (%s,%s,%s), want (fact,session,shim)", mType, mScope, mSource)
		}
	})

	t.Run("cerrar de nuevo da ErrAlreadyClosed", func(t *testing.T) {
		if _, err := repo.CloseSession(context.Background(), sess.ID, ""); !errors.Is(err, ErrAlreadyClosed) {
			t.Errorf("error = %v, want ErrAlreadyClosed", err)
		}
	})

	t.Run("sesión inexistente da ErrNotFound", func(t *testing.T) {
		if _, err := repo.CloseSession(context.Background(), 99999, ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("error = %v, want ErrNotFound", err)
		}
	})

	t.Run("cierra sin nota: sin memoria, id cero", func(t *testing.T) {
		s2 := mustSession(t, repo, CreateSessionParams{
			ProjectName: "personal", RootPath: `C:\projects\personal`,
			Agent: "opencode", Model: "kimi-k3",
		})
		note, err := repo.CloseSession(context.Background(), s2.ID, "")
		if err != nil {
			t.Fatalf("CloseSession() error = %v", err)
		}
		if note.ID != 0 {
			t.Errorf("note.ID = %d, want 0 (sin nota)", note.ID)
		}
		var n int
		if err := s.DB().QueryRow(
			`SELECT COUNT(*) FROM memories WHERE session_id = ?`, s2.ID).Scan(&n); err != nil {
			t.Fatalf("count memories: %v", err)
		}
		if n != 0 {
			t.Errorf("memorias = %d, want 0", n)
		}
	})
}

// --- RequestRepo ---------------------------------------------------------

// TestAddRequest cubre RF-1: persistencia de tokens, costo y cache_hit.
func TestAddRequest(t *testing.T) {
	s := setupStore(t)
	repo := NewRequestRepo(s.DB())
	sess := mustSession(t, NewSessionRepo(s.DB()), CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "opencode", Model: "kimi-k3",
	})
	ts := time.Date(2026, 8, 5, 21, 0, 0, 0, time.UTC)

	t.Run("persiste request completo", func(t *testing.T) {
		cost := 0.0787
		r := mustRequest(t, repo, AddRequestParams{
			SessionID: sess.ID, TS: ts,
			InputTokens: 120000, OutputTokens: 800, CachedTokens: 90000,
			CostUSD: &cost, CacheHit: true,
		})
		if r.ID == 0 {
			t.Fatal("id sin asignar")
		}
		if !r.TS.Equal(ts) {
			t.Errorf("ts = %v, want %v", r.TS, ts)
		}
		// Verificación en SQL directo: columna por columna.
		var (
			costDB    *float64
			cacheHit  int
			rawTS     string
			inp, out  int64
			cached    int64
			sessionID int64
		)
		if err := s.DB().QueryRow(
			`SELECT session_id, ts, input_tokens, output_tokens, cached_tokens, cost_usd, cache_hit
			 FROM requests WHERE id = ?`, r.ID,
		).Scan(&sessionID, &rawTS, &inp, &out, &cached, &costDB, &cacheHit); err != nil {
			t.Fatalf("select request: %v", err)
		}
		if sessionID != sess.ID || inp != 120000 || out != 800 || cached != 90000 || cacheHit != 1 {
			t.Errorf("fila = (%d,%d,%d,%d,hit=%d), want valores insertados", sessionID, inp, out, cached, cacheHit)
		}
		if costDB == nil || !almostEqual(*costDB, 0.0787) {
			t.Errorf("cost_usd = %v, want 0.0787", costDB)
		}
		if _, err := time.Parse(time.RFC3339Nano, rawTS); err != nil {
			t.Errorf("ts %q no es RFC3339Nano: %v", rawTS, err)
		}
	})

	t.Run("cost nil se guarda como NULL (modelo sin tarifa)", func(t *testing.T) {
		r := mustRequest(t, repo, AddRequestParams{
			SessionID: sess.ID, TS: ts, InputTokens: 10, OutputTokens: 5,
		})
		var cost *float64
		if err := s.DB().QueryRow(`SELECT cost_usd FROM requests WHERE id = ?`, r.ID).Scan(&cost); err != nil {
			t.Fatalf("select cost_usd: %v", err)
		}
		if cost != nil {
			t.Errorf("cost_usd = %v, want NULL", *cost)
		}
	})

	t.Run("tokens negativos dan ErrInvalid", func(t *testing.T) {
		_, err := repo.AddRequest(context.Background(), AddRequestParams{
			SessionID: sess.ID, TS: ts, InputTokens: -1,
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid", err)
		}
	})

	t.Run("cost negativo da ErrInvalid", func(t *testing.T) {
		neg := -0.5
		_, err := repo.AddRequest(context.Background(), AddRequestParams{
			SessionID: sess.ID, TS: ts, InputTokens: 1, CostUSD: &neg,
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid", err)
		}
	})

	t.Run("sesión cerrada da ErrAlreadyClosed", func(t *testing.T) {
		s2 := mustSession(t, NewSessionRepo(s.DB()), CreateSessionParams{
			ProjectName: "personal", RootPath: `C:\projects\personal`,
			Agent: "opencode", Model: "kimi-k3",
		})
		if _, err := NewSessionRepo(s.DB()).CloseSession(context.Background(), s2.ID, ""); err != nil {
			t.Fatalf("CloseSession() error = %v", err)
		}
		_, err := repo.AddRequest(context.Background(), AddRequestParams{
			SessionID: s2.ID, TS: ts, InputTokens: 1,
		})
		if !errors.Is(err, ErrAlreadyClosed) {
			t.Errorf("error = %v, want ErrAlreadyClosed", err)
		}
	})

	t.Run("sesión inexistente da ErrNotFound", func(t *testing.T) {
		_, err := repo.AddRequest(context.Background(), AddRequestParams{
			SessionID: 99999, TS: ts, InputTokens: 1,
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("error = %v, want ErrNotFound", err)
		}
	})
}

// --- MemoryRepo ----------------------------------------------------------

// TestSaveMemory cubre la persistencia de memorias (RF-12 base, RF-13:
// el store NUNCA redacta — solo persiste lo que recibe).
func TestSaveMemory(t *testing.T) {
	s := setupStore(t)
	sessRepo := NewSessionRepo(s.DB())
	memRepo := NewMemoryRepo(s.DB())
	sess := mustSession(t, sessRepo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "opencode", Model: "kimi-k3",
	})

	t.Run("guarda memoria con tags", func(t *testing.T) {
		m := mustMemory(t, memRepo, SaveMemoryParams{
			ProjectID: sess.ProjectID, SessionID: &sess.ID,
			Type: "fact", Scope: "session", Source: "manual",
			Content: "nota manual", Tags: []string{"go", "sqlite"},
		})
		if m.ID == 0 {
			t.Fatal("id sin asignar")
		}
		if len(m.Tags) != 2 || m.Tags[0] != "go" || m.Tags[1] != "sqlite" {
			t.Errorf("tags = %v, want [go sqlite]", m.Tags)
		}
		if m.Confidence != 1.0 {
			t.Errorf("confidence = %v, want default 1.0", m.Confidence)
		}
		// Round-trip del JSON en SQL.
		var tagsRaw string
		if err := s.DB().QueryRow(`SELECT tags FROM memories WHERE id = ?`, m.ID).Scan(&tagsRaw); err != nil {
			t.Fatalf("select tags: %v", err)
		}
		if tagsRaw != `["go","sqlite"]` {
			t.Errorf("tags en DB = %q", tagsRaw)
		}
	})

	t.Run("sin tags ni session_id", func(t *testing.T) {
		m := mustMemory(t, memRepo, SaveMemoryParams{
			ProjectID: sess.ProjectID,
			Type:      "fact", Scope: "project", Source: "manual",
			Content: "nota de proyecto",
		})
		var sessionID sql.NullInt64
		var tags sql.NullString
		if err := s.DB().QueryRow(
			`SELECT session_id, tags FROM memories WHERE id = ?`, m.ID,
		).Scan(&sessionID, &tags); err != nil {
			t.Fatalf("select memoria: %v", err)
		}
		if sessionID.Valid || tags.Valid {
			t.Errorf("session_id.Valid=%v tags.Valid=%v, want NULL/NULL", sessionID.Valid, tags.Valid)
		}
	})

	t.Run("type inválido da ErrInvalid", func(t *testing.T) {
		_, err := memRepo.SaveMemory(context.Background(), SaveMemoryParams{
			ProjectID: sess.ProjectID, Type: "rumor", Scope: "session",
			Source: "manual", Content: "x",
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid", err)
		}
	})

	t.Run("scope inválido da ErrInvalid", func(t *testing.T) {
		_, err := memRepo.SaveMemory(context.Background(), SaveMemoryParams{
			ProjectID: sess.ProjectID, Type: "fact", Scope: "galaxy",
			Source: "manual", Content: "x",
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid", err)
		}
	})

	t.Run("source inválido da ErrInvalid", func(t *testing.T) {
		_, err := memRepo.SaveMemory(context.Background(), SaveMemoryParams{
			ProjectID: sess.ProjectID, Type: "fact", Scope: "session",
			Source: "crystal-ball", Content: "x",
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid", err)
		}
	})

	t.Run("confidence fuera de rango da ErrInvalid", func(t *testing.T) {
		_, err := memRepo.SaveMemory(context.Background(), SaveMemoryParams{
			ProjectID: sess.ProjectID, Type: "fact", Scope: "session",
			Source: "manual", Content: "x", Confidence: 1.5,
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid", err)
		}
	})

	t.Run("content vacío da ErrInvalid", func(t *testing.T) {
		_, err := memRepo.SaveMemory(context.Background(), SaveMemoryParams{
			ProjectID: sess.ProjectID, Type: "fact", Scope: "session",
			Source: "manual", Content: "",
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid", err)
		}
	})
}

// TestLatestContext cubre RF-6: última nota fact/session no invalidada
// del proyecto, orden created_at DESC, id DESC.
func TestLatestContext(t *testing.T) {
	s := setupStore(t)
	sessRepo := NewSessionRepo(s.DB())
	memRepo := NewMemoryRepo(s.DB())

	pa := mustSession(t, sessRepo, CreateSessionParams{
		ProjectName: "a", RootPath: `C:\projects\a`, Agent: "opencode", Model: "m",
	})
	pb := mustSession(t, sessRepo, CreateSessionParams{
		ProjectName: "b", RootPath: `C:\projects\b`, Agent: "opencode", Model: "m",
	})

	base := time.Date(2026, 8, 5, 21, 0, 0, 0, time.UTC)
	// Notas del proyecto A, con created_at crecientes (la última gana).
	m1 := mustMemory(t, memRepo, SaveMemoryParams{
		ProjectID: pa.ProjectID, SessionID: &pa.ID,
		Type: "fact", Scope: "session", Source: "shim", Content: "nota 1",
	})
	m2 := mustMemory(t, memRepo, SaveMemoryParams{
		ProjectID: pa.ProjectID, SessionID: &pa.ID,
		Type: "fact", Scope: "session", Source: "shim", Content: "nota 2",
	})
	_ = base
	_ = m1

	// La última por created_at (id mayor, mismo segundo) gana.
	got, err := memRepo.LatestContext(context.Background(), pa.ProjectID)
	if err != nil {
		t.Fatalf("LatestContext() error = %v", err)
	}
	if got.Content != "nota 2" || got.ProjectID != pa.ProjectID {
		t.Errorf("LatestContext = %+v, want nota 2 del proyecto A", got)
	}
	if got.SessionID == nil || *got.SessionID != pa.ID {
		t.Errorf("session_id = %v, want %d", got.SessionID, pa.ID)
	}

	t.Run("ignora no-fact y scope distinto", func(t *testing.T) {
		// Una lesson y una fact/project NO son notas de contexto.
		mustMemory(t, memRepo, SaveMemoryParams{
			ProjectID: pa.ProjectID, SessionID: &pa.ID,
			Type: "lesson", Scope: "session", Source: "manual", Content: "lección",
		})
		mustMemory(t, memRepo, SaveMemoryParams{
			ProjectID: pa.ProjectID, SessionID: &pa.ID,
			Type: "fact", Scope: "project", Source: "manual", Content: "nota de proyecto",
		})
		got, err := memRepo.LatestContext(context.Background(), pa.ProjectID)
		if err != nil {
			t.Fatalf("LatestContext() error = %v", err)
		}
		if got.Content != "nota 2" {
			t.Errorf("content = %q, want seguir siendo 'nota 2'", got.Content)
		}
	})

	t.Run("memoria invalidada queda excluida", func(t *testing.T) {
		// Invalidar m2 vía SQL directo (la invalidación es Fase 2).
		if _, err := s.DB().Exec(
			`UPDATE memories SET invalidated_at = ? WHERE id = ?`,
			encodeTime(time.Now()), m2.ID); err != nil {
			t.Fatalf("invalidar memoria: %v", err)
		}
		got, err := memRepo.LatestContext(context.Background(), pa.ProjectID)
		if err != nil {
			t.Fatalf("LatestContext() error = %v", err)
		}
		if got.Content != "nota 1" {
			t.Errorf("content = %q, want 'nota 1' (m2 invalidada)", got.Content)
		}
	})

	t.Run("proyecto sin notas da ErrNoContext", func(t *testing.T) {
		if _, err := memRepo.LatestContext(context.Background(), pb.ProjectID); !errors.Is(err, ErrNoContext) {
			t.Errorf("error = %v, want ErrNoContext", err)
		}
	})
}

// TestListMemories cubre filtros type/scope/proyecto/sesión + paginación
// con total (endpoint 7 del design).
func TestListMemories(t *testing.T) {
	s := setupStore(t)
	sessRepo := NewSessionRepo(s.DB())
	memRepo := NewMemoryRepo(s.DB())
	sess := mustSession(t, sessRepo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "opencode", Model: "kimi-k3",
	})
	for i := 0; i < 3; i++ {
		mustMemory(t, memRepo, SaveMemoryParams{
			ProjectID: sess.ProjectID, SessionID: &sess.ID,
			Type: "fact", Scope: "session", Source: "manual", Content: "fact",
		})
	}
	mustMemory(t, memRepo, SaveMemoryParams{
		ProjectID: sess.ProjectID, SessionID: &sess.ID,
		Type: "lesson", Scope: "session", Source: "manual", Content: "lesson",
	})
	mustMemory(t, memRepo, SaveMemoryParams{
		ProjectID: sess.ProjectID, SessionID: &sess.ID,
		Type: "fact", Scope: "project", Source: "manual", Content: "fact project",
	})

	t.Run("sin filtros devuelve todo con total", func(t *testing.T) {
		got, err := memRepo.ListMemories(context.Background(), MemoryQuery{})
		if err != nil {
			t.Fatalf("ListMemories() error = %v", err)
		}
		if got.Total != 5 || len(got.Memories) != 5 {
			t.Errorf("total=%d len=%d, want 5/5", got.Total, len(got.Memories))
		}
	})

	t.Run("filtro type con paginación", func(t *testing.T) {
		got, err := memRepo.ListMemories(context.Background(), MemoryQuery{Type: "fact", Limit: 2, Offset: 0})
		if err != nil {
			t.Fatalf("ListMemories() error = %v", err)
		}
		if len(got.Memories) != 2 || got.Total != 4 {
			t.Errorf("len=%d total=%d, want 2/4", len(got.Memories), got.Total)
		}
		// Página 2: 2 restantes.
		got2, err := memRepo.ListMemories(context.Background(), MemoryQuery{Type: "fact", Limit: 2, Offset: 2})
		if err != nil {
			t.Fatalf("ListMemories() error = %v", err)
		}
		if len(got2.Memories) != 2 || got2.Total != 4 {
			t.Errorf("página 2 len=%d total=%d, want 2/4", len(got2.Memories), got2.Total)
		}
	})

	t.Run("filtro scope", func(t *testing.T) {
		got, err := memRepo.ListMemories(context.Background(), MemoryQuery{Scope: "project"})
		if err != nil {
			t.Fatalf("ListMemories() error = %v", err)
		}
		if got.Total != 1 || got.Memories[0].Content != "fact project" {
			t.Errorf("total=%d, want 1 (fact project)", got.Total)
		}
	})

	t.Run("filtro por proyecto y sesión", func(t *testing.T) {
		got, err := memRepo.ListMemories(context.Background(), MemoryQuery{
			ProjectID: &sess.ProjectID, SessionID: &sess.ID,
		})
		if err != nil {
			t.Fatalf("ListMemories() error = %v", err)
		}
		if got.Total != 5 {
			t.Errorf("total=%d, want 5", got.Total)
		}
		// Proyecto inexistente → lista vacía, sin error.
		empty, err := memRepo.ListMemories(context.Background(), MemoryQuery{ProjectID: i64p(99999)})
		if err != nil {
			t.Fatalf("ListMemories() error = %v", err)
		}
		if empty.Total != 0 || len(empty.Memories) != 0 {
			t.Errorf("proyecto inexistente total=%d len=%d, want 0/0", empty.Total, len(empty.Memories))
		}
	})

	t.Run("ordena created_at DESC, id DESC", func(t *testing.T) {
		got, err := memRepo.ListMemories(context.Background(), MemoryQuery{Type: "fact", Scope: "session"})
		if err != nil {
			t.Fatalf("ListMemories() error = %v", err)
		}
		// Mismo segundo → el id mayor (la última insertada) primero.
		if got.Total != 3 {
			t.Fatalf("total = %d, want 3", got.Total)
		}
		if got.Memories[0].ID < got.Memories[1].ID || got.Memories[1].ID < got.Memories[2].ID {
			t.Errorf("orden no descendente por id: %d %d %d",
				got.Memories[0].ID, got.Memories[1].ID, got.Memories[2].ID)
		}
	})
}

// --- StatsRepo -----------------------------------------------------------

// TestStats cubre RF-11: totals + cache_hit_rate + by_session + by_project,
// con filtros project_id y rango de tiempo.
func TestStats(t *testing.T) {
	s := setupStore(t)
	sessRepo := NewSessionRepo(s.DB())
	reqRepo := NewRequestRepo(s.DB())
	statsRepo := NewStatsRepo(s.DB())

	mkSession := func(name, root string) Session {
		return mustSession(t, sessRepo, CreateSessionParams{
			ProjectName: name, RootPath: root, Agent: "opencode", Model: "kimi-k3",
		})
	}
	pa := mkSession("proyecto-a", `C:\a`)
	pb := mkSession("proyecto-b", `C:\b`)
	// pa: sesión 1 → 4 requests (2 hits, 2 miss).
	// pb: sesión 2 → 1 request. Total: 5 requests, 2 hits → rate 0.4.
	cost := func(v float64) *float64 { return &v }
	_ = mustRequest(t, reqRepo, AddRequestParams{SessionID: pa.ID, InputTokens: 100, OutputTokens: 10, CachedTokens: 90, CostUSD: cost(0.1), CacheHit: true})
	_ = mustRequest(t, reqRepo, AddRequestParams{SessionID: pa.ID, InputTokens: 100, OutputTokens: 10, CachedTokens: 80, CostUSD: cost(0.2), CacheHit: true})
	_ = mustRequest(t, reqRepo, AddRequestParams{SessionID: pa.ID, InputTokens: 50, OutputTokens: 5, CostUSD: cost(0.3), CacheHit: false})
	_ = mustRequest(t, reqRepo, AddRequestParams{SessionID: pa.ID, InputTokens: 20, OutputTokens: 2, CostUSD: cost(0.4), CacheHit: false})
	_ = mustRequest(t, reqRepo, AddRequestParams{SessionID: pb.ID, InputTokens: 10, OutputTokens: 1, CostUSD: cost(0.5), CacheHit: false})

	t.Run("totals globales", func(t *testing.T) {
		st, err := statsRepo.Stats(context.Background(), StatsQuery{})
		if err != nil {
			t.Fatalf("Stats() error = %v", err)
		}
		if st.Totals.Requests != 5 {
			t.Errorf("requests = %d, want 5", st.Totals.Requests)
		}
		if st.Totals.InputTokens != 280 || st.Totals.OutputTokens != 28 || st.Totals.CachedTokens != 170 {
			t.Errorf("tokens = (%d,%d,%d), want (280,28,170)",
				st.Totals.InputTokens, st.Totals.OutputTokens, st.Totals.CachedTokens)
		}
		if !almostEqual(st.Totals.CostUSD, 1.5) {
			t.Errorf("cost_usd = %v, want 1.5", st.Totals.CostUSD)
		}
		if !almostEqual(st.CacheHitRate, 0.4) {
			t.Errorf("cache_hit_rate = %v, want 0.4", st.CacheHitRate)
		}
	})

	t.Run("by_session y by_project", func(t *testing.T) {
		st, err := statsRepo.Stats(context.Background(), StatsQuery{})
		if err != nil {
			t.Fatalf("Stats() error = %v", err)
		}
		if len(st.BySession) != 2 {
			t.Fatalf("by_session len = %d, want 2", len(st.BySession))
		}
		// pa: 4 requests (0.1+0.2+0.3+0.4=1.0); pb: 1 request (0.5).
		if st.BySession[0].SessionID != pa.ID || !almostEqual(st.BySession[0].CostUSD, 1.0) || st.BySession[0].Requests != 4 {
			t.Errorf("by_session[0] = %+v, want session %d 1.0/4", st.BySession[0], pa.ID)
		}
		if len(st.ByProject) != 2 {
			t.Fatalf("by_project len = %d, want 2", len(st.ByProject))
		}
		if st.ByProject[0].Name != "proyecto-a" || !almostEqual(st.ByProject[0].CostUSD, 1.0) {
			t.Errorf("by_project[0] = %+v, want proyecto-a 1.0", st.ByProject[0])
		}
	})

	t.Run("filtro por proyecto", func(t *testing.T) {
		st, err := statsRepo.Stats(context.Background(), StatsQuery{ProjectID: &pa.ProjectID})
		if err != nil {
			t.Fatalf("Stats() error = %v", err)
		}
		if st.Totals.Requests != 4 || !almostEqual(st.Totals.CostUSD, 1.0) {
			t.Errorf("totals = (%d, %v), want (4, 1.0)", st.Totals.Requests, st.Totals.CostUSD)
		}
		if len(st.ByProject) != 1 || st.ByProject[0].Name != "proyecto-a" {
			t.Errorf("by_project = %+v, want solo proyecto-a", st.ByProject)
		}
	})

	t.Run("filtro por rango de tiempo", func(t *testing.T) {
		// Todos los requests usan time.Now(): un rango en el pasado no
		// matchea nada.
		from := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
		st, err := statsRepo.Stats(context.Background(), StatsQuery{From: &from, To: &to})
		if err != nil {
			t.Fatalf("Stats() error = %v", err)
		}
		if st.Totals.Requests != 0 || st.CacheHitRate != 0 {
			t.Errorf("rango vacío totals.requests=%d rate=%v, want 0/0",
				st.Totals.Requests, st.CacheHitRate)
		}
		if len(st.BySession) != 0 || len(st.ByProject) != 0 {
			t.Errorf("rango vacío by_session/by_project no vacíos")
		}
	})

	t.Run("sin requests no falla", func(t *testing.T) {
		s2 := setupStore(t)
		st, err := NewStatsRepo(s2.DB()).Stats(context.Background(), StatsQuery{})
		if err != nil {
			t.Fatalf("Stats() error = %v", err)
		}
		if st.Totals.Requests != 0 || st.CacheHitRate != 0 || len(st.BySession) != 0 {
			t.Errorf("DB vacía = %+v, want ceros", st)
		}
	})
}
