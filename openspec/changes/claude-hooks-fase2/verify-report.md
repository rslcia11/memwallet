# Verification Report — claude-hooks-fase2

**Fecha:** 2026-08-10 · **Modo:** hybrid (openspec + engram) · **Veredicto:** PASS WITH WARNINGS

---

## Completeness

| Metric | Value |
|--------|-------|
| Tasks total | 20 |
| Tasks complete | 20 |
| Tasks incomplete | 0 |

Todas las tareas `[x]` en `tasks.md`. `state.yaml`: `apply: done`, `verify: pending`.

---

## Build & Tests Execution

**Tests**: ✅ 10/10 paquetes OK (exit 0) — `go test ./... -count=1`

```
ok  memwallet/cmd/memwallet   1.549s
ok  memwallet/internal/claude  0.960s
ok  memwallet/internal/daemon  2.235s
ok  memwallet/internal/hooks   0.102s
ok  memwallet/internal/memory  0.454s
ok  memwallet/internal/opencode 0.375s
ok  memwallet/internal/paths   0.087s
ok  memwallet/internal/redact  10.383s
ok  memwallet/internal/store   1.426s
ok  memwallet/internal/wallet  0.115s
```

**Lint**: ✅ 0 issues — `golangci-lint run` (golangci-lint 2.12.2)

**Build**: ⚠️ No ejecutado — regla del usuario (AGENTS.md: nunca `go build` sin pedido explícito). La verificación canónica de este cambio es `go test` + `golangci-lint` (definida en tasks.md). No bloquea.

**Coverage**: ➖ No configurado (no existe `openspec/config.yaml`).

---

## Spec Compliance Matrix

| Req | Escenario | Test | Resultado |
|-----|-----------|------|-----------|
| REQ-14.1 | Turnos assistant acumulados con cache | `internal/claude/transcript_test.go` > "N turnos assistant con cache se acumulan" | ✅ COMPLIANT |
| REQ-14.1 | Línea malformada no rompe el parse | `transcript_test.go` > "línea no-JSON al medio se saltea sin romper el parse" | ✅ COMPLIANT |
| REQ-14.1 | `<synthetic>` descartado | `transcript_test.go` > "`<synthetic>` descartado" | ✅ COMPLIANT |
| REQ-14.1 | requestIds duplicados deduplicados | `transcript_test.go` > "requestIds duplicados se deduplican" + "sin requestId deduplica por message.id" | ✅ COMPLIANT |
| REQ-14.1 | Transcript gigante → error tipificado sin crash | `transcript_test.go` > "transcript gigante → ErrTranscriptTooLarge sin crash" (maxLines=2 inyectado) | ✅ COMPLIANT |
| REQ-14.2 | cache_read + cache_creation sumados a input | `internal/claude/sync_test.go` > "sesión CC real → 1 sesión + requests normalizados" (assert Input=150/Cached=50/Output=20) | ✅ COMPLIANT |
| REQ-14.3 | Sesión CC real → requests por turno correctos | `sync_test.go` > "sesión CC real → 1 sesión + requests normalizados" (1 sesión claude-code + 2 requests, cerrada) | ✅ COMPLIANT |
| REQ-14.3 | Subagentes sumados al total | `sync_test.go` > "subagentes sumados a la misma sesión" (main + 2 agentes = 3 requests, misma sesión) | ✅ COMPLIANT |
| REQ-14.3 | Re-sync idempotente por sessionId | `sync_test.go` > "re-sync idempotente por sessionId" (0 sesiones/requests/cerradas) | ✅ COMPLIANT |
| REQ-14.4 | SessionEnd válido → 204 y sync completo | `cmd/memwallet/cli_test.go` > `TestHooksClaudeRegistro` (session-end on → 204, off → 404) | ✅ COMPLIANT |
| REQ-14.4 | Sync falla → la sesión CC no se rompe | `internal/hooks/hooks_test.go` > `TestSyncingHookErrorNoRompe204` + `TestHooksSiempre204` | ✅ COMPLIANT |
| REQ-14.5 | Merge preserva hooks existentes | `internal/claude/install_test.go` > `TestInstallHooksRequisitos` (preserva rtfm + session-stop, agrega SessionEnd + allowlist + timeout 60, idempotente, backup) | ✅ COMPLIANT |
| REQ-14.5 | Uninstall restaura el backup | `install_test.go` > `TestUninstallHooksRequisitos` (restaura .bak, best-effort sin .bak) | ✅ COMPLIANT |
| REQ-14.6 | source 'claude-code' aceptado | `internal/store/migrations_test.go` > `TestMigrateUpgradeKeepsData` (INSERT claude-code OK, bogus rechazado, FK=1 tras migración) | ✅ COMPLIANT |
| REQ-14.7 | Modelo sin precio → cost_usd NULL (fail-soft) | `sync_test.go` > "modelo sin tarifa → cost_usd nil (fail-soft)" | ✅ COMPLIANT |
| REQ-14.8 | ADR redactado | `docs/adr/0013-hooks-claude-fase2.md` (existe; cubre SessionEnd único, transcript fuente, dedupe, normalización inclusive, tarifas verificadas) | ✅ COMPLIANT |

**Compliance summary**: 16/16 escenarios compliant. (Pricing de opus-4-8/sonnet-4-6 verificado además en `internal/wallet/pricing_test.go`: precios, sin `date_expires`, cache write 5m/1h.)

---

## Correctness (Static — Structural Evidence)

| Requisito | Estado | Notas |
|-----------|--------|-------|
| REQ-14.1 Parser transcripts | ✅ Implementado | `transcript.go`: DefaultMaxLines=200k, ErrTranscriptTooLarge, dedupe requestId/fallback message.id global entre archivos, subagentes glob, scanner 64MB |
| REQ-14.2 Normalización anthropic | ✅ Implementado | Syncer → `NormalizerFor("anthropic")`; input total inclusive |
| REQ-14.3 Sync de sesión | ✅ Implementado | `SyncSession`: retry 2×250ms, timeout 55s, SessionByExternalID → skip, CreateSession agent claude-code + ExternalID, CloseSession sin nota, cero turnos → no sesión |
| REQ-14.4 Hook HTTP SessionEnd | ✅ Implementado | `SessionEndPayload` real de CC, ruta `session-end` (reemplaza session-stop), 204 siempre, 400 solo JSON inválido |
| REQ-14.5 Instalador | ✅ Implementado | `install.go`: merge JSON, backup `.bak` solo si no contiene nuestro URL, uninstall restaura/rollback |
| REQ-14.6 CHECK memories.source | ✅ Implementado | 0002 table-rebuild con marker `-- requires_fk_off` + runner dedicado en `migrate.go` |
| REQ-14.7 Pricing | ✅ Implementado | opus-4-8 ($5/$25/$0.50/$6.25/$10), sonnet-4-6 ($3/$15/$0.30/$3.75/$6.00), sin date_expires |
| REQ-14.8 ADR-0013 | ✅ Implementado | ADR completo con decisiones + consecuencias |

---

## Coherence (Design)

| Decisión | Cumplida | Notas |
|----------|----------|-------|
| D1 Dedupe por sessionId (`external_id` + UNIQUE parcial) | ✅ Sí | models.go `ExternalID *string`; repos_sessions `SessionByExternalID`; 0003 con índice UNIQUE parcial |
| D2 Modelo más frecuente no-synthetic | ✅ Sí | `Transcript.DominantModel()` + `TestDominantModel` (synthetic ignorado aunque sea mayoría) |
| D3 Sync directo a repos (interfaces chicas) | ✅ Sí | `SessionRepo`/`RequestRepo`/`Pricer` en `sync.go`; reusa `wallet.Pricer` + normalizador; sin HTTP loopback |
| D4 Migraciones 0002/0003 + runner FK-off | ✅ Sí | Marker `-- requires_fk_off`, conn dedicada, `PRAGMA foreign_keys=OFF` fuera de tx, restore en defer |
| D5 Estructura de paquetes | ⚠️ Desviación menor | `SyncingHook.Syncer` es interfaz local `claudeSyncer` (en hooks) en vez de `*claude.Syncer` concreto — mejora válida exigida por T-16 (fake) y AGENTS.md (interfaces chicas lado consumidor); `claude.Syncer` la implementa estructuralmente. hooks→claude sigue siendo hoja |

---

## Issues Found

**CRITICAL** (debe arreglarse antes de archivar):
- None

**WARNING** (debería arreglarse):
- Desviación menor del design: `SyncingHook.Syncer` es interfaz en vez de tipo concreto. Es una mejora válida y documentada; no requiere acción.
- Build no ejecutado por regla del usuario; la verificación canónica del cambio (test + lint) pasó al 100%.

**SUGGESTION** (nice to have):
- Open Questions del design quedan como notas de dogfooding (no bloquean): `isCompactSummary` se cuenta como turno normal; timestamps usan `time.Now()` del sync.
- `TestLatenciaRequests` del daemon es flaky (límite 50ms; no relacionado con este cambio).

---

## Verdict

**PASS WITH WARNINGS** — Apply completo (20/20 tasks), 16/16 escenarios del spec con evidencia de test verde, lint 0 issues. Sin issues críticos; listo para archivar y para el dogfooding real en Claude Code.
