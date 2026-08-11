# Verification Report — sync-claude-backfill

**Fecha:** 2026-08-10 · **Modo:** hybrid (openspec + engram) · **Veredicto:** PASS WITH WARNINGS

---

## Completeness

| Metric | Value |
|--------|-------|
| Tasks total | 16 |
| Tasks complete | 16 |
| Tasks incomplete | 0 |

Todas las tareas `[x]` en `tasks.md` (T-1..T-16, 2 lotes: A = T-1..T-14, D = T-15/T-16). `state.yaml`: `apply: done`, `verify: in_progress`.

---

## Build & Tests Execution

**Tests**: ✅ 10/10 paquetes OK (exit 0) — `go test ./... -count=1`

```
ok  memwallet/cmd/memwallet   3.061s
ok  memwallet/internal/claude  1.947s
ok  memwallet/internal/daemon  4.078s
ok  memwallet/internal/hooks   0.109s
ok  memwallet/internal/memory  0.594s
ok  memwallet/internal/opencode 0.573s
ok  memwallet/internal/paths   0.106s
ok  memwallet/internal/redact  13.163s
ok  memwallet/internal/store   2.208s
ok  memwallet/internal/wallet  0.128s
```

**Lint**: ✅ 0 issues — `golangci-lint run`

**Build**: ⚠️ No ejecutado — regla del usuario (AGENTS.md: nunca `go build` sin pedido explícito). La verificación canónica de este cambio es `go test` + `golangci-lint` (definida en tasks.md). No bloquea.

**Coverage**: ➖ No configurado (no existe `openspec/config.yaml`).

**Regresión**: ✅ Los 6 paquetes no tocados por el cambio (hooks, memory, opencode, redact, wallet) y los 3 compartidos (store, paths, cmd) pasan sin cambios de comportamiento: `go test ./...` verde completo; el daemon sigue cumpliendo sus contract tests (ES-1..ES-5, `TestContractEvolution`, `TestContractHealthShape`).

---

## Spec Compliance Matrix

| Req | Escenario | Test | Resultado |
|-----|-----------|------|-----------|
| REQ-A | SC-1 Dry-run no escribe | `internal/claude/scanner_test.go` > `TestScannerRun` "SC-1 dry-run: contabiliza candidatas sin escribir" (fakes sin llamadas a CreateSession/AddRequest/CloseSession) + `cmd/memwallet/cli_test.go` > `TestCmdSyncClaudeDryRun` (stats del daemon = 0 tras dry-run) | ✅ COMPLIANT |
| REQ-A | SC-2 Re-run idempotente | `scanner_test.go` > "SC-2 re-run idempotente: ya sincronizadas → skipped" (Skipped=1, 0 escrituras) + `cli_test.go` > `TestCmdSyncClaudeReRunIdempotente` (1 synced, re-run 0 synced, stats = 1 request sin duplicar) | ✅ COMPLIANT |
| REQ-A | SC-3 Sesión activa (<24h) se salta; `--threshold` menor sincroniza | `scanner_test.go` > "SC-3/SC-4 actividad reciente skip; --force sincroniza" (reciente → Skipped=1 con umbral default) + `internal/daemon/server_test.go` > `TestSyncClaude` (threshold_hours:12 → opts.Threshold=12h) | ✅ COMPLIANT¹ |
| REQ-A | SC-4 `--force` sincroniza sin duplicar | `scanner_test.go` > "SC-3/SC-4..." (force → Synced=1, created=1, ignora umbral) + dedupe UPSTREAM del umbral en `scanner.go:124` (`SessionSynced` antes del probe, ni `--force` lo saltea) | ✅ COMPLIANT² |
| REQ-A | SC-5 Solo transcripts main | `scanner_test.go` > "SC-5 solo main: subagents/tool-results excluidos" (glob `<dir>/*.jsonl`, G6) | ✅ COMPLIANT |
| REQ-A | SC-6 `--project` filtra | `scanner_test.go` > "SC-6 --project filtra por prefijo del cwd" (prefijo D9) + `internal/daemon/contract_test.go` > `TestContractSyncClaude` (Project `C:\repo` matchea por prefijo) | ✅ COMPLIANT |
| REQ-A | SC-7 `--since` limita | `scanner_test.go` > "SC-7 --since filtra el backfill window" (vieja → skip, nueva → candidata) | ✅ COMPLIANT |
| REQ-B | SC-8 Día correcto preservado | `internal/claude/sync_test.go` > "SC-8/SC-9: timestamps reales por turno y started_at del primer turno" (request[0].TS y request[1].TS = día X, no el día del sync) | ✅ COMPLIANT |
| REQ-B | SC-9 started_at real | `sync_test.go` > "SC-8/SC-9..." (StartedAt = primer turno) + `internal/store/repos_test.go` > `TestCreateSessionStartedAt` (explícito persiste exacto / zero → Now) | ✅ COMPLIANT |
| REQ-C | SC-10 Contrato del endpoint | `contract_test.go` > `TestContractSyncClaude` (strictDecode del response, shape congelado, 400 since inválido, 400 threshold negativo, scan real sobre dir temp → 200) + `server_test.go` > `TestSyncClaude` (200 conteos+sessions, `"sessions":[]` nunca null, 400s, 500) | ✅ COMPLIANT |
| REQ-C | SC-11 CLI usa Client.SyncClaude | `internal/daemon/client_test.go` > `TestClientSyncClaude` (request EXACTO vía DisallowUnknownFields, response con sessions decodificada) + `cli.go` `cmdSyncClaude` transporta vía `newClient().SyncClaude` (ADR-0011) | ✅ COMPLIANT |
| REQ-D | SC-12 Hook + scanner concurrentes no duplican | `repos_test.go` > `TestSessionByExternalID` "external_id duplicado da ErrAlreadySynced (guarda-races G4, D4)" (UNIQUE 2067 → re-consulta → sentinel) + `sync_test.go` > "G4: ErrAlreadySynced → skip sin turnos (no doble conteo)" | ✅ COMPLIANT |
| REQ-E | SC-13 Ticker off por defecto | `cmd/memwallet/cli_test.go` > `TestStartScanTicker` "SC-13: off default → cero scans" + `TestParseDaemonFlags` (scanClaude default false) | ✅ COMPLIANT |
| REQ-E | SC-14 Ticker periódico 30 min | `cli_test.go` > `TestStartScanTicker` "SC-14: on → corre con el intervalo y el ctx lo detiene" + `TestRunScanLoop` (interval 1ms, ctx cancelado, umbral default 24h, log de conteos/errores) + `TestParseDaemonFlags` (default 30m, custom parseable) | ✅ COMPLIANT |
| REQ-F | SC-15 Override de test | `internal/paths/paths_test.go` > `TestClaudeProjectsPathFor` "override MEMWALLET_CLAUDE_PROJECTS" (gana sobre `%USERPROFILE%`/`$HOME`; Windows/Unix/WSL) | ✅ COMPLIANT |

**Compliance summary**: 15/15 escenarios compliant. (AC-1 por día es válido: REQ-B preserva `r.ts`/`started_at` reales, verificados en sync_test.go y repos_test.go.)

¹ SC-3 AND ("`--threshold` menor sí la sincroniza"): sin test DIRECTO del scanner con threshold custom > 0 — el código lo soporta (`scanner.go:104-107,146`: threshold custom sustituye al default en la comparación) y la traducción daemon→scanner está probada (`TestSyncClaude`), pero el sub-caso "sesión <24h sincroniza con threshold menor" no tiene caso propio. Ver SUGGESTION.

² SC-4 AND ("el dedupe evita duplicar bajo `--force`"): garantizado estructuralmente porque `SessionSynced` corre ANTES del umbral (`scanner.go:124`); el caso force + ya-sincronizada no tiene test directo. Ver SUGGESTION.

---

## Correctness (Static — Structural Evidence)

| Requisito | Estado | Notas |
|-----------|--------|-------|
| REQ-A Scanner manual | ✅ Implementado | `scanner.go`: glob `<dir>/*/*.jsonl` main only (G6), dedupe `SessionSynced` pre-probe, filtros en orden dedupe→cwd→since→umbral→project, `DryRun` sin escrituras, fail-open D2, `ErrTranscriptTooLarge`→skipped, cwd ausente→errors++ |
| REQ-B Timestamps reales | ✅ Implementado | `transcript.go` `Turn.Timestamp` RFC3339Nano (inválido→zero); `sync.go` StartedAt=primer turno, `TS` por turno; `CloseSession` intacto (AC-1 agrega por `r.ts`) |
| REQ-C Endpoint + Client | ✅ Implementado | DTOs en `api.go` (fuente única), `POST /v1/sync/claude` en `routes()`, `Client.SyncClaude` + `NewClientWithTimeout`; `sessions` normalizado a `[]` (proyección estable) |
| REQ-D Guarda-races UNIQUE | ✅ Implementado | `store.go` sentinel `ErrAlreadySynced`; `repos_sessions.go` `isUniqueConstraint` (2067) + re-consulta `SessionByExternalID` → sentinel; syncer hace `errors.Is` → skip sin turnos |
| REQ-E Ticker | ✅ Implementado | `cmd/`: `runScanLoop` (time.Ticker + Stop en ctx.Done), `startScanTicker` no-op si off; flags `--scan-claude` (off default) / `--scan-claude-interval` (30m) |
| REQ-F ClaudeProjectsPath | ✅ Implementado | `paths.go` `claudeProjectsPathFor(goos,getenv)` patrón ADR-0012 + override `MEMWALLET_CLAUDE_PROJECTS` |

---

## Coherence (Design)

| Decisión | Cumplida | Notas |
|----------|----------|-------|
| D1 Scanner compone Syncer (interfaz consumidor) | ✅ Sí | `ScannerDeps{Syncer,Logger,ProjectsDir}`; método público nuevo `Syncer.SessionSynced` (dedupe sin filtrar `store` al scanner) |
| D2 Probe acotado head/tail 64KB | ✅ Sí | `probeWindow=64<<10`; `firstCwdNoMemory` (ignora `memory/`) + `lastTimestamp` (truncada/inválida → previa); fail-open sin `last`; sin cwd → skip+error |
| D3 Sync síncrono budget 10 min | ⚠️ Desviación menor | `scanTimeout` vive en `api.go`, no en `cmd/` (design lo listaba en cmd/): cmd/ no puede exportarle constantes al daemon (dirección de imports). Desvío documentado en código + T-10. CLI con headroom: `NewClientWithTimeout(_, 11min)` |
| D4 Guarda-races UNIQUE 2067 + sentinel | ✅ Sí | Re-consulta + `store.ErrAlreadySynced`; el perdedor de la carrera RETORNA sin agregar turnos |
| D5 Timestamps reales (G1) | ✅ Sí | `StartedAt` aditivo (zero → Now), `r.ts` por turno; retrocompatible sin migraciones |
| D6 Endpoint + `Deps.Scanner` seam | ✅ Sí | Interfaz `ClaudeScanner`; `Deps.Scanner` REQUERIDO (New panica si nil, ADR-0008); ruta siempre registrada en `routes()` |
| D7 Ticker 30 min en cmd/ (daemon HTTP puro) | ✅ Sí | Interfaz local `scanRunner` (SOLID); MISMO scanner inyectado en `Deps`; `--scan-claude` off default |
| D8 ClaudeProjectsPath (ADR-0012) | ✅ Sí | Windows `%USERPROFILE%` / Unix `$HOME`, override para tests |
| D9 cwd aproximado prefijo | ✅ Sí | `--project` con `strings.HasPrefix(cwd, project)`; limitación de fragmentación documentada en ADR-0014 |

**Coherence estructural**: los tests del cambio viven en `internal/store/repos_test.go` (no en `repos_sessions_test.go` como lista la tabla File Changes del design) — desvío documentado en T-2 ("el repo consolida ahí"). No funcional.

---

## Issues Found

**CRITICAL** (debe arreglarse antes de archivar):
- None

**WARNING** (debería arreglarse):
- Desviación del design D3: `scanTimeout` (10 min) en `internal/daemon/api.go` en vez de `cmd/` — forzada por la dirección de imports; documentada en código y en T-10. No requiere acción.
- Desviación del design File Changes: tests de store en `repos_test.go` en vez de `repos_sessions_test.go` — documentada en T-2. No requiere acción.
- Build no ejecutado por regla del usuario; la verificación canónica del cambio (test + lint) pasó al 100%.
- **Riesgo abierto del proposal**: `claude-sonnet-5` es intro pricing con `date_expires: 2026-08-31` (ADR-0005) — al expirar, el backfill de julio puede quedar con `cost_usd NULL` (fail-soft). Documentado en ADR-0014 (consecuencias); NO se cierra en la implementación: verificar/editar la tarifa al expirar. No bloquea el archive.

**SUGGESTION** (nice to have):
- SC-3 AND: agregar un caso en `TestScannerRun` con `ScanOptions{Threshold: <menor>}` sincronizando una sesión < 24h (hoy solo se prueba el default y `--force`).
- SC-4 AND: caso `--force` sobre transcript YA sincronizado → Skipped (no duplicado); hoy garantizado estructuralmente por el orden `SessionSynced` → umbral (`scanner.go:124`).
- `defaultScanThreshold` duplicado entre `cmd/` y `internal/claude` (espejo documentado en el código "mantener en sync"); exportarlo de `internal/claude` eliminaría el riesgo de divergencia.
- Spec REQ-C lista la response solo con 4 campos; design + implementación agregan `sessions` (fuente de verdad del CLI). No es violación (el design es autoritativo y SC-10 no la prohíbe), pero el spec podría mencionarla.

---

## Verdict

**PASS WITH WARNINGS** — Apply completo (16/16 tasks), 15/15 escenarios del spec con evidencia de test verde, lint 0 issues, sin regresiones. Desvíos menores documentados y justificados; riesgo sonnet-5 abierto por diseño (fail-soft + seguimiento en ADR-0014). Listo para archivar y para el dogfooding real en Claude Code (`memwallet sync claude` manual + `--scan-claude` opcional).
