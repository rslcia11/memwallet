package daemon_test

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"memwallet/internal/codex"
	"memwallet/internal/daemon"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

func TestSyncCodexEndpoint(t *testing.T) {
	ctx := context.Background()

	t.Run("sin CodexScanner configurado responde 503", func(t *testing.T) {
		st, cleanup := openTestStore(t)
		t.Cleanup(cleanup)
		deps, _ := depsForStore(t, st)
		deps.Scanner = &stubScanner{}
		deps.CodexScanner = nil
		_, c := startDaemon(t, deps)

		_, err := c.SyncCodex(ctx, daemon.SyncCodexRequest{DryRun: true})
		var apiErr *daemon.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable {
			t.Fatalf("want 503 unavailable, got %v", err)
		}
	})

	t.Run("validación 400 + dry-run + sync real idempotente", func(t *testing.T) {
		st, cleanup := openTestStore(t)
		t.Cleanup(cleanup)
		deps, pricing := depsForStore(t, st)
		deps.Scanner = &stubScanner{}

		sessionsRoot := t.TempDir()
		dayDir := filepath.Join(sessionsRoot, "2026", "12", "18")
		if err := os.MkdirAll(dayDir, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		rolloutPath := filepath.Join(dayDir, "rollout-2026-12-18-d1.jsonl")
		lines := strings.Join([]string{
			`{"timestamp":"2026-12-18T10:00:00Z","type":"session_meta","payload":{"id":"d1","cwd":"C:\\repo\\codex-daemon"}}`,
			`{"timestamp":"2026-12-18T10:00:01Z","type":"turn_context","payload":{"model":"gpt-5"}}`,
			`{"timestamp":"2026-12-18T10:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1200,"cached_input_tokens":200,"output_tokens":80}}}}`,
		}, "\n")
		if err := os.WriteFile(rolloutPath, []byte(lines), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		old := time.Now().Add(-48 * time.Hour)
		_ = os.Chtimes(rolloutPath, old, old)

		deps.CodexScanner = codex.NewScanner(codex.ScannerDeps{
			Syncer: codex.NewSyncer(codex.SyncDeps{
				Sessions: store.NewSessionRepo(st.DB()),
				Requests: store.NewRequestRepo(st.DB()),
				Pricer:   wallet.NewPricer(pricing),
				Logger:   log.New(os.Stderr, "", 0),
			}),
			SessionsDir: sessionsRoot,
		})
		_, c := startDaemon(t, deps)

		if _, err := c.SyncCodex(ctx, daemon.SyncCodexRequest{Since: "ayer"}); err == nil {
			t.Fatalf("esperaba 400 para since inválido")
		}
		if _, err := c.SyncCodex(ctx, daemon.SyncCodexRequest{ThresholdHours: -1}); err == nil {
			t.Fatalf("esperaba 400 para threshold negativo")
		}

		dry, err := c.SyncCodex(ctx, daemon.SyncCodexRequest{DryRun: true})
		if err != nil || dry.Synced != 1 {
			t.Fatalf("dry-run: (%+v, %v)", dry, err)
		}
		res1, err := c.SyncCodex(ctx, daemon.SyncCodexRequest{})
		if err != nil || res1.Synced != 1 {
			t.Fatalf("sync 1: (%+v, %v)", res1, err)
		}
		res2, err := c.SyncCodex(ctx, daemon.SyncCodexRequest{Force: true})
		if err != nil || res2.Synced != 0 || res2.Skipped != 1 {
			t.Fatalf("sync 2 (idempotente): (%+v, %v)", res2, err)
		}
	})
}
