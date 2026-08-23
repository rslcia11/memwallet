package opencode

import (
	"context"
	"fmt"
	"io"
	"log"
	"testing"
	"time"

	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// sync_test.go — fakes de repos (mismo patrón que internal/claude/sync_test.go):
// el syncer define sus propias interfaces consumidor (D3), los fakes las
// implementan y registran las llamadas para verificarlas.

type fakeSessionRepo struct {
	created   []store.CreateSessionParams
	createErr error
	lookup    map[string]store.Session
	closed    []int64
	closedID  int64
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

func (f *fakeSessionRepo) CloseSession(_ context.Context, id int64, _ string) (store.ContextNote, error) {
	f.closed = append(f.closed, id)
	return store.ContextNote{SessionID: id}, nil
}

type fakeRequestRepo struct {
	added []store.AddRequestParams
}

func (f *fakeRequestRepo) AddRequest(_ context.Context, p store.AddRequestParams) (store.Request, error) {
	f.added = append(f.added, p)
	return store.Request{ID: int64(len(f.added))}, nil
}

// fakePricer: $1/M por token total (input+cached+cache_write+output); los
// modelos en noRate devuelven ErrNoRate (fail-soft).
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

func discLogger() *log.Logger { return log.New(io.Discard, "", 0) }

// openTestDB abre opencode.db de solo lectura y la cierra al final del test.
func openTestDB(t *testing.T, dbPath string) *DB {
	t.Helper()
	db, err := OpenReadOnly(dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newTestSyncer(sessions *fakeSessionRepo, requests *fakeRequestRepo, pricer *fakePricer) *Syncer {
	return NewSyncer(SyncDeps{Sessions: sessions, Requests: requests, Pricer: pricer, Logger: discLogger()})
}

func TestSyncSessionCreaSesionYNormalizaTokens(t *testing.T) {
	completed := time.UnixMilli(1_786_520_726_114).UTC()
	path := buildFixtureDB(t,
		[]fxSession{{id: "ses_1", directory: `C:\proj\mi-app`, updated: completed}},
		[]fxMessage{
			// input=42(remanente) + cache.read=33664 + cache.write=0 →
			// Usage.Input=33706; Output=573; Cached=33664; CacheWrite=0.
			{id: "msg_1", sessionID: "ses_1", model: "kimi-k3", completed: completed,
				input: 42, output: 573, reasoning: 456, cacheRead: 33664, cacheWrite: 0},
			// segundo turno, mismo modelo: cache write real (Bug 2, ADR-0015).
			{id: "msg_2", sessionID: "ses_1", model: "kimi-k3", completed: completed.Add(time.Minute),
				input: 100, output: 20, cacheRead: 0, cacheWrite: 500},
		})

	sessions := &fakeSessionRepo{closedID: 7}
	requests := &fakeRequestRepo{}
	syncer := newTestSyncer(sessions, requests, &fakePricer{})
	db := openTestDB(t, path)

	if err := syncer.SyncSession(context.Background(), db, "ses_1", `C:\proj\mi-app`); err != nil {
		t.Fatalf("SyncSession() error = %v", err)
	}

	if len(sessions.created) != 1 {
		t.Fatalf("sesiones creadas = %d, want 1", len(sessions.created))
	}
	s := sessions.created[0]
	if s.Agent != "opencode" {
		t.Errorf("Agent = %q, want opencode", s.Agent)
	}
	if s.ExternalID == nil || *s.ExternalID != "ses_1" {
		t.Errorf("ExternalID = %v, want &ses_1", s.ExternalID)
	}
	if s.ProjectName != "mi-app" {
		t.Errorf("ProjectName = %q, want mi-app", s.ProjectName)
	}
	if s.Model != "kimi-k3" {
		t.Errorf("Model = %q, want kimi-k3", s.Model)
	}
	if !s.StartedAt.Equal(completed) {
		t.Errorf("StartedAt = %v, want %v (primer turno)", s.StartedAt, completed)
	}

	if len(requests.added) != 2 {
		t.Fatalf("requests agregados = %d, want 2", len(requests.added))
	}
	r1 := requests.added[0]
	if r1.InputTokens != 33706 || r1.OutputTokens != 573 || r1.CachedTokens != 33664 {
		t.Errorf("turno 1 = %+v, want input=33706 output=573 cached=33664", r1)
	}
	if !r1.CacheHit {
		t.Error("turno 1: CacheHit = false, want true (cached>0)")
	}
	r2 := requests.added[1]
	// input=100(remanente) + cache.write=500 → Usage.Input=600.
	if r2.InputTokens != 600 || r2.OutputTokens != 20 || r2.CachedTokens != 0 {
		t.Errorf("turno 2 = %+v, want input=600 output=20 cached=0", r2)
	}
	if r2.CacheHit {
		t.Error("turno 2: CacheHit = true, want false (solo cache write, no read)")
	}

	if len(sessions.closed) != 1 || sessions.closed[0] != 7 {
		t.Errorf("closed = %v, want [7]", sessions.closed)
	}
}

func TestSyncSessionFiltraTurnosAbortados(t *testing.T) {
	completed := time.UnixMilli(1_786_520_726_114).UTC()
	path := buildFixtureDB(t,
		[]fxSession{{id: "ses_1", directory: `C:\proj`, updated: completed}},
		[]fxMessage{
			// MessageAbortedError: todos los tokens en cero.
			{id: "msg_1", sessionID: "ses_1", model: "kimi-k3", completed: completed},
		})

	sessions := &fakeSessionRepo{closedID: 1}
	requests := &fakeRequestRepo{}
	syncer := newTestSyncer(sessions, requests, &fakePricer{})
	db := openTestDB(t, path)

	if err := syncer.SyncSession(context.Background(), db, "ses_1", `C:\proj`); err != nil {
		t.Fatalf("SyncSession() error = %v", err)
	}
	if len(sessions.created) != 0 {
		t.Errorf("sesiones creadas = %d, want 0 (sin turnos facturables)", len(sessions.created))
	}
}

func TestSyncSessionIdempotente(t *testing.T) {
	completed := time.UnixMilli(1_786_520_726_114).UTC()
	path := buildFixtureDB(t,
		[]fxSession{{id: "ses_1", directory: `C:\proj`, updated: completed}},
		[]fxMessage{{id: "msg_1", sessionID: "ses_1", model: "kimi-k3", completed: completed, input: 10, output: 10}})

	sessions := &fakeSessionRepo{
		closedID: 1,
		lookup:   map[string]store.Session{"ses_1": {ID: 1, Agent: "opencode"}},
	}
	requests := &fakeRequestRepo{}
	syncer := newTestSyncer(sessions, requests, &fakePricer{})
	db := openTestDB(t, path)

	if err := syncer.SyncSession(context.Background(), db, "ses_1", `C:\proj`); err != nil {
		t.Fatalf("SyncSession() error = %v", err)
	}
	if len(sessions.created) != 0 {
		t.Errorf("sesiones creadas = %d, want 0 (ya sincronizada, skip idempotente)", len(sessions.created))
	}
	if len(requests.added) != 0 {
		t.Errorf("requests agregados = %d, want 0", len(requests.added))
	}
}

func TestSyncSessionFailSoftSinTarifa(t *testing.T) {
	completed := time.UnixMilli(1_786_520_726_114).UTC()
	path := buildFixtureDB(t,
		[]fxSession{{id: "ses_1", directory: `C:\proj`, updated: completed}},
		[]fxMessage{{id: "msg_1", sessionID: "ses_1", model: "modelo-sin-tarifa", completed: completed, input: 10, output: 10}})

	sessions := &fakeSessionRepo{closedID: 1}
	requests := &fakeRequestRepo{}
	syncer := newTestSyncer(sessions, requests, &fakePricer{noRate: map[string]bool{"modelo-sin-tarifa": true}})
	db := openTestDB(t, path)

	if err := syncer.SyncSession(context.Background(), db, "ses_1", `C:\proj`); err != nil {
		t.Fatalf("SyncSession() error = %v", err)
	}
	if len(requests.added) != 1 {
		t.Fatalf("requests agregados = %d, want 1", len(requests.added))
	}
	if requests.added[0].CostUSD != nil {
		t.Errorf("CostUSD = %v, want nil (fail-soft, sin tarifa)", requests.added[0].CostUSD)
	}
}

func TestDominantModel(t *testing.T) {
	turns := []Turn{{Model: "a"}, {Model: "b"}, {Model: "a"}, {Model: ""}}
	if got := dominantModel(turns); got != "a" {
		t.Errorf("dominantModel() = %q, want %q", got, "a")
	}
	if got := dominantModel(nil); got != "" {
		t.Errorf("dominantModel(nil) = %q, want vacío", got)
	}
}
