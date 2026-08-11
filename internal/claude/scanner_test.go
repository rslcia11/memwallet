package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"memwallet/internal/store"
)

// scanner_test.go — fixtures INLINE en dirs temporales (design §testing):
// la estructura de ~/.claude/projects es <proyecto-manglado>/<session>.jsonl
// (G6: solo main, maxdepth 1).

// writeIn escribe líneas a <dir>/<name> creando el directorio si falta.
func writeIn(t *testing.T, dir, name string, lines []string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", dir, err)
	}
	path := filepath.Join(dir, name)
	var data []byte
	for _, l := range lines {
		data = append(data, l...)
		data = append(data, '\n')
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", path, err)
	}
	return path
}

// initLine construye la línea system/init de un transcript (D9: el cwd del
// proyecto sale de acá). ts puede ser "" (sin timestamp). Escapa el cwd con
// json.Marshal (los paths de Windows llevan backslash).
func initLine(cwd, ts string) string {
	cwdJSON, _ := json.Marshal(cwd)
	if ts == "" {
		return `{"type":"system","subtype":"init","cwd":` + string(cwdJSON) + `}`
	}
	tsJSON, _ := json.Marshal(ts)
	return `{"type":"system","subtype":"init","cwd":` + string(cwdJSON) + `,"timestamp":` + string(tsJSON) + `}`
}

// TestProbeTranscript cubre D2: probe de head/tail acotado (64KB) para
// decidir skips sin parsear el transcript completo.
func TestProbeTranscript(t *testing.T) {
	t.Run("cwd del init + último timestamp", func(t *testing.T) {
		path := writeIn(t, t.TempDir(), "probe-1.jsonl", []string{
			initLine(`C:\repo\personal`, "2026-08-05T20:59:00Z"),
			assistantLineTS("claude-opus-4-8", "2026-08-05T21:00:00.123456789Z", 100, 0, 0, 20, "req-1", "msg-1"),
			assistantLineTS("claude-opus-4-8", "2026-08-05T22:30:00Z", 200, 0, 0, 5, "req-2", "msg-2"),
		})
		cwd, last, ok := probeTranscript(path)
		if !ok {
			t.Fatal("ok = false, want true (cwd encontrado)")
		}
		if cwd != `C:\repo\personal` {
			t.Errorf("cwd = %q, want %q", cwd, `C:\repo\personal`)
		}
		want := mustParseTS(t, "2026-08-05T22:30:00Z")
		if !last.Equal(want) {
			t.Errorf("last = %v, want %v (última actividad)", last, want)
		}
	})

	t.Run("cwd con segmento memory/ ignorado en el head", func(t *testing.T) {
		path := writeIn(t, t.TempDir(), "probe-2.jsonl", []string{
			initLine(`C:\repo\personal\.claude\memory\sync`, "2026-08-05T20:00:00Z"),
			initLine(`C:\repo\personal`, "2026-08-05T20:01:00Z"),
			assistantLine("claude-opus-4-8", 100, 0, 0, 20, "req-1", "msg-1"),
		})
		cwd, _, ok := probeTranscript(path)
		if !ok || cwd != `C:\repo\personal` {
			t.Errorf("cwd = %q ok=%v, want %q (memory/ salteado)", cwd, ok, `C:\repo\personal`)
		}
	})

	t.Run("última línea a medio escribir → timestamp previo", func(t *testing.T) {
		path := writeIn(t, t.TempDir(), "probe-3.jsonl", []string{
			initLine(`/repo/p`, ""),
			assistantLineTS("claude-opus-4-8", "2026-08-05T21:00:00Z", 100, 0, 0, 20, "req-1", "msg-1"),
			assistantLineTS("claude-opus-4-8", "2026-08-05T22:00:00Z", 200, 0, 0, 5, "req-2", "msg-2"),
			`{"type":"assistant","requestId":"req-3","timestamp":"2026-08-0`, // sesión activa: línea cortada
		})
		_, last, ok := probeTranscript(path)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		want := mustParseTS(t, "2026-08-05T22:00:00Z")
		if !last.Equal(want) {
			t.Errorf("last = %v, want %v (línea cortada descartada)", last, want)
		}
	})

	t.Run("timestamp inválido en la última línea → se prueba la previa", func(t *testing.T) {
		path := writeIn(t, t.TempDir(), "probe-4.jsonl", []string{
			initLine(`/repo/p`, ""),
			assistantLineTS("claude-opus-4-8", "2026-08-05T21:00:00Z", 100, 0, 0, 20, "req-1", "msg-1"),
			`{"type":"assistant","requestId":"req-2","timestamp":"ayer","message":{"id":"msg-2","model":"m","usage":{"input_tokens":1,"output_tokens":1}}}`,
		})
		_, last, ok := probeTranscript(path)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		want := mustParseTS(t, "2026-08-05T21:00:00Z")
		if !last.Equal(want) {
			t.Errorf("last = %v, want %v (inválido → previa)", last, want)
		}
	})

	t.Run("sin cwd → ok=false", func(t *testing.T) {
		path := writeIn(t, t.TempDir(), "probe-5.jsonl", []string{
			assistantLineTS("claude-opus-4-8", "2026-08-05T21:00:00Z", 100, 0, 0, 20, "req-1", "msg-1"),
		})
		cwd, _, ok := probeTranscript(path)
		if ok {
			t.Errorf("ok = true, want false (sin línea init con cwd)")
		}
		if cwd != "" {
			t.Errorf("cwd = %q, want \"\"", cwd)
		}
	})
}

// newScannerSyncer construye un Syncer con fakes para los tests del scanner
// (el scan no toca la DB: los fakes registran y verifican las escrituras).
func newScannerSyncer() (*Syncer, *fakeSessionRepo, *fakeRequestRepo) {
	sessions := &fakeSessionRepo{closedID: 100}
	requests := &fakeRequestRepo{}
	return newTestSyncer(sessions, requests, &fakePricer{}), sessions, requests
}

// TestScannerRun cubre SC-1..SC-7 del scanner (design D1/D9): dry-run,
// idempotencia, umbral de actividad, --force, solo main, --project, --since.
func TestScannerRun(t *testing.T) {
	ctx := context.Background()

	t.Run("SC-1 dry-run: contabiliza candidatas sin escribir", func(t *testing.T) {
		projectsDir := filepath.Join(t.TempDir(), "projects")
		writeIn(t, filepath.Join(projectsDir, "p1"), "sess-a.jsonl", []string{
			initLine(`/repo/a`, ""),
			assistantLineTS("claude-opus-4-8", "2026-01-01T10:00:00Z", 100, 0, 0, 20, "r1", "m1"),
		})
		writeIn(t, filepath.Join(projectsDir, "p2"), "sess-b.jsonl", []string{
			initLine(`/repo/b`, ""),
			assistantLineTS("claude-opus-4-8", "2026-01-02T10:00:00Z", 200, 0, 0, 5, "r2", "m2"),
		})
		syncer, sessions, requests := newScannerSyncer()
		sc := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), ProjectsDir: projectsDir})

		res, err := sc.Run(ctx, ScanOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if res.Scanned != 2 || res.Synced != 2 || res.Skipped != 0 || res.Errors != 0 {
			t.Errorf("res = %+v, want Scanned=2 Synced=2 Skipped=0 Errors=0", res)
		}
		if len(res.Sessions) != 2 {
			t.Errorf("Sessions = %v, want 2 candidatas", res.Sessions)
		}
		if len(sessions.created) != 0 || len(requests.added) != 0 || len(sessions.closed) != 0 {
			t.Errorf("dry-run escribió: created=%d added=%d closed=%d",
				len(sessions.created), len(requests.added), len(sessions.closed))
		}
	})

	t.Run("SC-2 re-run idempotente: ya sincronizadas → skipped", func(t *testing.T) {
		projectsDir := filepath.Join(t.TempDir(), "projects")
		writeIn(t, filepath.Join(projectsDir, "p1"), "sess-a.jsonl", []string{
			initLine(`/repo/a`, ""),
			assistantLineTS("claude-opus-4-8", "2026-01-01T10:00:00Z", 100, 0, 0, 20, "r1", "m1"),
		})
		sessions := &fakeSessionRepo{
			closedID: 1,
			lookup:   map[string]store.Session{"sess-a": {ID: 1, Agent: "claude-code"}},
		}
		requests := &fakeRequestRepo{}
		syncer := newTestSyncer(sessions, requests, &fakePricer{})
		sc := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), ProjectsDir: projectsDir})

		res, err := sc.Run(ctx, ScanOptions{})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if res.Scanned != 1 || res.Synced != 0 || res.Skipped != 1 {
			t.Errorf("res = %+v, want Scanned=1 Synced=0 Skipped=1 (dedupe)", res)
		}
		if len(sessions.created) != 0 || len(requests.added) != 0 {
			t.Errorf("re-run escribió: created=%d added=%d", len(sessions.created), len(requests.added))
		}
	})

	t.Run("SC-3/SC-4 actividad reciente skip; --force sincroniza", func(t *testing.T) {
		projectsDir := filepath.Join(t.TempDir(), "projects")
		recent := time.Now().UTC().Add(-time.Hour) // < 24h → posiblemente activa (G2)
		writeIn(t, filepath.Join(projectsDir, "p1"), "sess-activa.jsonl", []string{
			initLine(`/repo/a`, ""),
			assistantLineTS("claude-opus-4-8", recent.Format(time.RFC3339Nano), 100, 0, 0, 20, "r1", "m1"),
		})
		syncer, _, _ := newScannerSyncer()
		sc := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), ProjectsDir: projectsDir})

		res, err := sc.Run(ctx, ScanOptions{})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if res.Synced != 0 || res.Skipped != 1 {
			t.Errorf("sin force res = %+v, want Synced=0 Skipped=1 (umbral 24h)", res)
		}

		syncer2, sessions, requests := newScannerSyncer()
		sc2 := NewScanner(ScannerDeps{Syncer: syncer2, Logger: discLogger(), ProjectsDir: projectsDir})
		res2, err := sc2.Run(ctx, ScanOptions{Force: true})
		if err != nil {
			t.Fatalf("Run(force) error = %v", err)
		}
		if res2.Synced != 1 || res2.Skipped != 0 {
			t.Errorf("force res = %+v, want Synced=1 Skipped=0 (ignora umbral)", res2)
		}
		if len(sessions.created) != 1 {
			t.Errorf("created = %d, want 1 (force sincroniza)", len(sessions.created))
		}
		_ = requests
	})

	t.Run("SC-5 solo main: subagents/tool-results excluidos", func(t *testing.T) {
		projectsDir := filepath.Join(t.TempDir(), "projects")
		writeIn(t, filepath.Join(projectsDir, "p1"), "sess-main.jsonl", []string{
			initLine(`/repo/a`, ""),
			assistantLineTS("claude-opus-4-8", "2026-01-01T10:00:00Z", 100, 0, 0, 20, "r1", "m1"),
		})
		// Los globs de G6 NO alcanzan estos directorios.
		writeIn(t, filepath.Join(projectsDir, "p1", "subagents"), "agent-1.jsonl", []string{
			assistantLineTS("claude-sonnet-4-6", "2026-01-01T11:00:00Z", 50, 0, 0, 3, "rsub", "msub"),
		})
		writeIn(t, filepath.Join(projectsDir, "p1", "tool-results"), "tool-1.jsonl", []string{
			assistantLineTS("claude-opus-4-8", "2026-01-01T12:00:00Z", 10, 0, 0, 1, "rtool", "mtool"),
		})
		syncer, _, _ := newScannerSyncer()
		sc := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), ProjectsDir: projectsDir})

		res, err := sc.Run(ctx, ScanOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if res.Scanned != 1 || res.Synced != 1 {
			t.Errorf("res = %+v, want Scanned=1 Synced=1 (solo main, G6)", res)
		}
	})

	t.Run("SC-6 --project filtra por prefijo del cwd", func(t *testing.T) {
		projectsDir := filepath.Join(t.TempDir(), "projects")
		writeIn(t, filepath.Join(projectsDir, "pa"), "sess-a.jsonl", []string{
			initLine(`/repo/alpha`, ""),
			assistantLineTS("claude-opus-4-8", "2026-01-01T10:00:00Z", 100, 0, 0, 20, "r1", "m1"),
		})
		writeIn(t, filepath.Join(projectsDir, "pb"), "sess-b.jsonl", []string{
			initLine(`/repo/beta`, ""),
			assistantLineTS("claude-opus-4-8", "2026-01-02T10:00:00Z", 200, 0, 0, 5, "r2", "m2"),
		})
		syncer, _, _ := newScannerSyncer()
		sc := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), ProjectsDir: projectsDir})

		res, err := sc.Run(ctx, ScanOptions{Project: "/repo/alpha", DryRun: true})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if res.Scanned != 2 || res.Synced != 1 || res.Skipped != 1 {
			t.Errorf("res = %+v, want Scanned=2 Synced=1 Skipped=1 (prefijo cwd, D9)", res)
		}
		if len(res.Sessions) != 1 || res.Sessions[0] != "sess-a" {
			t.Errorf("Sessions = %v, want [sess-a]", res.Sessions)
		}
	})

	t.Run("SC-7 --since filtra el backfill window", func(t *testing.T) {
		projectsDir := filepath.Join(t.TempDir(), "projects")
		since := mustParseTS(t, "2026-01-10T00:00:00Z")
		writeIn(t, filepath.Join(projectsDir, "p1"), "sess-vieja.jsonl", []string{
			initLine(`/repo/a`, ""),
			assistantLineTS("claude-opus-4-8", "2026-01-01T10:00:00Z", 100, 0, 0, 20, "r1", "m1"),
		})
		writeIn(t, filepath.Join(projectsDir, "p1"), "sess-nueva.jsonl", []string{
			initLine(`/repo/a`, ""),
			assistantLineTS("claude-opus-4-8", "2026-01-12T10:00:00Z", 200, 0, 0, 5, "r2", "m2"),
		})
		syncer, _, _ := newScannerSyncer()
		sc := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), ProjectsDir: projectsDir})

		res, err := sc.Run(ctx, ScanOptions{Since: since, DryRun: true})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if res.Scanned != 2 || res.Synced != 1 || res.Skipped != 1 {
			t.Errorf("res = %+v, want Scanned=2 Synced=1 Skipped=1 (since)", res)
		}
		if len(res.Sessions) != 1 || res.Sessions[0] != "sess-nueva" {
			t.Errorf("Sessions = %v, want [sess-nueva]", res.Sessions)
		}
	})

	t.Run("projectsDir inexistente → cero sin error", func(t *testing.T) {
		syncer, _, _ := newScannerSyncer()
		sc := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), ProjectsDir: filepath.Join(t.TempDir(), "no-existe")})

		res, err := sc.Run(ctx, ScanOptions{})
		if err != nil {
			t.Fatalf("Run() error = %v, want nil (dir aún no creado)", err)
		}
		if res.Scanned != 0 || res.Synced != 0 || res.Skipped != 0 || res.Errors != 0 || len(res.Sessions) != 0 {
			t.Errorf("res = %+v, want todo cero", res)
		}
	})

	t.Run("sin cwd → errors++ (no crea proyecto bogus)", func(t *testing.T) {
		projectsDir := filepath.Join(t.TempDir(), "projects")
		writeIn(t, filepath.Join(projectsDir, "p1"), "sess-nocwd.jsonl", []string{
			assistantLineTS("claude-opus-4-8", "2026-01-01T10:00:00Z", 100, 0, 0, 20, "r1", "m1"),
		})
		syncer, _, _ := newScannerSyncer()
		sc := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), ProjectsDir: projectsDir})

		res, err := sc.Run(ctx, ScanOptions{})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if res.Scanned != 1 || res.Synced != 0 || res.Errors != 1 {
			t.Errorf("res = %+v, want Scanned=1 Errors=1 Synced=0 (cwd ausente)", res)
		}
	})

	t.Run("ErrTranscriptTooLarge → skipped sin crash", func(t *testing.T) {
		projectsDir := filepath.Join(t.TempDir(), "projects")
		writeIn(t, filepath.Join(projectsDir, "p1"), "sess-grande.jsonl", []string{
			initLine(`/repo/a`, ""),
			assistantLineTS("claude-opus-4-8", "2026-01-01T10:00:00Z", 100, 0, 0, 20, "r1", "m1"),
			assistantLineTS("claude-opus-4-8", "2026-01-01T11:00:00Z", 200, 0, 0, 5, "r2", "m2"),
		})
		// Syncer con MaxLines chico: el parse aborta con ErrTranscriptTooLarge.
		syncer := NewSyncer(SyncDeps{
			Sessions: &fakeSessionRepo{closedID: 1},
			Requests: &fakeRequestRepo{},
			Pricer:   &fakePricer{},
			Logger:   discLogger(),
			MaxLines: 1,
		})
		sc := NewScanner(ScannerDeps{Syncer: syncer, Logger: discLogger(), ProjectsDir: projectsDir})

		res, err := sc.Run(ctx, ScanOptions{})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if res.Scanned != 1 || res.Skipped != 1 || res.Synced != 0 || res.Errors != 0 {
			t.Errorf("res = %+v, want Scanned=1 Skipped=1 Synced=0 Errors=0", res)
		}
	})
}
