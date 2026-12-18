# Design: fase3b-friccion-contradicciones (Fase 3B)

## Technical Approach

Pipeline 100% Go stdlib (cero SDKs LLM externos, cero CGo) compuesto sobre los seams de Fase 1–3A:
1. **Eventos → Fricción → Episodios (`0006`)**: `claude/events.go` normaliza `tool_use`/`tool_result` a `friction.ToolEvent`; `friction.Detector` agrupa episodios de fricción resuelta en SQLite (`episodes`).
2. **Redacción → Extractor (`llm` + `extractor`)**: `redact.Redact` sanea todo contexto antes de enviarlo al cliente OpenAI-compatible (`/v1/chat/completions` en `net/http`); si no hay LLM configurado o falla, actúa el extractor determinístico local.
3. **Top-K Contradicciones (`memory/contradiction.go`)**: consulta `K=5` candidatas vía `memories_fts` en el mismo `project_id`; un juez opcional (o `supersede` manual) encadena `invalidated_at` + `invalidated_by`.
4. **Equipo por Git (`internal/syncgit`)**: exporta/importa memorias `scope='project'` en `.memwallet/memory.jsonl` con `content_hash` SHA-256 e ingesta protegida (`redact` + `guard`).

## Architecture Decisions

| Decision | Choice | Alternatives | Tradeoff / Rationale |
|----------|--------|--------------|----------------------|
| Cliente LLM | `internal/llm` HTTP OpenAI-compatible (`net/http` stdlib) + `NoopClient` | SDK oficial OpenAI/Anthropic o Ollama-only | 0 deps nuevas; soporta Ollama, DeepSeek, Kimi y OpenRouter con una interfaz |
| Detección de fricción | Máquina de estados sobre 4 señales estructurales (`score >= 2.0`) | Enviar todo el transcript al LLM | Costo \$0 sin fricción, agnóstico de idioma, trigger exacto problema→solución |
| Candidatas de contradicción | Top-K=5 vía `memories_fts` + umbral `confidence >= 0.75` | Comparación O(n²) o embeddings ONNX | Acotado a O(K), cero CGo; `sqlite-vec` se enchufa luego sin cambiar la interfaz |
| Seguridad LLM | `redact.Redact` obligatorio previo al prompt | Redactar solo al guardar en DB | Cumple §7.2: secretos nunca salen a DeepSeek/OpenRouter |
| Sync de equipo | JSONL determinístico en `.memwallet/memory.jsonl` + `content_hash` | Servidor central o cloud sync | Local-first, mergeable en git y re-sanitizado en `import` |

## Data Flow

```
  Transcript JSONL ──► claude/events ──► friction.Detector ──► episodes (SQLite 0006)
                                                                       │
                                                                 redact.Redact
                                                                       ▼
  CLI / HTTP (/v1/episodes/analyze) ──────────────────────► extractor (LLM | Fallback)
                                                                       │
                                                                       ▼
  .memwallet/memory.jsonl ◄── syncgit ──► memory.Service (guard + FTS5 top-K judge) ──► store
```

## File Changes

| File | Action | Description |
|------|--------|-------------|
| `internal/store/migrations/0006_fase3b_episodes_team.sql` | Create | Tabla `episodes`, `memories.episode_id`, `memories.content_hash`, índice único |
| `internal/store/models.go` | Modify | `Episode`, `EpisodeSignal`, `EpisodeID`/`ContentHash` en `Memory` |
| `internal/store/repos_episodes.go` | Create | `SaveEpisode`, `ListEpisodes`, `SupersedeMemory`, `MemoryHistory`, `ExistsByHash` |
| `internal/store/repos_memories.go` | Modify | `content_hash` SHA-256 al guardar + scan actualizado |
| `internal/claude/events.go` | Create | Parser `tool_use`/`tool_result` → `[]friction.ToolEvent` |
| `internal/friction/detector.go` | Create | Señales estructurales (`errors`, `signature`, `churn`, `repeat`) |
| `internal/llm/client.go` | Create | `Client` interfaz + `OpenAICompatClient` (`net/http`) + `NoopClient` |
| `internal/extractor/extractor.go` | Create | `redact` previo + prompt JSON estricto + fallback determinístico |
| `internal/memory/contradiction.go`, `service.go` | Create/Mod | `ContradictionJudge`, `ResolveContradictions`, `Supersede`, `History` |
| `internal/syncgit/sync.go` | Create | `Export` determinístico e `Import` idempotente a `.memwallet/memory.jsonl` |
| `internal/daemon/` (`api.go`, `client.go`, `render.go`, `server.go`) | Modify | Nuevas rutas `/v1/episodes/*`, `/v1/memories/{id}/invalidate|history`, `/v1/memories/export|import` |
| `cmd/memwallet/cli.go` + `docs/adr/0020-*.md` | Create/Mod | `friction analyze`, `memory supersede|history|export|import`, ADR-0020 |

## Interfaces / Contracts

- **`llm.Client`**: `CompleteJSON(ctx context.Context, systemPrompt, userPrompt string) (string, error)`. Config env: `MEMWALLET_LLM_URL`, `MEMWALLET_LLM_MODEL`, `MEMWALLET_LLM_API_KEY`.
- **`friction.Detector`**: `Analyze(events []ToolEvent) []Episode` (puro, determinístico, sin IO).
- **`extractor.Extractor`**: `Extract(ctx context.Context, ep friction.Episode) (Lesson, error)` (redacta con `redact.Redact` antes de llamar `llm.Client`).
- **`memory.ContradictionJudge`**: `Judge(ctx context.Context, candidate store.Memory, existing []store.Memory) ([]Judgment, error)`.
- **Endpoints HTTP nuevos** (sin tocar DTOs congelados en `contract_test.go`):
  - `POST /v1/episodes/analyze` (`{root_path, transcript_path?, extract?, resolve_contradictions?}`)
  - `GET /v1/episodes?project_id=`
  - `POST /v1/memories/{id}/invalidate` (`{superseded_by_id?}` o `{content}` para `supersede`)
  - `GET /v1/memories/{id}/history`
  - `POST /v1/memories/export` / `POST /v1/memories/import`

## Testing Strategy

| Layer | What to Test | Approach |
|-------|--------------|----------|
| Unit | `friction`, `claude/events`, `extractor` (redacción + fallback), `contradiction`, `syncgit` | Table-driven + stubs |
| HTTP Mock | `llm.OpenAICompatClient` (`200`, `500`, timeout, JSON inválido) | `httptest.Server` |
| Store | Migración `0006` con DB previa, `episodes`, `invalidated_by` chain, `content_hash` dedupe | SQLite temp file |
| API / CLI | Nuevos endpoints + `friction analyze` + `memory supersede|history|export|import` | Daemon real; `contract_test.go` intacto |

## Migration / Rollout

Migración aditiva `0006_fase3b_episodes_team.sql` + backfill opcional de `content_hash` al exportar/guardar. Sin breaking changes en rutas existentes.

## Open Questions

1. **Activación del LLM (`internal/llm`)**: ¿**Opción A (recomendada)**: OFF por defecto (opt-in explícito vía `MEMWALLET_LLM_URL`/`MEMWALLET_LLM_MODEL`/`MEMWALLET_LLM_API_KEY`, fallback determinístico offline si no está configurado), o **Opción B**: auto-detectar Ollama en `127.0.0.1:11434` al arrancar?
2. **Memoria de equipo por git (`internal/syncgit`)**: ¿**Opción A (recomendada)**: incluir `memory export`/`import` (`.memwallet/memory.jsonl`) dentro de este cambio `fase3b-friccion-contradicciones`, o **Opción B**: separarla en `fase3c-team-git`?
