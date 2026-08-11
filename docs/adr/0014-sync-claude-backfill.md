# ADR-0014 — Backfill de transcripts de Claude Code (sync claude + ticker)

**Fecha:** 2026-08-10 · **Estado:** aceptado · **Cambio:** sync-claude-backfill

## Contexto

El hook `SessionEnd` de CC (ADR-0013) es la fuente de contabilidad de Fase 2,
pero es poco confiable: se dispara con session IDs que NO tienen transcript en
disco porque el transcript real vive con otro UUID (bugs CC
#30217/#20612/#14760) — el hook subcuenta. La red de seguridad es escanear
`~/.claude/projects/*/` directamente: (A) manual (`memwallet sync claude`) y
(D) periódico (`--scan-claude`, off default). El dedupe duro por `external_id`
y los timestamps reales por turno hacen que el backfill no duplique ni rompa
la comparación por día de AC-1.

## Decisiones

### Scanner que compone un Syncer y glob solo main (D1)

`internal/claude.Scanner` reutiliza el `Syncer` (parse + normalización +
pricing + guarda-races) en vez de duplicar su wiring: el scanner es la capa de
"qué sincronizar", el syncer la de "cómo". Recorre `<projectsDir>/*/*.jsonl`
SOLO main (maxdepth 1, G6): `subagents/` y `tool-results/` NUNCA se escanean
por separado (los resuelve el parser del transcript).

### Probe acotado head/tail 64KB (D2)

Decidir un skip (sesión activa, `--since`) no justifica parsear transcripts de
varios MB: el probe lee head 64KB (primer cwd no-`memory/`) + tail 64KB (última
línea completa con `timestamp`; línea a medio escribir o timestamp inválido →
se prueba la previa). **Fail-open**: si no se lee `last` → no se aplica umbral
ni `--since` (el parse del syncer tiene la verdad). Sin cwd no-`memory/` →
skip + error (no se crea un proyecto bogus).

### Dedupe por external_id + guarda-races UNIQUE 2067 (D4)

El check-then-insert (`SessionByExternalID` → `CreateSession`) es el dedupe
normal; el índice UNIQUE parcial `idx_sessions_external_id` (migración 0003) es
el guarda-races bajo concurrencia hook↔scanner. `CreateSession` detecta el
constraint (código 2067, patrón modernc `sqlite.Error.Code() ==
lib.SQLITE_CONSTRAINT_UNIQUE`), re-consulta `SessionByExternalID` y devuelve el
sentinel `store.ErrAlreadySynced`. El syncer lo trata como ya-sincronizada y
RETORNA sin agregar turnos: el que perdió la carrera se va, el que ganó
persiste sesión y turnos. Sin esto, doble conteo.

### Umbral de actividad 24h (G2)

Sesiones con actividad en las últimas 24h se consideran posiblemente activas y
se saltean (el ticker o `--force` las retoman). `--force` ignora el umbral pero
mantiene el dedupe por `external_id` (duro incluso con `--force`).

### Timestamps reales por turno (D5, G1)

Cada turno se registra con su `timestamp` del transcript (`AddRequestParams.TS`;
zero → Now) y la sesión con el `started_at` del primer turno
(`CreateSessionParams.StartedAt`, aditivo y retrocompatible). `CloseSession` no
cambia (`ended_at` = hora de sync) pero AC-1 agrega por `r.ts`, no por
`ended_at`. Sin esto, TODO el costo del backfill aterriza en el día del sync.

### cwd aproximado: primer no-`memory/` (D9)

La raíz del proyecto se aproxima como el PRIMER cwd del transcript sin segmento
`memory/` (el init de CC a veces apunta a su carpeta interna de memoria).
**Limitación documentada**: puede fragmentar proyectos si un repo se abrió desde
varios subdirectorios (dos `root_path` → dos proyectos); `--project <path>`
usa match por PREFIJO del cwd para tolerar subdirectorios. El mangling del
nombre de directorio de CC no se revierte (no reversible de forma confiable).

### Endpoint `POST /v1/sync/claude` + `Client.SyncClaude` (D6)

Seam `Server.Register` (ADR-0008): `daemon.Deps.Scanner` REQUERIDO tipado como
`ClaudeScanner` (New panica si nil, fail-fast de composición). El endpoint es
del contrato (siempre registrado); los DTOs viven en `api.go` (única fuente de
verdad, ADR-0011) y el CLI manual los transporta vía `daemon.Client.SyncClaude`
con timeout de headroom (`NewClientWithTimeout`, 11 min sobre el budget de 10
min del handler). Sync síncrono con `context.WithTimeout`; sin polling (YAGNI).

### Ticker 30 min en `cmd/` (D7, G5, SRP)

El escaneo periódico vive en `cmd/memwallet` (`runScanLoop` + `startScanTicker`),
NO en el daemon: el paquete daemon queda HTTP puro. Flags `--scan-claude` (bool,
off default — SC-13) y `--scan-claude-interval` (duration, default 30m) en
`runDaemon`. Activado, lanza `go runScanLoop(...)` con el MISMO scanner
inyectado en `daemon.Deps`; `time.Ticker` con `Stop` en `ctx.Done()`; el ctx de
`signal.NotifyContext` (SIGINT/SIGTERM) lo detiene con el daemon. La interfaz
local `scanRunner` (lado consumidor, SOLID) la implementa `*claude.Scanner` y
los spies de test (interval 1ms).

### `paths.ClaudeProjectsPath()` (D8, ADR-0012)

Ruta del dir de proyectos siguiendo el patrón `dataDirFor`:
`%USERPROFILE%\.claude\projects` en Windows, `$HOME/.claude/projects` en
Unix/WSL, con override `MEMWALLET_CLAUDE_PROJECTS` para tests (SC-15). El
scanner inyecta su propio `ProjectsDir` ("" → este path).

## Consecuencias

- El backfill es idempotente y best-effort: re-ejecutar no duplica (dedupe +
  G4); un fallo de scan jamás crashea (los contadores del `ScanResult`
  lo reportan).
- Sin migraciones: timestamps aditivos (`StartedAt` zero → Now, `Turn.Timestamp`
  zero → Now); no cambia el esquema. `--scan-claude` off default y `sync
  claude` manual → cero cambio de comportamiento en v0.1 sin activarlo.
- **Riesgo sonnet-5** (ADR-0005): `claude-sonnet-5` es intro pricing con
  `date_expires: 2026-08-31`; al expirar, el backfill de julio puede quedar con
  `cost_usd NULL` (fail-soft) — verificar/editar la tarifa al expirar.
- Rollback: el endpoint se quita sin tocar handlers del contrato
  (`Server.Register` solo agrega, ADR-0008); si un `--force` robó un
  `external_id` activo, borrar la sesión backfilleada con DELETE manual por
  `external_id` y dejar que el `SessionEnd` real la cree.
