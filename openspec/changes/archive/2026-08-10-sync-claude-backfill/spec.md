# Spec: sync-claude-backfill

El hook `SessionEnd` de Claude Code es poco confiable (bugs CC #30217/#20612/#14760: se dispara con session IDs sin transcript en disco, el transcript real vive con otro UUID): el escaneo de `~/.claude/projects/*/` es la red de seguridad de la contabilidad de Fase 2. A manual (`memwallet sync claude`, lote 1) complementa al hook; D periódico (ticker `--scan-claude`, lote 2) lo vuelve autónomo. Dedupe duro por `external_id` (nunca duplica, ni con `--force`) y timestamps reales por turno (`r.ts`) para preservar la comparación por día de AC-1.

## ADDED Requirements

### Requirement: REQ-A Scanner manual `memwallet sync claude`

El CLI DEBE exponer `memwallet sync claude` (ADR-0011: se comunica con el daemon vía `Client`, nunca SQL directo). El scanner DEBE iterar SOLO los transcripts principales `*.jsonl` de `~/.claude/projects/<proyecto>/` (maxdepth 1; subagentes los resuelve el parser existente) y DEBE saltar los ya sincronizados por `external_id`. DEBE saltar sesiones cuya actividad es menor al umbral (24h default, G2) para no tocar sesiones activas. `--dry-run` DEBE listar sin escribir; `--project`, `--since` y `--threshold` DEBEN filtrar/ajustar la selección; `--force` DEBE ignorar el umbral pero respetar el dedupe (nunca duplica).

#### Scenario: SC-1 Dry-run no escribe

- GIVEN transcripts no sincronizados y una DB limpia
- WHEN `memwallet sync claude --dry-run` corre
- THEN no se persiste ninguna sesión ni request
- AND la salida lista las sesiones que el sync real sincronizaría

#### Scenario: SC-2 Re-run idempotente

- GIVEN un transcript ya sincronizado (su `external_id` existe en la DB)
- WHEN `memwallet sync claude` se re-ejecuta
- THEN se salta (0 synced) y no duplica sesión ni requests

#### Scenario: SC-3 Sesión activa (<24h) se salta

- GIVEN un transcript cuyo último turno es hace menos de 24h
- WHEN el scanner lo evalúa con el umbral default
- THEN no se sincroniza (la sesión puede estar activa, G2)
- AND `--threshold` menor sí la sincroniza

#### Scenario: SC-4 `--force` sincroniza sin duplicar

- GIVEN una sesión con actividad < 24h y ya sincronizada
- WHEN `--force` corre
- THEN se sincroniza (ignora el umbral)
- AND el dedupe por `external_id` evita duplicar sesión o requests

#### Scenario: SC-5 Solo transcripts main

- GIVEN `~/.claude/projects/*/` con main `.jsonl` y `subagents/agent-*.jsonl`
- WHEN el scanner itera
- THEN solo se consideran los `*.jsonl` main (maxdepth 1)
- AND `subagents/` y `tool-results/` nunca se escanean por separado (los resuelve el parser)

#### Scenario: SC-6 `--project` filtra

- GIVEN transcripts de varios proyectos en disco
- WHEN `--project <root_path>` corre
- THEN solo se sincronizan transcripts cuyo `cwd` deriva en ese root_path

#### Scenario: SC-7 `--since` limita

- GIVEN transcripts con actividad anterior y posterior a un RFC3339
- WHEN `--since` se pasa
- THEN solo se evalúan los transcripts con actividad posterior a ese momento

### Requirement: REQ-B Timestamps reales por turno

Cada turno DEBE registrarse con su `timestamp` ISO8601 del transcript (`AddRequestParams.TS`; zero → `time.Now()`). La sesión DEBE crearse con el `started_at` real del primer turno (`CreateSessionParams.StartedAt`, aditivo y retrocompatible). `CloseSession` NO cambia: el `ended_at` queda en hora de sync, pero AC-1 agrega por `r.ts` (repos_stats.go:104-123), no por `ended_at`.

#### Scenario: SC-8 Día correcto preservado

- GIVEN un transcript de una sesión del día X con turnos cerca de la medianoche
- WHEN el backfill se ejecuta el día Y
- THEN cada request queda con el `r.ts` del transcript (día X, no Y)
- AND la comparación por día de AC-1 es válida

#### Scenario: SC-9 started_at real de la sesión

- GIVEN un transcript cuyo primer turno es del día X
- WHEN se crea la sesión backfilleada
- THEN `started_at` es el timestamp real del primer turno

### Requirement: REQ-C Endpoint `POST /v1/sync/claude` + `Client.SyncClaude`

El daemon DEBE exponer `POST /v1/sync/claude` (seam `Server.Register`, ADR-0008, sin tocar handlers del contrato) con body `{"dry_run", "project", "since", "force", "threshold_hours"}` y response `{"scanned", "synced", "skipped", "errors"}`. `daemon.Client.SyncClaude` DEBE consumir este endpoint desde el CLI (ADR-0011). El contrato DEBE cubrirse con tests de contrato (RNF-4).

#### Scenario: SC-10 Contrato del endpoint

- GIVEN un daemon con el handler registrado
- WHEN se POSTea `/v1/sync/claude` con body de filtros
- THEN responde 200 con `scanned`/`synced`/`skipped`/`errors` enteros
- AND un campo desconocido en el response rompe el test de contrato (RNF-4)

#### Scenario: SC-11 CLI usa Client.SyncClaude

- GIVEN `memwallet sync claude` con el daemon vivo
- WHEN el CLI sincroniza
- THEN se comunica vía `Client.SyncClaude` (nunca SQL directo, ADR-0011)

### Requirement: REQ-D Guarda-races UNIQUE

`CreateSession` DEBE detectar la violación del índice UNIQUE parcial de `external_id` (G4) y, en vez de fallar, DEBE re-consultar `SessionByExternalID` y tratar la sesión como ya-sincronizada (idempotencia robusta bajo concurrencia hook↔scanner).

#### Scenario: SC-12 Hook + scanner concurrentes no duplican

- GIVEN un SessionEnd y un escaneo procesando el mismo transcript a la vez
- WHEN ambos llaman `CreateSession` con el mismo `external_id`
- THEN solo una sesión se persiste (el segundo choca con el UNIQUE y re-consulta)
- AND el resultado se trata como ya-sincronizado, sin duplicados

### Requirement: REQ-E Escaneo periódico `--scan-claude` (lote 2)

La composición root DEBE ofrecer el flag `--scan-claude` (separado de `--hooks-claude`, SRP, G5), OFF por defecto. Activado, el daemon DEBE ejecutar el scanner cada 30 min (default) con el umbral de actividad default.

#### Scenario: SC-13 Ticker off por defecto

- GIVEN un daemon arrancado sin `--scan-claude`
- WHEN corren 30+ minutos
- THEN no se ejecuta ningún escaneo periódico (cero syncs automáticos)

#### Scenario: SC-14 Ticker periódico 30 min

- GIVEN un daemon arrancado con `--scan-claude`
- WHEN transcurre el intervalo (30 min) y hay transcripts sin sincronizar
- THEN el scanner corre con el mismo comportamiento que REQ-A

### Requirement: REQ-F Ruta `paths.ClaudeProjectsPath()`

`internal/paths` DEBE exponer `ClaudeProjectsPath()` siguiendo el patrón `dataDirFor` (ADR-0012: Windows `%USERPROFILE%`, Unix `$HOME`) y DEBE admitir el env `MEMWALLET_CLAUDE_PROJECTS` como override para tests.

#### Scenario: SC-15 Override de test

- GIVEN `MEMWALLET_CLAUDE_PROJECTS` seteado a un directorio custom
- WHEN se resuelve `ClaudeProjectsPath()`
- THEN devuelve el override (no el `~/.claude/projects` derivado del home)

## Matriz de trazabilidad

| REQ | Escenarios |
|-----|------------|
| REQ-A | SC-1, SC-2, SC-3, SC-4, SC-5, SC-6, SC-7 |
| REQ-B | SC-8, SC-9 |
| REQ-C | SC-10, SC-11 |
| REQ-D | SC-12 |
| REQ-E | SC-13, SC-14 |
| REQ-F | SC-15 |
