# Verification Report — fase3b-friccion-contradicciones

**Fecha:** 2026-12-18 · **Modo:** hybrid (openspec + engram) · **Veredicto:** PASS WITH WARNINGS

---

## Completeness

| Metric | Value |
|--------|-------|
| Tasks total | 12 |
| Tasks complete | 12 |
| Tasks incomplete | 0 |

Todas las tareas `[x]` en `tasks.md` (Phase 1..4).

---

## Build & Tests Execution

- **Tests**: ✅ 16/16 paquetes OK (`exit 0`) — `go test -count=1 ./...`
- **Vet (Windows)**: ✅ `go vet ./...` (`exit 0`)
- **Vet (Linux cross)**: ✅ `$env:GOOS='linux'; go vet ./...` (`exit 0`)
- **Lint**: ✅ `golangci-lint run` → `0 issues.` (`exit 0`)
- **Build**: ⚠️ No ejecutado explícitamente (`go build` prohibido por regla del usuario en `AGENTS.md`; todo el código y tests compilan bajo `go test` y `go vet`).
- **Coverage**: ➖ No configurado (`openspec/config.yaml` sin umbral).

---

## Spec Compliance Matrix

| Req | Escenario | Evidencia en Tests (`go test -count=1 ./...`) | Resultado |
|-----|-----------|-----------------------------------------------|-----------|
| REQ-F1 | Loop de 2+ errores seguido de edición y ejecución limpia produce episodio con `Resolved=true`, `FrictionScore >= 2.0`, señales y persistencia en `episodes`; sesión limpia no abre episodios | `internal/friction/detector_test.go` > `TestDetector_AnalyzeSignals` & `TestDetector_ResolvedErrorCycleWithScore` · `internal/store/repos_episodes_test.go` > `TestEpisodeRepo_SaveAndList` · `internal/daemon/fase3b_test.go` > `TestFase3B_HTTPFlowFrictionContradictionsAndSync` · `cmd/memwallet/cli_test.go` > `TestCmdFase3BFrictionSupersedeHistoryAndTeamSync` | ✅ COMPLIANT |
| REQ-F2 | Transcript Claude JSONL mixto (`tool_use`, `tool_result`, línea corrupta) sin romper `ParseTranscript` | `internal/claude/events_test.go` > `TestParseToolEvents` & `TestParseToolEventsWithLimit` · `internal/claude/transcript_test.go` > `TestParseTranscriptScenarios` | ✅ COMPLIANT |
| REQ-E1 | Redacción obligatoria previa al LLM + fallback determinístico cuando LLM falla o está apagado | `internal/extractor/extractor_test.go` > `TestExtract_DisabledLLMFallsBackDeterministically`, `TestExtract_RedactsBeforeCallingLLM`, `TestExtract_LLMErrorAndBadJSONFallback` · `internal/llm/client_test.go` > `TestFromEnvDefaultNoop`, `TestOpenAICompatClient_SuccessAndRetry`, `TestOpenAICompatClient_MaxBytesLimit` | ✅ COMPLIANT |
| REQ-C1 | Top-K=5 FTS5 (`MatchAny`), `SupersedeMemory` (`invalidated_at`, `invalidated_by`), relación `unrelated` deja activa la memoria, e historial con guard de ciclos | `internal/memory/contradiction_test.go` > `TestLLMContradictionJudge_RedactsBeforeLLM` & `TestService_ContradictionResolutionSupersedeAndHistory` · `internal/store/repos_episodes_test.go` > `TestMemoryRepo_SupersedeHistoryAndHash` & `TestMemoryRepo_MemoryHistoryCycleGuard` · `internal/daemon/fase3b_test.go` > `TestFase3B_HTTPFlowFrictionContradictionsAndSync` · `cmd/memwallet/cli_test.go` > `TestCmdFase3BFrictionSupersedeHistoryAndTeamSync` | ✅ COMPLIANT |
| REQ-T1 | Export determinístico a `.memwallet/memory.jsonl` e import idempotente por `content_hash` pasando por `redact.Redact` y `memory.InspectContent` | `internal/syncgit/sync_test.go` > `TestExportAndImport_DeterministicIdempotentAndSanitized` · `internal/daemon/fase3b_test.go` > `TestFase3B_HTTPFlowFrictionContradictionsAndSync` · `cmd/memwallet/cli_test.go` > `TestCmdFase3BFrictionSupersedeHistoryAndTeamSync` | ✅ COMPLIANT |

---

## Deviations & Alignment Notes

- **Índice `idx_memories_project_hash` no-unique (ADR-0020)**: `0006_fase3b_episodes_team.sql` crea un índice parcial regular en `(project_id, content_hash)` en lugar de `UNIQUE` para no romper `TestListMemories` (`repos_test.go`), que guarda memorias manuales idénticas en el mismo proyecto; la idempotencia de team sync se garantiza explícitamente vía `ExistsByHash` en `syncgit.Import`.
- **Gaps cerrados durante verify**: se añadieron `FrictionScore`/`Resolved` + detección de ciclo resuelto `2+ errores → edición → ejecución limpia` en `internal/friction/detector.go` (y propagación de `Resolved` en `handleAnalyzeEpisodes`), y caso explícito `RelationUnrelated` en `contradiction_test.go`.
