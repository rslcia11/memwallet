# Tasks: fase3-sprints-cerebro (Fase 3A)

## Phase 1: Schema & Store (`internal/store`)

- [x] 1.1 Crear `internal/store/migrations/0005_fase3_sprints_fts5.sql` con `memories.sprint_id`, `idx_sprints_active_project`, tabla virtual `memories_fts` (`unicode61 remove_diacritics 2`), triggers insert/update/delete y `rebuild` (REQ-S1, REQ-M3).
- [x] 1.2 Actualizar `internal/store/models.go` con `Sprint`, `SprintReport`, `SprintSessionStat`, `MemorySearchHit` y `SprintID` en `Memory`/`SaveMemoryParams`/`CreateSessionParams`.
- [x] 1.3 Implementar `internal/store/repos_sprints.go` (`StartSprint`, `ActiveSprint`, `CloseSprint`, `SprintReport`, `ErrActiveSprintExists`) + actualizar `repos_sessions.go` para auto-asociar sesiones al sprint activo (REQ-S1, REQ-S2, REQ-S3).
- [x] 1.4 Ampliar `internal/store/repos_memories.go` con `RecordHits`, `StableMemories`, `SprintMemories`, `PromoteMemory`, `ArchiveMemory` y `SearchMemories` con sanitizador FTS5 (REQ-M1, REQ-M2, REQ-M3).

## Phase 2: Domain Services (`internal/memory`, `internal/sprint`)

- [x] 2.1 Implementar `internal/memory/decay.go` (`ComputeVitality` Ebbinghaus+ACT-R, `DecayConfig` con `now` inyectable) y tests table-driven en `decay_test.go` (REQ-M1).
- [x] 2.2 Implementar `internal/memory/guard.go` (detección de imperativos/delimitadores OWASP LLM01 + helpers de escape XML) y tests en `guard_test.go` (REQ-SEC1).
- [x] 2.3 Actualizar `internal/memory/service.go` (`SaveMemory` pasa por redactor + `Guard`, `ContextBundle` devuelve `Stable`+`Dynamic` y llama `RecordHits`, `Search` re-rankea por `BM25 × vitality`).
- [x] 2.4 Crear `internal/sprint/service.go` (`Start`, `Active`, `Close` con retrospectiva automática de promoción/archivo, `Report` con burndown y ahorro caché) + `sprint_test.go` (REQ-S1, REQ-S3, REQ-M2).

## Phase 3: HTTP API, Cache-Aware XML, MCP & Shim

- [x] 3.1 Agregar DTOs y handlers en `internal/daemon/api.go`, métodos en `client.go` y wiring en `server.go` para `/v1/sprints/*`, `/v1/memories/search`, y `GET /v1/context` con `Stable`+`Dynamic` (REQ-S1..S3, REQ-M3, REQ-SEC1).
- [x] 3.2 Actualizar `internal/daemon/render.go` (`RenderContextEnvelope` XML declarativo `<memwallet_context data_only="true">` con `stable`/`dynamic`, provenance y escape; `RenderSprintReport`) + `render_test.go`.
- [x] 3.3 Actualizar `internal/opencode/shim/shim.mjs` con el espejo exacto de `renderEnvelope` XML (`stable` + `dynamic`) y verificar paridad en `internal/opencode/shim_test.go`.
- [x] 3.4 Registrar 5º tool `memory_search` en `internal/mcpserver/server.go` y `tools.go` + tests en `tools_test.go` (REQ-M3).

## Phase 4: CLI, Verification & Docs

- [x] 4.1 Agregar subcomandos `sprint start|status|close|report` y `memory search` en `cmd/memwallet/cli.go` + tests en `cli_test.go`.
- [x] 4.2 Agregar tests de migración `0005`, store, API HTTP y verificar `go test -count=1 ./...`, `go vet ./...`, `golangci-lint run` (sin `go build`, `contract_test.go` intacto).
- [x] 4.3 Crear `docs/adr/0019-fase3-cerebro-deterministico.md` y actualizar `docs/estado-2026-12-18.md`.
