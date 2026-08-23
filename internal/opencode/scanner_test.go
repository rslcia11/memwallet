package opencode

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"memwallet/internal/store"
)

func newTestScanner(dbPath string, sessions *fakeSessionRepo, requests *fakeRequestRepo) *Scanner {
	syncer := newTestSyncer(sessions, requests, &fakePricer{})
	return NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), DBPath: dbPath})
}

// TestScanRunSincronizaPendientes cubre el flujo feliz: sesión vieja
// (pasó el umbral) y facturable se sincroniza; una sesión reciente
// (dentro del umbral) se saltea.
func TestScanRunSincronizaPendientes(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	recent := time.Now().Add(-1 * time.Hour)
	path := buildFixtureDB(t,
		[]fxSession{
			{id: "ses_old", directory: `C:\proj\a`, updated: old},
			{id: "ses_recent", directory: `C:\proj\b`, updated: recent},
		},
		[]fxMessage{
			{id: "msg_1", sessionID: "ses_old", model: "kimi-k3", completed: old, input: 10, output: 10},
			{id: "msg_2", sessionID: "ses_recent", model: "kimi-k3", completed: recent, input: 10, output: 10},
		})

	sessions := &fakeSessionRepo{closedID: 1}
	requests := &fakeRequestRepo{}
	scanner := newTestScanner(path, sessions, requests)

	res, err := scanner.Run(context.Background(), ScanOptions{})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.Scanned != 2 {
		t.Errorf("Scanned = %d, want 2", res.Scanned)
	}
	if res.Synced != 1 || len(res.Sessions) != 1 || res.Sessions[0] != "ses_old" {
		t.Errorf("Synced/Sessions = %d/%v, want 1/[ses_old]", res.Synced, res.Sessions)
	}
	if res.Skipped != 1 {
		t.Errorf("Skipped = %d, want 1 (ses_recent, dentro del umbral)", res.Skipped)
	}
	if len(sessions.created) != 1 {
		t.Errorf("sesiones creadas = %d, want 1", len(sessions.created))
	}
}

func TestScanRunForceIgnoraUmbral(t *testing.T) {
	recent := time.Now().Add(-1 * time.Minute)
	path := buildFixtureDB(t,
		[]fxSession{{id: "ses_1", directory: `C:\proj`, updated: recent}},
		[]fxMessage{{id: "msg_1", sessionID: "ses_1", model: "kimi-k3", completed: recent, input: 10, output: 10}})

	sessions := &fakeSessionRepo{closedID: 1}
	requests := &fakeRequestRepo{}
	scanner := newTestScanner(path, sessions, requests)

	res, err := scanner.Run(context.Background(), ScanOptions{Force: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.Synced != 1 {
		t.Errorf("Synced = %d, want 1 (--force ignora el umbral)", res.Synced)
	}
}

func TestScanRunDryRunNoEscribe(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	path := buildFixtureDB(t,
		[]fxSession{{id: "ses_1", directory: `C:\proj`, updated: old}},
		[]fxMessage{{id: "msg_1", sessionID: "ses_1", model: "kimi-k3", completed: old, input: 10, output: 10}})

	sessions := &fakeSessionRepo{closedID: 1}
	requests := &fakeRequestRepo{}
	scanner := newTestScanner(path, sessions, requests)

	res, err := scanner.Run(context.Background(), ScanOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.Synced != 1 || len(res.Sessions) != 1 {
		t.Errorf("Synced/Sessions = %d/%v, want 1/[ses_1] (candidata, sin escribir)", res.Synced, res.Sessions)
	}
	if len(sessions.created) != 0 || len(requests.added) != 0 {
		t.Errorf("dry-run escribió: created=%d added=%d, want 0/0", len(sessions.created), len(requests.added))
	}
}

func TestScanRunFiltraPorProject(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	path := buildFixtureDB(t,
		[]fxSession{
			{id: "ses_a", directory: `C:\proj\a`, updated: old},
			{id: "ses_b", directory: `C:\proj\b`, updated: old},
		},
		[]fxMessage{
			{id: "msg_1", sessionID: "ses_a", model: "kimi-k3", completed: old, input: 10, output: 10},
			{id: "msg_2", sessionID: "ses_b", model: "kimi-k3", completed: old, input: 10, output: 10},
		})

	sessions := &fakeSessionRepo{closedID: 1}
	requests := &fakeRequestRepo{}
	scanner := newTestScanner(path, sessions, requests)

	res, err := scanner.Run(context.Background(), ScanOptions{Project: `C:\proj\a`})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.Synced != 1 || res.Sessions[0] != "ses_a" {
		t.Errorf("Synced/Sessions = %d/%v, want 1/[ses_a]", res.Synced, res.Sessions)
	}
	if res.Skipped != 1 {
		t.Errorf("Skipped = %d, want 1 (ses_b filtrada por --project)", res.Skipped)
	}
}

func TestScanRunDedupePorExternalID(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	path := buildFixtureDB(t,
		[]fxSession{{id: "ses_1", directory: `C:\proj`, updated: old}},
		[]fxMessage{{id: "msg_1", sessionID: "ses_1", model: "kimi-k3", completed: old, input: 10, output: 10}})

	// ya sincronizada previamente.
	sessions := &fakeSessionRepo{lookup: map[string]store.Session{"ses_1": {ID: 1, Agent: "opencode"}}}
	requests := &fakeRequestRepo{}
	scanner := newTestScanner(path, sessions, requests)

	res, err := scanner.Run(context.Background(), ScanOptions{})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.Skipped != 1 || res.Synced != 0 {
		t.Errorf("Skipped/Synced = %d/%d, want 1/0 (dedupe)", res.Skipped, res.Synced)
	}
}

// TestScanRunSinDB verifica que un opencode.db inexistente (OpenCode nunca
// se instaló) no rompe el scan: ScanResult cero sin error (el ticker no
// debe explotar por eso, ADR-0016).
func TestScanRunSinDB(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "no-existe", "opencode.db")
	syncer := NewSyncer(SyncDeps{Sessions: &fakeSessionRepo{}, Requests: &fakeRequestRepo{}, Pricer: &fakePricer{}, Logger: discLogger()})
	scanner := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), DBPath: dbPath})

	res, err := scanner.Run(context.Background(), ScanOptions{})
	if err != nil {
		t.Fatalf("Run() error = %v, want nil (db inexistente es no-op)", err)
	}
	if res.Scanned != 0 || res.Synced != 0 || res.Skipped != 0 || res.Errors != 0 || len(res.Sessions) != 0 {
		t.Errorf("Run() = %+v, want ScanResult{}", res)
	}
}
