# Tasks: fase3b-friccion-contradicciones (Fase 3B)

## Phase 1: Schema & Store (`internal/store`)

- [x] 1.1 Crear `internal/store/migrations/0006_fase3b_episodes_team.sql` (`episodes`, `memories.episode_id`, `memories.content_hash`, índice parcial `idx_memories_project_hash` no-unique para preservar compatibilidad con memorias locales repetidas y deduplicar por `ExistsByHash` al importar).
- [x] 1.2 Actualizar `internal/store/models.go` y `repos_memories.go` con `Episode`, `EpisodeID`, `ContentHash` SHA-256 determinístico y proyección actualizada.
- [x] 1.3 Implementar `internal/store/repos_episodes.go` (`SaveEpisode`, `ListEpisodes`, `SupersedeMemory`, `MemoryHistory`, `ExistsByHash`) + tests en `repos_episodes_test.go` y `migrations_test.go`.

## Phase 2: Friction, Events, LLM & Extractor

- [x] 2.1 Implementar `internal/friction/detector.go` (4 señales estructurales, severidad y resumen) + `detector_test.go` (REQ-F1).
- [x] 2.2 Implementar `internal/claude/events.go` (extracción `tool_use`/`tool_result` → `[]friction.ToolEvent`, tolerante a líneas corruptas) + `events_test.go` (REQ-F2).
- [x] 2.3 Implementar `internal/llm/client.go` (`OpenAICompatClient` sobre `net/http` + `NoopClient` desde env) + `client_test.go` con `httptest.Server`.
- [x] 2.4 Implementar `internal/extractor/extractor.go` (redacción `redact.Redact` obligatoria previa al LLM + fallback determinístico offline) + `extractor_test.go` (REQ-E1).

## Phase 3: Contradictions & Git Team Sync

- [x] 3.1 Implementar `internal/memory/contradiction.go` (top-K=5 FTS5 OR + `ContradictionJudge` LLM opcional + `Supersede`/`History` manuales) y wiring en `service.go` + `contradiction_test.go` (REQ-C1).
- [x] 3.2 Implementar `internal/syncgit/sync.go` (`Export` determinístico a `.memwallet/memory.jsonl` e `Import` idempotente por `content_hash` pasando por `redact` + `guard`) + `sync_test.go` (REQ-T1).

## Phase 4: HTTP API, CLI, Docs & Verify

- [x] 4.1 Agregar endpoints y client methods en `internal/daemon/{interfaces,server,api,client,render}.go` (`/v1/episodes/*`, `/v1/memories/{id}/invalidate|history`, `/v1/memories/export|import`) + `fase3b_test.go` (manteniendo `contract_test.go` intacto).
- [x] 4.2 Agregar subcomandos CLI en `cmd/memwallet/cli.go` (`friction analyze`, `memory supersede|history|export|import`) + `cli_test.go`.
- [x] 4.3 Crear `docs/adr/0020-fase3b-friccion-contradicciones.md`, actualizar `docs/estado-2026-12-18.md` y `AGENTS.md`, y verificar `go test -count=1 ./...`, `go vet ./...`, `GOOS=linux go vet ./...` y `golangci-lint run` (sin `go build`).
