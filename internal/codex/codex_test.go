package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

func TestParseRollout_LastAndCumulativeDelta(t *testing.T) {
	// Dos eventos con total_token_usage acumulativo (sin last_token_usage) → deltas 1000 y 1600 = 2600 total.
	cumJSONL := strings.Join([]string{
		`not-valid-json`,
		`{"timestamp":"2026-12-18T10:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":"C:\\repo\\demo"}}`,
		`{"timestamp":"2026-12-18T10:00:01Z","type":"turn_context","payload":{"model":"gpt-5"}}`,
		`{"timestamp":"2026-12-18T10:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":100}}}}`,
		`{"timestamp":"2026-12-18T10:00:10Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":2600,"cached_input_tokens":1400,"output_tokens":250}}}}`,
	}, "\n")

	ro, err := ParseRollout(strings.NewReader(cumJSONL))
	if err != nil {
		t.Fatalf("ParseRollout cumulative: %v", err)
	}
	if ro.SessionID != "s1" || ro.Model != "gpt-5" || len(ro.Turns) != 2 || ro.Skipped != 1 {
		t.Fatalf("rollout inesperado: %+v", ro)
	}
	if ro.Turns[0].InputTokens != 1000 || ro.Turns[1].InputTokens != 1600 {
		t.Fatalf("deltas input incorrectos (posible doble conteo): %+v", ro.Turns)
	}
	if ro.Turns[1].CachedInputTokens != 1000 || ro.Turns[1].OutputTokens != 150 {
		t.Fatalf("deltas cached/output incorrectos: %+v", ro.Turns[1])
	}

	// Evento con last_token_usage tiene prioridad.
	lastJSONL := strings.Join([]string{
		`{"timestamp":"2026-12-18T11:00:00Z","type":"session_meta","payload":{"id":"s2","cwd":"/repo/demo","model":"o4-mini"}}`,
		`{"timestamp":"2026-12-18T11:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":500,"cached_input_tokens":200,"output_tokens":50},"total_token_usage":{"input_tokens":9999,"cached_input_tokens":9000,"output_tokens":900}}}}`,
	}, "\n")
	ro2, err := ParseRollout(strings.NewReader(lastJSONL))
	if err != nil || len(ro2.Turns) != 1 || ro2.Turns[0].InputTokens != 500 {
		t.Fatalf("last_token_usage inesperado: (%+v, %v)", ro2, err)
	}
}

func TestScanner_SyncIdempotentAndDryRun(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "codex.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	pricing, err := wallet.LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing: %v", err)
	}

	sessDir := filepath.Join(t.TempDir(), "2026", "12", "18")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	rolloutPath := filepath.Join(sessDir, "rollout-2026-12-18-abc.jsonl")
	content := strings.Join([]string{
		`{"timestamp":"2026-12-18T10:00:00Z","type":"session_meta","payload":{"id":"abc","cwd":"C:\\repo\\codex-proj"}}`,
		`{"timestamp":"2026-12-18T10:00:01Z","type":"turn_context","payload":{"model":"unknown-codex-model"}}`,
		`{"timestamp":"2026-12-18T10:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":100}}}}`,
		`{"timestamp":"2026-12-18T10:00:10Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":2600,"cached_input_tokens":1400,"output_tokens":250}}}}`,
	}, "\n")
	if err := os.WriteFile(rolloutPath, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(rolloutPath, old, old)

	syncer := NewSyncer(SyncDeps{
		Sessions: store.NewSessionRepo(st.DB()),
		Requests: store.NewRequestRepo(st.DB()),
		Pricer:   wallet.NewPricer(pricing),
	})
	scanner := NewScanner(ScannerDeps{Syncer: syncer, SessionsDir: filepath.Dir(filepath.Dir(filepath.Dir(sessDir)))})

	// Dry-run no escribe nada.
	dry, err := scanner.Run(ctx, ScanOptions{DryRun: true})
	if err != nil || dry.Synced != 1 {
		t.Fatalf("dry-run: (%+v, %v)", dry, err)
	}
	statsRepo := store.NewStatsRepo(st.DB())
	if s0, _ := statsRepo.Stats(ctx, store.StatsQuery{}); s0.Totals.Requests != 0 {
		t.Fatalf("dry-run escribió requests: %+v", s0)
	}

	// Sync real persiste 2600 input tokens exactos (sin doble conteo) y fail-soft en modelo desconocido.
	res1, err := scanner.Run(ctx, ScanOptions{})
	if err != nil || res1.Synced != 1 {
		t.Fatalf("scan 1: (%+v, %v)", res1, err)
	}
	s1, err := statsRepo.Stats(ctx, store.StatsQuery{})
	if err != nil || s1.Totals.Requests != 2 || s1.Totals.InputTokens != 2600 {
		t.Fatalf("stats tras sync codex: (%+v, %v)", s1, err)
	}

	// Re-run idempotente.
	res2, err := scanner.Run(ctx, ScanOptions{Force: true})
	if err != nil || res2.Synced != 0 || res2.Skipped != 1 {
		t.Fatalf("scan 2 debía ser idempotente: (%+v, %v)", res2, err)
	}
}
