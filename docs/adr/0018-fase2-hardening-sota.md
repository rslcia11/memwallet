# ADR-0018 — Hardening SOTA de Fase 2 (concurrencia, OTel cache writes, UTF-8 y tarifas vigentes)

**Fecha:** 2026-12-18 · **Estado:** aceptado · **Cambio:** fase2-hardening

## Contexto

Al auditar `memwallet` tras la implementación de `mcp-server` (ADR-0017), se detectaron cinco riesgos técnicos reales antes de cerrar Fase 2 y arrancar Fase 3 ("El cerebro"):

1. `DaemonSupervisor.EnsureRunning` mutaba defaults en vivo y ejecutaba check-then-spawn sin exclusión mutua — bajo llamadas MCP paralelas podía generar data race y spawns duplicados, y no aislaba el proceso hijo de señales del padre (`gopls`/`watchman` usan `SysProcAttr` por plataforma).
2. `cmd/memwallet/cli.go` incluía `--scan-opencode` en `mcpServeDaemonArgs`, contradiciendo explícitamente a ADR-0016 y habilitando doble conteo entre `shim.mjs` (`external_id = NULL`) y `opencode.Scanner` (`external_id = ses_...`).
3. `envelopeFromMemory` seguía truncando por índice de byte (`content[:maxEnvelopeContent]`), rompiendo UTF-8 multi-byte en notas en español, mientras `RenderMemoryList` asignaba `[]rune(content)`.
4. `cache_write_tokens` existía en `wallet.Usage` (ADR-0015), pero faltaba en la tabla `requests` y en `AddRequestRequest` (a diferencia del estándar OpenTelemetry GenAI `gen_ai.usage.cache_creation.input_tokens` y `ccusage`).
5. `claude-sonnet-5` en `pricing.default.yaml` tenía solo ventana intro expirada el `2026-08-31` (`ErrNoRate` → `cost_usd = NULL`), y `http.Server` carecía de `ReadHeaderTimeout`.

## Decisión

1. **Supervisor concurrente y desacoplado (`internal/mcpserver`)**:
   - `DaemonSupervisor` usa `config()` puro (sin mutar campos) y double-checked locking con `sync.Mutex` en el slow-path de `EnsureRunning`, más `time.NewTimer` con `Stop()` explícito para evitar leaks en cancelación.
   - `detachProcess` separado por build tags (`spawn_windows.go` con `CREATE_NEW_PROCESS_GROUP`; `spawn_unix.go` con `Setsid: true`), patrón estándar de `gopls`/`watchman`.
2. **Alineación ADR-0016**: se quita `--scan-opencode` de `mcpServeDaemonArgs` hasta completar el cutover validado del shim.
3. **Truncado UTF-8 zero-alloc (`internal/daemon/render.go` y `api.go`)**: helper único `truncateRunes(s, maxRunes, suffix)` iterando sobre offsets UTF-8 de `range s` (sin `[]rune` heap allocation), aplicado tanto en `RenderMemoryList` como en `envelopeFromMemory`.
4. **Persistencia completa de `cache_write_tokens` (migración `0004`)**:
   - Migración aditiva `0004_requests_cache_write_tokens.sql` (`INTEGER NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0)`).
   - Propagado desde `internal/claude/sync.go`, `internal/opencode/sync.go`, `shim.mjs` (`tokens.cache?.write`) y `AddRequestRequest` (`cache_write_tokens,omitempty`, manteniendo congelados los DTOs de respuesta `/v1` bajo `DisallowUnknownFields`).
5. **Seguridad HTTP y tarifas vigentes**:
   - `http.Server.ReadHeaderTimeout = 10s` en `internal/daemon/server.go` (sin fijar `ReadTimeout`/`WriteTimeout` globales para no cortar `/v1/sync/*` de 10 min).
   - Ventana post-intro de `claude-sonnet-5` desde `2026-08-31` en `internal/wallet/pricing.default.yaml` (`$2/$10`, `cache_read $0.20`, `cache_write $2.50 / 1h $4.00`).

## Consecuencias

- Positivo: cero data races en supervisión MCP, cero corrupción UTF-8 en reinyección de contexto, cero doble conteo en OpenCode por defecto, y trazabilidad completa de `cache_write_tokens` en SQLite alineada con OTel GenAI.
- Positivo/compatibilidad: los responses HTTP `/v1` congelados no cambian de shape (regresión cero en `contract_test.go`).
- Pendiente para Fase 3: construir la capa diferencial de `memwallet` (sprints SCRUM + burndown, detector de fricción, decay por `vitality`/`hits` y framing declarativo anti-poisoning).
