# Proposal: sync-claude-backfill — backfill de transcripts de Claude Code

## Intent

El hook `SessionEnd` de Claude Code (extensión VS Code) se dispara con session IDs que NO tienen transcript en disco (bug conocido de CC: issues #30217, #20612, #14760): el transcript real existe pero con otro UUID, así que el hook solo subcuenta la contabilidad de Fase 2. Este cambio agrega (A) el comando manual `memwallet sync claude` que escanea `~/.claude/projects/*/` y sincroniza los transcripts no sincronizados, y (D) el escaneo periódico del daemon (patrón ccusage), dejando el hook como disparador best-effort. A = lote 1, D = lote 2, en UN solo cambio SDD.

## Scope

### In Scope

- **Lote 1 (A) — Scanner + comando manual**: `memwallet sync claude` escanea `~/.claude/projects/*/` iterando SOLO los `*.jsonl` main (maxdepth 1, G6; los subagentes los resuelve el parser existente, transcript.go:88). Dedupe por `external_id` (ya existe, migración 0003), guard por umbral de actividad (24h default, G2). Flags: `--dry-run`, `--project`, `--since`, `--force`, `--threshold`.
- **G1 (a) — Timestamps reales por turno**: cada turno del backfill se registra con su `timestamp` ISO8601 del transcript (el parser ya lee las líneas), y la sesión con el `started_at` real del primer turno. Protege la comparación por día de AC-1.
- **G3 — Endpoint del contrato**: `POST /v1/sync/claude` en el daemon + `daemon.Client.SyncClaude` (ADR-0011: el CLI NO toca repos directo).
- **G4 — Guarda-races UNIQUE**: si `CreateSession` choca con el índice parcial, re-consultar por `external_id` y tratar como ya-sincronizado (D1 del design de claude-hooks-fase2, no implementado ahí).
- **G7 — Ruta de proyectos**: `paths.ClaudeProjectsPath()` siguiendo el patrón `dataDirFor` (ADR-0012) + override de test.
- **Lote 2 (D) — Ticker periódico**: escaneo periódico en la composición root (`cmd/memwallet/cli.go`), NO en el paquete daemon (HTTP puro, SRP, G5). Flag `--scan-claude` (separado de `--hooks-claude`), intervalo default 30 min, umbral 24h.
- **Tests table-driven** con fixtures = transcripts reales anonimizados + tests de contrato del endpoint.
- **ADR** `docs/adr/0014-sync-claude-backfill.md`.

### Out of Scope

- Proxy para Claude Code (v2, ADR-0009).
- Revertir el mangling de nombres de proyecto (no reversible de forma confiable; el `cwd` real está en las líneas del transcript, hallazgo 2).
- Detección de cierre de sesión por marker (no existe en transcripts 2.1.x, hallazgo 3 — se usa timestamp).
- Fuerza bruta que duplique requests: el dedupe por `external_id` es duro, incluso con `--force`.
- Cambios en el parser de subagentes (funciona, sin tocar).

## Approach

1. **Scanner** (`internal/claude/scanner.go`): glob `*.jsonl` directo bajo `~/.claude/projects/<proyecto>/` (G6, nunca baja a subdirs). Por cada transcript main: `sessionID` = filename stem; skip si `external_id` ya existe en la DB; leer el primer `cwd` no-`memory/` como raíz aproximada del proyecto (hallazgo 2); último timestamp de línea → si es < umbral de actividad (24h) la sesión puede estar activa y se salta (G2); caso contrario `SyncSession`.
2. **Syncer** (`internal/claude/sync.go`): `Turn.Timestamp` (parser, aditivo) → `AddRequestParams.TS` (el store YA lo soporta, models.go:131-141; zero → time.Now()). `CreateSessionParams.StartedAt` aditivo (zero → time.Now(), retrocompatible; no requiere migración). `CloseSession` sin cambios: el `ended_at` queda en hora de sync, pero AC-1 agrega por `r.ts` (repos_stats.go:104-123), no por `ended_at` → no afecta la comparación por día.
3. **Endpoint** `POST /v1/sync/claude` (seam `Server.Register`, ADR-0008, sin tocar handlers existentes): body `{dry_run, project, since, force, threshold_hours}` → response `{scanned, synced, skipped, errors}`. `daemon.Client.SyncClaude` lo consume desde el CLI (`sync claude`, ADR-0011). `--project` filtra por root_path derivado del cwd; `--since` limita a transcripts con actividad posterior a RFC3339; `--force` ignora el umbral (mantiene dedupe; riesgo documentado de robar `external_id` de una sesión realmente activa).
4. **G4**: detectar el error de constraint del UNIQUE parcial en `CreateSession` y, en vez de fallar, re-consultar `SessionByExternalID` → ya-sincronizado (idempotencia robusta bajo concurrencia hook↔scanner).
5. **Lote 2 (D)**: ticker `time.Ticker` de 30 min en `runDaemon` (composición root, G5) activado por `--scan-claude` (SRP: poder escanear sin hooks y viceversa). Ejecuta el mismo scanner inyectado. Off por defecto.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/claude/scanner.go` | New | escáner de `~/.claude/projects/*/` (main jsonl, dedupe, umbral 24h) |
| `internal/claude/transcript.go` | Modified | `Turn.Timestamp` (timestamp ISO8601 por línea) + captura de `cwd` (aditivo) |
| `internal/claude/sync.go` | Modified | `SyncParams` con cwd derivado del transcript; timestamps reales; manejo del guarda-races UNIQUE (G4) |
| `internal/store/models.go` | Modified | `CreateSessionParams.StartedAt` (aditivo, zero → time.Now()) |
| `internal/store/repos_sessions.go` | Modified | `CreateSession` respeta `StartedAt`; catch de constraint UNIQUE → re-query (G4) |
| `internal/store/repos_requests.go` | Sin cambios (reusa) | `AddRequestParams.TS` ya soporta timestamps por turno (G1) |
| `internal/paths/paths.go` | Modified | `ClaudeProjectsPath()` patrón `dataDirFor` (ADR-0012) + override de test |
| `internal/daemon/api.go` | Modified | DTOs + handler `POST /v1/sync/claude` |
| `internal/daemon/client.go` | Modified | `Client.SyncClaude(...)` |
| `internal/daemon/server.go` | Modified | `Deps.Scanner` (seam inyectado en composición root) |
| `cmd/memwallet/cli.go` | Modified | subcomando `sync claude` + flag `--scan-claude` + ticker en `runDaemon` |
| `docs/adr/0014-sync-claude-backfill.md` | New | ADR de la decisión |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| Sync de sesión activa roba el `external_id` → subconteo permanente (G2) | Med | Umbral de actividad 24h default; `--force` explícito con riesgo documentado; dedupe idempotente |
| Races entre hook y scanner por el mismo transcript (G4) | Med | Catch de UNIQUE parcial + re-query → tratar como ya-sincronizado (D1) |
| `claude-sonnet-5` con `date_expires: 2026-08-31` (R5, ADR-0005): el backfill histórico de julio puede quedar con `cost_usd NULL` al expirar | Med | Documentar en ADR-0014 + guía de activación: verificar/editar la tarifa de sonnet-5 al expirar (sin inventar estimaciones, `estimate:false`) |
| Timestamp/cwd mal derivado → día o proyecto incorrectos en AC-1 | Low | Tests con fixtures reales anonimizados; cwd = primer no-`memory/`; día correcto garantizado por `r.ts` |
| Transcript gigante durante el escaneo | Low | `DefaultMaxLines` 200k + `ErrTranscriptTooLarge` (no-crash, best-effort R4) |

## Rollback Plan

- El scanner/sync es aditivo: `--scan-claude` off default y `sync claude` es manual → cero cambio de comportamiento en v0.1 sin activarlo.
- Idempotente: re-ejecutar el escaneo no duplica (dedupe por `external_id`). Sesiones backfilleadas erróneas se eliminan con un DELETE manual por `external_id` (script, sin tocar esquema).
- El endpoint nuevo se remueve sin tocar handlers del contrato (`Server.Register` solo agrega, ADR-0008).
- Si un `--force` robó el `external_id` de una sesión activa: borrar esa sesión backfilleada y dejar que el `SessionEnd` real la cree de nuevo (el dedupe ya no estorba).

## Dependencies

- Sin dependencias externas nuevas (stdlib + repos existentes). Fixtures de transcripts reales anonimizados.
- Bug conocido de CC #30217/#20612/#14760 (contexto del problema, no bloqueante).
- El activador de hooks de claude-hooks-fase2 sigue siendo prerrequisito operativo de la contabilidad en vivo (el backfill lo complementa, no lo reemplaza).

## Success Criteria

- [ ] `memwallet sync claude --dry-run` lista las sesiones no sincronizadas; re-ejecutar el sync real → re-run idempotente (0 synced).
- [ ] Requests backfilleados con `r.ts` real (timestamps por turno) → la comparación por día de AC-1 es válida.
- [ ] Sesión con actividad < 24h se salta por defecto; `--force` la sincroniza respetando el dedupe (sin duplicados).
- [ ] El scanner itera SOLO los `*.jsonl` main (nunca `subagents/` ni `tool-results/`).
- [ ] `POST /v1/sync/claude` + `Client.SyncClaude` con tests de contrato (RNF-4).
- [ ] Ticker de 30 min con `--scan-claude`; off por defecto.
- [ ] Tests verdes (`go test ./...`) y lint 0 issues.

## Resolved Decisions

- **G1 → (a) timestamps reales por turno.** AC-1 compara costos por DÍA y `stats` agrega por `r.ts` (repos_stats.go:104-123), no por `started_at` de sesión: sin (a), TODO el costo del backfill aterriza en el día del sync y AC-1 queda inservible. El costo es acotado: el parser ya lee línea por línea (timestamp ISO8601 verificado en disco, ej. `2026-06-12T05:52:22.026Z`), `AddRequestParams.TS` ya existe en el store, y `CreateSessionParams.StartedAt` es aditivo y retrocompatible. No rompe arquitectura: es solo enriquecer datos que ya pasan por los seams existentes.
- **Umbral de actividad default: 24h.** El hook ya cubre el cierre normal; el scanner es la red de seguridad para sesiones huérfanas. 24h evita tocar sesiones realmente activas (la pico de julio 2OjeyBtH duró ~36h: se sincroniza recién 24h después de su último turno, que es lo correcto). Sobreescribible con `--threshold`.
- **Interfaz del endpoint:** `POST /v1/sync/claude` con body `{dry_run, project, since, force, threshold_hours}` (es un comando con estado, no un GET) y response `{scanned, synced, skipped, errors}`.
- **G5 → flag separado `--scan-claude` y ticker en `cmd/`.** SRP: hooks ≠ escaneo; el paquete daemon queda HTTP puro. Composición root en `runDaemon`.
- **Intervalo del lote 2: 30 min default** (conservador: el escaneo no debe cargar el disco; el hook ya dispara al cierre).
- **G4 → catch de UNIQUE + re-query** (D1 del design de claude-hooks-fase2, que quedó como check-then-insert).
- **G7 → `paths.ClaudeProjectsPath()`** patrón `dataDirFor` + env `MEMWALLET_CLAUDE_PROJECTS` para tests (ADR-0012).
- **`ended_at` en backfill:** `CloseSession` sin cambios (hora de sync). No afecta AC-1 (agrega por `r.ts`); `started_at` real lo cubre la sesión.

## Open Decisions

- Ninguna pendiente. Detalles de interfaz (formato exacto del response, manejo de errores del endpoint) y parámetros finos del ticker se resuelven en design.
