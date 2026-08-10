# Tasks: claude-hooks-fase2

Contabilidad de sesiones de Claude Code (RF-14, Fase 2). Basado EXCLUSIVAMENTE en `design.md` (D1–D5, Data Flow, instalador, tabla de errores). Convención: TDD = escribir primero los tests table-driven y luego la implementación; fixtures = transcripts JSONL inline en los tests (design: no testdata). Verificación: `go test ./...` + `golangci-lint` (los corre el verify, no el apply).

## Batch 1: Fundación de datos

- [x] **T-1 — Runner de migraciones con FK-off** (TDD) · `internal/store/migrate.go` · En `applyMigration`: si el SQL empieza con `-- requires_fk_off`, usar `s.db.Conn(ctx)` dedicada, `PRAGMA foreign_keys=OFF` FUERA de la tx, `BeginTx` (misma atomicidad ADR-0003) y restaurar `PRAGMA foreign_keys=ON` con `defer` (GOTCHA pool: el DSN lo aplica al crear conexión, no al reutilizarla).
- [x] **T-2 — Migración 0002** · Crear `internal/store/migrations/0002_memories_source_claude.sql` · Primera línea `-- requires_fk_off`; table-rebuild de `memories` con `CHECK (source IN ('shim','manual','claude-code'))`, FK self-ref apuntando al nombre VIEJO `memories(id)`, y recrear `idx_memories_project/session/invalid`.
- [x] **T-3 — Migración 0003** · Crear `internal/store/migrations/0003_sessions_external_id.sql` · `ALTER TABLE sessions ADD COLUMN external_id TEXT;` + `CREATE UNIQUE INDEX idx_sessions_external_id ON sessions(external_id) WHERE external_id IS NOT NULL;` (D1). Runner actual, sin marker.
- [x] **T-4 — Modelo con external_id** · `internal/store/models.go` · `Session.ExternalID *string` y `CreateSessionParams.ExternalID *string` (nullable; las sesiones del shim no lo tienen).
- [x] **T-5 — Repo de sesiones** (TDD) · `internal/store/repos_sessions.go` · `SessionByExternalID(ctx, externalID) (Session, error)` con `ErrNotFound`; `CreateSession` INSERT con `external_id` nullable.
- [x] **T-6 — Tests de migraciones** (TDD) · `internal/store/migrations_test.go` · `TestMigrateFromScratch`: 3 versiones + `idx_sessions_external_id` en `wantIndexes`; nuevo test de upgrade real: aplicar 0001 + insertar memoria `shim`, `Migrate()` (0002+0003) → datos intactos, INSERT `source='claude-code'` OK, `source='bogus'` rechazado, `PRAGMA foreign_keys` = 1 (pool restaurado); actualizar `TestMigrateIdempotent` (3 versiones, sin duplicación).
- [x] **T-7 — Pricing claude-opus-4-8 / sonnet-4-6** · `internal/wallet/pricing.default.yaml` · Agregar `claude-opus-4-8` ($5/$25/$0.50/$6.25-write5m/$10-write1h) y `claude-sonnet-4-6` ($3/$15/$0.30/$3.75/$6.00), `provider: anthropic`, `estimate: false`, SIN `date_expires` (no son intro), `source_url: https://platform.claude.com/docs/en/about-claude/pricing` (D3 resuelto, tarifas verificadas 2026-08-10).

## Batch 2: Dominio claude

- [x] **T-8 — ClaudeSettingsPath** (TDD) · `internal/paths/paths.go` + `paths_test.go` · `ClaudeSettingsPath()` = `~/.claude/settings.json` (%USERPROFILE% Windows, $HOME Unix/WSL), override `MEMWALLET_CLAUDE_SETTINGS` (patrón `dataDirFor`, ADR-0012). Tests table-driven Windows/Unix/override.
- [x] **T-9 — Parser de transcripts** · Crear `internal/claude/transcript.go` · `const DefaultMaxLines = 200_000`, `ErrTranscriptTooLarge` tipificado, structs `Turn`/`Transcript` (SessionID, Turns, ModelFreq, Skipped), `ParseTranscript`/`ParseTranscriptWithLimit`. Scanline: filtrar `type=="assistant"` con `message.usage`, descartar `model=="<synthetic>"`, dedupe por `requestId` (fallback `message.id`), líneas corruptas → skip + `Skipped`, >maxLines → `ErrTranscriptTooLarge` sin panic; leer main + `<dir>/subagents/agent-*.jsonl`.
- [x] **T-10 — Tests del parser** (TDD, fixtures inline) · Crear `internal/claude/transcript_test.go` · Table-driven (escenarios REQ-14.1): N turnos con cache, línea no-JSON al medio salteada, `<synthetic>` descartado, requestIds duplicados dedup, >maxLines → error (con `maxLines` chico inyectado), main + subagentes sumados.
- [x] **T-11 — Syncer a repos** · Crear `internal/claude/sync.go` · Interfaces chicas `SessionRepo`/`RequestRepo`/`Pricer` (lado consumidor, D3), `SyncDeps`/`SyncParams`, `NewSyncer`, `SyncSession`: retry 2×250ms si falta el transcript, parse, modelo más frecuente no-synthetic (D2), `SessionByExternalID` → skip si existe, `CreateSession{agent:"claude-code", ExternalID}`, por turno `NormalizerFor("anthropic")` → `Pricer.Price` → costUSD nil si `ErrNoRate` → `AddRequest` (CacheHit = cached>0), `CloseSession` sin nota; todo en `context.WithTimeout(ctx, 55s)`; cero turnos → no sesión.
- [x] **T-12 — Tests del syncer** (TDD, fixtures inline) · Crear `internal/claude/sync_test.go` · Fake repos (REQ-14.2/14.3): 1 sesión + T requests con input total inclusive (cache_read+cache_creation sumados), subagentes en la misma sesión, re-sync idempotente (hit en `SessionByExternalID`), modelo más frecuente, sin tarifa → cost_usd nil, transcript inexistente → no-op.
- [x] **T-13 — Instalador settings.json** · Crear `internal/claude/install.go` · `InstallHooks`/`UninstallHooks` + `InstallOptions{BaseURL, SettingsPath}`/`InstallResult`. Merge JSON: preserva hooks existentes, agrega entry `SessionEnd` con `timeout: 60` y `allowedHttpHookUrls` (dedupe), backup `.bak` solo si el settings no contiene nuestro URL, JSON inválido → error sin clobber, escribe indentado. Uninstall: `.bak` → restaura y borra; sin `.bak` → best-effort.
- [x] **T-14 — Tests del instalador** (TDD) · Crear `internal/claude/install_test.go` · Table-driven (REQ-14.5): merge preserva `rtfm`+`session-stop`, agrega SessionEnd + allowlist + timeout 60, idempotente sin duplicar, backup creado, uninstall restaura el `.bak`, settings JSON inválido → error.

## Batch 3: Wiring HTTP + CLI

- [x] **T-15 — Realineo de hooks.go** · `internal/hooks/hooks.go` · `SessionStopPayload` → `SessionEndPayload` `{session_id, transcript_path, cwd, hook_event_name, reason}`; `ClaudeHook.SessionStop` → `SessionEnd`; `DefaultHook.SessionEnd`; `SessionStopHandler` → `SessionEndHandler`; `SyncingHook{DefaultHook; Syncer *claude.Syncer}` que delega al syncer (hooks sigue siendo hoja, importa claude).
- [x] **T-16 — Tests de hooks** (TDD) · `internal/hooks/hooks_test.go` · `spyHook` con payload `SessionEnd` real, 204 siempre, tolerancia campos extra, 400 JSON inválido, `SyncingHook` delega al syncer (fake).
- [x] **T-17 — CLI: subcomando hooks + wiring** · `cmd/memwallet/cli.go` · `memwallet hooks install|uninstall` (BaseURL = `daemon.DefaultURL()`, SettingsPath = `paths.ClaudeSettingsPath()` con override env; imprime activación `--hooks-claude`/`MEMWALLET_HOOKS_CLAUDE=1`); `registerClaudeHooks` recibe el syncer (`claude.NewSyncer` con repos + `wallet.NewPricer(loadPricing())`), ruta `session-end` reemplaza `session-stop`; actualizar `usage`.
- [x] **T-18 — Tests del CLI** (TDD) · `cmd/memwallet/cli_test.go` · `TestHooksClaudeRegistro` actualizado (session-end, payload real, off→404/on→204); `cmdHooks` install/uninstall sobre settings temp (env `MEMWALLET_CLAUDE_SETTINGS`); `TestHooksClaudeEnabledEnv` sin cambios.

## Batch 4: Docs y cierre

- [x] **T-19 — ADR-0013** · Crear `docs/adr/0013-hooks-claude-fase2.md` · Contexto (hooks sin tokens, transcript = única fuente) + decisiones del esbozo del design: SessionEnd único, dedupe por sessionId, normalización input total inclusive, modelo más frecuente, sync directo a repos, migraciones 0002/0003 con runner FK-off, instalador merge+backup, tarifas verificadas 2026-08-10.
- [x] **T-20 — Cierre de state.yaml** · `openspec/changes/claude-hooks-fase2/state.yaml` · Marcar `tasks: done` (ya estaba; se marcó `apply: done`).

## Orden de ejecución

**Batch 1 → Batch 2 → Batch 3 → Batch 4** (estricto por lotes). Dentro de un lote, el orden numérico es topológico. Cada tarea es completable en una sesión de apply; no avanzar al siguiente lote con tests rojos.
