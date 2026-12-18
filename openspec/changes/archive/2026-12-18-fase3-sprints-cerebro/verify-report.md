# Verification Report — fase3-sprints-cerebro

**Fecha:** 2026-12-18 · **Modo:** hybrid (openspec + engram) · **Veredicto:** PASS WITH WARNINGS

---

## Completeness

| Metric | Value |
|--------|-------|
| Tasks total | 15 |
| Tasks complete | 15 |
| Tasks incomplete | 0 |

Todas las tareas `[x]` en `tasks.md` (Phase 1..4). `state.yaml` listo para archivar (`verify: done`).

---

## Build & Tests Execution

- **Tests**: ✅ 16/16 paquetes OK (`exit 0`) — `go test -count=1 ./...`
- **Vet (Windows)**: ✅ `go vet ./...` (`exit 0`)
- **Vet (Linux cross)**: ✅ `$env:GOOS='linux'; go vet ./...` (`exit 0`)
- **Lint**: ✅ `golangci-lint run` → `0 issues.` (`exit 0`)
- **Build**: ⚠️ No ejecutado explícitamente (`go build` prohibido por regla del usuario en `AGENTS.md`; todos los binarios/tests compilan bajo `go test` y `go vet`).
- **Coverage**: ➖ No configurado (`openspec/config.yaml` sin umbral).

---

## Spec Compliance Matrix

| Req | Escenario | Evidencia en Tests (`go test -count=1 ./...`) | Resultado |
|-----|-----------|-----------------------------------------------|-----------|
| REQ-S1 | Start/close happy path y rechazo 409 segundo sprint activo | `internal/store/repos_sprints_test.go` > `TestSprintRepoLifecycleAndAutoAttach` · `internal/daemon/server_test.go` > `TestSprintsHTTPWorkflowAndReport` · `cmd/memwallet/cli_test.go` > `TestCmdSprintLifecycleAndMemorySearch` | ✅ COMPLIANT |
| REQ-S2 | Auto-asociación `sessions.sprint_id` al sprint activo / `NULL` si no hay activo | `internal/store/repos_sprints_test.go` > `TestSprintRepoLifecycleAndAutoAttach` | ✅ COMPLIANT |
| REQ-S3 | Reporte Token Burndown, ahorro caché y sprint vacío sin NaN/división por cero | `internal/sprint/service_test.go` > `TestSprintServiceRetrospectiveAndReport` · `internal/daemon/server_test.go` > `TestSprintsHTTPWorkflowAndReport` · `cmd/memwallet/cli_test.go` > `TestCmdSprintLifecycleAndMemorySearch` | ✅ COMPLIANT |
| REQ-M1 | Vitalidad Ebbinghaus/ACT-R y refuerzo por `RecordHits` | `internal/memory/decay_test.go` > `TestComputeVitality` · `internal/memory/memory_test.go` > `TestServiceGuardContextAndSearch` | ✅ COMPLIANT |
| REQ-M2 | Promoción hot (`hits >= 2 && vitality >= 0.6`) y archivo lógico cold (`hits == 0 && vitality < 0.25`) en `sprint close` | `internal/memory/decay_test.go` > `TestRetrospectivePredicates` · `internal/sprint/service_test.go` > `TestSprintServiceRetrospectiveAndReport` · `internal/store/repos_sprints_test.go` > `TestMemoryRepoFTS5SanitizerAndLifecycle` | ✅ COMPLIANT |
| REQ-M3 | Búsqueda FTS5 BM25×vitalidad, insensible a diacríticos y sanitizada (API + CLI + MCP) | `internal/store/repos_sprints_test.go` > `TestMemoryRepoFTS5SanitizerAndLifecycle` · `internal/daemon/server_test.go` > `TestSearchMemoriesAndCacheAwareContextHTTP` · `internal/mcpserver/tools_test.go` > `TestMemorySearchRequiereQuery` & `TestMemorySearchEncuentraConDiacriticos` · `cmd/memwallet/cli_test.go` > `TestCmdSprintLifecycleAndMemorySearch` | ✅ COMPLIANT |
| REQ-SEC1 | Contexto `Stable`+`Dynamic`, `<memwallet_context data_only="true">`, guard `injection_suspect` y paridad Go/JS | `internal/memory/guard_test.go` > `TestInspectContent` & `TestEscapeXMLContent` · `internal/memory/memory_test.go` > `TestServiceGuardContextAndSearch` · `internal/daemon/render_test.go` > `TestRenderContextEnvelope` · `internal/opencode/shim_test.go` > `TestShimContratoSinDeriva` | ✅ COMPLIANT |

**Resumen:** 7/7 requisitos y 100% de los escenarios cubiertos y pasando en ejecución real; `contract_test.go` (`TestContractES1toES5`, `TestContractEvolution`, `TestContractHealthShape`, `TestContractSyncClaude`) sin regresiones.
