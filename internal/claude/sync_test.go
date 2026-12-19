package claude

import (
	"context"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"testing"
	"time"

	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// sync_test.go — fakes de repos (REQ-14.2/14.3): el syncer define sus
// propias interfaces consumidor (D3), los fakes las implementan y
// registran las llamadas para verificarlas.

// fakeSessionRepo implementa SessionRepo registrando las llamadas.
// createErr fuerza un error en CreateSession (G4: ErrAlreadySynced).
type fakeSessionRepo struct {
	created   []store.CreateSessionParams
	createErr error
	lookup    map[string]store.Session // external_id → sesión existente (re-sync)
	closed    []int64
	closedID  int64 // id de la sesión devuelta por CreateSession
}

func (f *fakeSessionRepo) CreateSession(_ context.Context, p store.CreateSessionParams) (store.Session, error) {
	f.created = append(f.created, p)
	if f.createErr != nil {
		return store.Session{}, f.createErr
	}
	return store.Session{ID: f.closedID, ProjectID: 1, Agent: p.Agent, Model: p.Model, ExternalID: p.ExternalID}, nil
}

func (f *fakeSessionRepo) SessionByExternalID(_ context.Context, externalID string) (store.Session, error) {
	if s, ok := f.lookup[externalID]; ok {
		return s, nil
	}
	return store.Session{}, fmt.Errorf("%w: external_id %q", store.ErrNotFound, externalID)
}

func (f *fakeSessionRepo) CloseSession(_ context.Context, id int64, note string) (store.ContextNote, error) {
	f.closed = append(f.closed, id)
	return store.ContextNote{SessionID: id}, nil
}

// fakeRequestRepo implementa RequestRepo registrando cada AddRequest.
type fakeRequestRepo struct {
	added []store.AddRequestParams
}

func (f *fakeRequestRepo) AddRequest(_ context.Context, p store.AddRequestParams) (store.Request, error) {
	f.added = append(f.added, p)
	return store.Request{ID: int64(len(f.added))}, nil
}

// fakePricer implementa Pricer: $1/M por token total (input+cached+output+
// cache_write); los modelos en noRate devuelven ErrNoRate (fail-soft
// REQ-14.7). El cache write entra en la cuenta: las escrituras también se
// facturan (Bug 2).
type fakePricer struct {
	noRate map[string]bool
}

func (f *fakePricer) Price(modelID string, u wallet.Usage) (wallet.Cost, error) {
	if f.noRate[modelID] {
		return wallet.Cost{}, wallet.ErrNoRate
	}
	return wallet.Cost{
		USD:      float64(u.Input+u.Output+u.Cached+u.CacheWrite) / 1e6,
		CacheHit: u.Cached > 0,
	}, nil
}

// discLogger es un logger que descarta la salida (tests limpios).
func discLogger() *log.Logger {
	return log.New(io.Discard, "", 0)
}

// mustParseTS parsea un RFC3339Nano y corta el test si es inválido.
func mustParseTS(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return ts
}

// newTestSyncer construye un Syncer con fakes y devuelve también los fakes
// para verificar el resultado del sync.
func newTestSyncer(sessions *fakeSessionRepo, requests *fakeRequestRepo, pricer *fakePricer) *Syncer {
	return NewSyncer(SyncDeps{
		Sessions: sessions,
		Requests: requests,
		Pricer:   pricer,
		Logger:   discLogger(),
	})
}

// TestSyncSessionRequisitos cubre los escenarios de REQ-14.2/14.3.
func TestSyncSessionRequisitos(t *testing.T) {
	ctx := context.Background()

	t.Run("sesión CC real → 1 sesión + requests normalizados", func(t *testing.T) {
		path := writeTranscript(t, "sess-1.jsonl", []string{
			// input=100, cache_read=40, cache_creation=10, output=20
			// → anthropic: input=150, cached=40 (SOLO reads), cache_write=10
			// (writes), output=20 (REQ-14.2, Bug 2: writes NO van a Cached)
			assistantLine("claude-opus-4-8", 100, 40, 10, 20, "req-1", "msg-1"),
			assistantLine("claude-opus-4-8", 200, 0, 0, 5, "req-2", "msg-2"),
		})
		sessions := &fakeSessionRepo{closedID: 7}
		requests := &fakeRequestRepo{}
		syncer := newTestSyncer(sessions, requests, &fakePricer{})

		err := syncer.SyncSession(ctx, SyncParams{
			SessionID:      "sess-1",
			TranscriptPath: path,
			Cwd:            `/proyecto/mi-app`,
		})
		if err != nil {
			t.Fatalf("SyncSession() error = %v", err)
		}

		if len(sessions.created) != 1 {
			t.Fatalf("sesiones creadas = %d, want 1", len(sessions.created))
		}
		s := sessions.created[0]
		if s.Agent != "claude-code" {
			t.Errorf("Agent = %q, want claude-code", s.Agent)
		}
		if s.ExternalID == nil || *s.ExternalID != "sess-1" {
			t.Errorf("ExternalID = %v, want &sess-1", s.ExternalID)
		}
		if s.Model != "claude-opus-4-8" {
			t.Errorf("Model = %q, want claude-opus-4-8 (dominante)", s.Model)
		}
		if s.ProjectName != "mi-app" || s.RootPath != `/proyecto/mi-app` {
			t.Errorf("proyecto = %q/%q, want mi-app//proyecto/mi-app", s.ProjectName, s.RootPath)
		}

		if len(requests.added) != 2 {
			t.Fatalf("requests = %d, want 2", len(requests.added))
		}
		// Verificar la normalización del primer turno (REQ-14.2): el input
		// remanente del transcript NO se subfactura.
		r1 := requests.added[0]
		if r1.SessionID != 7 {
			t.Errorf("request[0].SessionID = %d, want 7", r1.SessionID)
		}
		if r1.InputTokens != 150 {
			t.Errorf("request[0].InputTokens = %d, want 150 (total inclusive)", r1.InputTokens)
		}
		if r1.CachedTokens != 40 {
			t.Errorf("request[0].CachedTokens = %d, want 40 (solo cache reads; writes aparte)", r1.CachedTokens)
		}
		if r1.OutputTokens != 20 {
			t.Errorf("request[0].OutputTokens = %d, want 20", r1.OutputTokens)
		}
		if !r1.CacheHit {
			t.Error("request[0].CacheHit = false, want true (cached > 0)")
		}
		if r1.CostUSD == nil {
			t.Fatal("request[0].CostUSD = nil, want costo calculado")
		}
		// fakePricer: $1/M por token total; el write (10) se factura igual.
		want := round6(float64(150+40+10+20) / 1e6)
		if *r1.CostUSD != want {
			t.Errorf("request[0].CostUSD = %v, want %v", *r1.CostUSD, want)
		}
		r2 := requests.added[1]
		if r2.InputTokens != 200 || r2.CachedTokens != 0 || r2.OutputTokens != 5 || r2.CacheHit {
			t.Errorf("request[1] = %+v, want 200/0/5 sin cache", r2)
		}

		// La sesión queda cerrada al final del transcript (REQ-14.3).
		if len(sessions.closed) != 1 || sessions.closed[0] != 7 {
			t.Errorf("cerradas = %v, want [7]", sessions.closed)
		}
	})

	t.Run("subagentes sumados a la misma sesión", func(t *testing.T) {
		main := writeTranscript(t, "sess-2.jsonl", []string{
			assistantLine("claude-opus-4-8", 100, 40, 10, 20, "req-main-1", "msg-main-1"),
		})
		writeSubagent(t, main, "agent-1.jsonl", []string{
			assistantLine("claude-sonnet-4-6", 50, 5, 0, 3, "req-sub-1", "msg-sub-1"),
		})
		writeSubagent(t, main, "agent-2.jsonl", []string{
			assistantLine("claude-sonnet-4-6", 25, 0, 0, 2, "req-sub-2", "msg-sub-2"),
		})
		sessions := &fakeSessionRepo{closedID: 3}
		requests := &fakeRequestRepo{}
		syncer := newTestSyncer(sessions, requests, &fakePricer{})

		if err := syncer.SyncSession(ctx, SyncParams{
			SessionID:      "sess-2",
			TranscriptPath: main,
			Cwd:            "/proyecto",
		}); err != nil {
			t.Fatalf("SyncSession() error = %v", err)
		}

		if len(sessions.created) != 1 {
			t.Fatalf("sesiones creadas = %d, want 1", len(sessions.created))
		}
		if len(requests.added) != 3 {
			t.Fatalf("requests = %d, want 3 (main + 2 subagentes)", len(requests.added))
		}
		for _, r := range requests.added {
			if r.SessionID != 3 {
				t.Errorf("request SessionID = %d, want 3 (misma sesión)", r.SessionID)
			}
		}
		// Modelo más frecuente (D2): opus 1 turno, sonnet 2 turnos.
		if s := sessions.created[0]; s.Model != "claude-sonnet-4-6" {
			t.Errorf("Model = %q, want claude-sonnet-4-6 (más frecuente)", s.Model)
		}
	})

	t.Run("re-sync idempotente por sessionId", func(t *testing.T) {
		path := writeTranscript(t, "sess-3.jsonl", []string{
			assistantLine("claude-opus-4-8", 100, 0, 0, 20, "req-1", "msg-1"),
		})
		sessions := &fakeSessionRepo{
			closedID: 9,
			lookup:   map[string]store.Session{"sess-3": {ID: 9, Agent: "claude-code"}},
		}
		requests := &fakeRequestRepo{}
		syncer := newTestSyncer(sessions, requests, &fakePricer{})

		if err := syncer.SyncSession(ctx, SyncParams{
			SessionID:      "sess-3",
			TranscriptPath: path,
			Cwd:            "/proyecto",
		}); err != nil {
			t.Fatalf("SyncSession() error = %v", err)
		}

		if len(sessions.created) != 0 {
			t.Errorf("sesiones creadas = %d, want 0 (ya sincronizada)", len(sessions.created))
		}
		if len(requests.added) != 0 {
			t.Errorf("requests = %d, want 0 (dedupe por sessionId)", len(requests.added))
		}
		if len(sessions.closed) != 0 {
			t.Errorf("cerradas = %d, want 0", len(sessions.closed))
		}
	})

	t.Run("modelo sin tarifa → cost_usd nil (fail-soft)", func(t *testing.T) {
		path := writeTranscript(t, "sess-4.jsonl", []string{
			assistantLine("claude-opus-4-8", 100, 0, 0, 20, "req-1", "msg-1"),
		})
		sessions := &fakeSessionRepo{closedID: 4}
		requests := &fakeRequestRepo{}
		syncer := newTestSyncer(sessions, requests, &fakePricer{noRate: map[string]bool{"claude-opus-4-8": true}})

		if err := syncer.SyncSession(ctx, SyncParams{
			SessionID:      "sess-4",
			TranscriptPath: path,
			Cwd:            "/proyecto",
		}); err != nil {
			t.Fatalf("SyncSession() error = %v", err)
		}

		if len(requests.added) != 1 {
			t.Fatalf("requests = %d, want 1 (se registra igual)", len(requests.added))
		}
		if requests.added[0].CostUSD != nil {
			t.Errorf("CostUSD = %v, want nil (sin tarifa)", *requests.added[0].CostUSD)
		}
		if requests.added[0].InputTokens != 100 {
			t.Errorf("InputTokens = %d, want 100 (registro sin costo)", requests.added[0].InputTokens)
		}
	})

	t.Run("transcript inexistente → no-op", func(t *testing.T) {
		sessions := &fakeSessionRepo{closedID: 1}
		requests := &fakeRequestRepo{}
		syncer := newTestSyncer(sessions, requests, &fakePricer{})

		err := syncer.SyncSession(ctx, SyncParams{
			SessionID:      "sess-5",
			TranscriptPath: filepath.Join(t.TempDir(), "nunca-existe.jsonl"),
			Cwd:            "/proyecto",
		})
		if err != nil {
			t.Fatalf("SyncSession() error = %v, want nil (no-op best-effort)", err)
		}
		if len(sessions.created) != 0 || len(requests.added) != 0 || len(sessions.closed) != 0 {
			t.Errorf("no-op esperado: created=%d requests=%d closed=%d",
				len(sessions.created), len(requests.added), len(sessions.closed))
		}
	})

	t.Run("cero turnos → no se crea sesión", func(t *testing.T) {
		path := writeTranscript(t, "sess-6.jsonl", []string{
			`{"type":"user","message":{"id":"u1"}}`, // sin usage
		})
		sessions := &fakeSessionRepo{closedID: 1}
		requests := &fakeRequestRepo{}
		syncer := newTestSyncer(sessions, requests, &fakePricer{})

		if err := syncer.SyncSession(ctx, SyncParams{
			SessionID:      "sess-6",
			TranscriptPath: path,
			Cwd:            "/proyecto",
		}); err != nil {
			t.Fatalf("SyncSession() error = %v", err)
		}
		if len(sessions.created) != 0 {
			t.Errorf("sesiones creadas = %d, want 0 (evita model=\"\")", len(sessions.created))
		}
	})

	t.Run("SC-8/SC-9: timestamps reales por turno y started_at del primer turno", func(t *testing.T) {
		ts1 := "2026-08-05T21:00:00.123456789Z"
		ts2 := "2026-08-05T22:30:00Z"
		path := writeTranscript(t, "sess-ts.jsonl", []string{
			assistantLineTS("claude-opus-4-8", ts1, 100, 0, 0, 20, "req-1", "msg-1"),
			assistantLineTS("claude-opus-4-8", ts2, 200, 0, 0, 5, "req-2", "msg-2"),
		})
		sessions := &fakeSessionRepo{closedID: 11}
		requests := &fakeRequestRepo{}
		syncer := newTestSyncer(sessions, requests, &fakePricer{})

		if err := syncer.SyncSession(ctx, SyncParams{
			SessionID: "sess-ts", TranscriptPath: path, Cwd: "/proyecto",
		}); err != nil {
			t.Fatalf("SyncSession() error = %v", err)
		}

		// SC-9: started_at = timestamp del PRIMER turno, no el día del sync.
		if len(sessions.created) != 1 {
			t.Fatalf("sesiones creadas = %d, want 1", len(sessions.created))
		}
		want1 := mustParseTS(t, ts1)
		if !sessions.created[0].StartedAt.Equal(want1) {
			t.Errorf("StartedAt = %v, want %v (día del primer turno)", sessions.created[0].StartedAt, want1)
		}

		// SC-8: cada request aterriza en el día del turno, no en el del sync.
		if len(requests.added) != 2 {
			t.Fatalf("requests = %d, want 2", len(requests.added))
		}
		if !requests.added[0].TS.Equal(want1) {
			t.Errorf("request[0].TS = %v, want %v (día X, no el del sync)", requests.added[0].TS, want1)
		}
		want2 := mustParseTS(t, ts2)
		if !requests.added[1].TS.Equal(want2) {
			t.Errorf("request[1].TS = %v, want %v", requests.added[1].TS, want2)
		}
	})

	t.Run("G4: ErrAlreadySynced → skip sin turnos (no doble conteo)", func(t *testing.T) {
		path := writeTranscript(t, "sess-g4.jsonl", []string{
			assistantLine("claude-opus-4-8", 100, 0, 0, 20, "req-1", "msg-1"),
		})
		// La sesión YA existe: un proceso concurrente (hook SessionEnd) la
		// creó primero y perdió la carrera el scanner (D4).
		sessions := &fakeSessionRepo{closedID: 9, createErr: fmt.Errorf("wrap: %w", store.ErrAlreadySynced)}
		requests := &fakeRequestRepo{}
		syncer := newTestSyncer(sessions, requests, &fakePricer{})

		if err := syncer.SyncSession(ctx, SyncParams{
			SessionID: "sess-g4", TranscriptPath: path, Cwd: "/proyecto",
		}); err != nil {
			t.Fatalf("SyncSession() error = %v, want nil (perdedor de la carrera)", err)
		}
		if len(requests.added) != 0 {
			t.Errorf("requests = %d, want 0 (el concurrente es dueño de la sesión)", len(requests.added))
		}
		if len(sessions.closed) != 0 {
			t.Errorf("cerradas = %d, want 0", len(sessions.closed))
		}
	})

	t.Run("OnSynced recibe metadata y es fail-soft ante error o panic", func(t *testing.T) {
		path := writeTranscript(t, "sess-hook.jsonl", []string{
			assistantLine("claude-opus-4-8", 100, 0, 0, 20, "req-1", "msg-1"),
		})
		var got infoHookCapture
		sessions := &fakeSessionRepo{closedID: 42}
		requests := &fakeRequestRepo{}
		syncer := NewSyncer(SyncDeps{
			Sessions: sessions,
			Requests: requests,
			Pricer:   &fakePricer{},
			OnSynced: func(_ context.Context, info SyncedSessionInfo) error {
				got.called++
				got.info = info
				return fmt.Errorf("boom")
			},
		})
		if err := syncer.SyncSession(ctx, SyncParams{
			SessionID: "sess-hook", TranscriptPath: path, Cwd: "/repo/demo",
		}); err != nil {
			t.Fatalf("SyncSession debe ser fail-soft ante error en OnSynced: %v", err)
		}
		if got.called != 1 || got.info.TranscriptPath != path || got.info.ProjectName != "demo" {
			t.Fatalf("OnSynced info inesperada: %+v", got)
		}

		// También ante panic.
		sessions2 := &fakeSessionRepo{closedID: 43}
		syncerPanic := NewSyncer(SyncDeps{
			Sessions: sessions2,
			Requests: &fakeRequestRepo{},
			Pricer:   &fakePricer{},
			OnSynced: func(context.Context, SyncedSessionInfo) error {
				panic("unexpected panic")
			},
		})
		if err := syncerPanic.SyncSession(ctx, SyncParams{
			SessionID: "sess-panic", TranscriptPath: path, Cwd: "/repo/demo",
		}); err != nil {
			t.Fatalf("SyncSession debe recuperar panic en OnSynced: %v", err)
		}
	})
}

type infoHookCapture struct {
	called int
	info   SyncedSessionInfo
}
