# Proposal: fase3b-friccion-contradicciones — Fricción Estructural, Extractor LLM, Contradicciones y Export Git (Fase 3B)

## Intent

Slice 3A (`0481d3d`) entregó gobernanza SCRUM, decay Ebbinghaus/ACT-R, FTS5 y framing anti-poisoning, pero las memorias aún se cargan manualmente (`remember`) o al cierre de sesión, y las contradicciones no se resuelven. Fase 3B completa la tesis de `DOCUMENTO_MAESTRO.md` (§2, §6.3, §7.2, §7.5): detectar fricción real en transcripts, extraer lecciones/patrones con modelo barato (o fallback determinístico offline), invalidar contradicciones con linaje temporal auditable (`invalidated_by`), y compartir memoria `project` vía git (`.memwallet/memory.jsonl`).

## Scope

### In Scope
- **Detector estructural de fricción (`internal/friction`) + eventos de Claude Code (`internal/claude/events.go`)**: señales estructurales (errores consecutivos, firma repetida, churn sobre mismo archivo, repetición idéntica) → episodios en SQLite (`episodes`, migración `0006`).
- **Cliente LLM OpenAI-compatible puro Go (`internal/llm`) + Extractor (`internal/extractor`)**: `net/http` stdlib (Ollama, DeepSeek, Kimi, OpenRouter); redacción obligatoria `redact.Redact` ANTES de salir de loopback (§7.2); fallback determinístico offline (fail-soft R4).
- **Resolutor de contradicciones (`internal/memory/contradiction.go`)**: top-K=5 candidatas vía FTS5 existente + juez LLM (`contradicts|duplicate|complements|independent`) marcando `invalidated_at` + `invalidated_by` (nunca `DELETE`), más `memory supersede` y `memory history` manuales.
- **Sync de memoria de equipo vía git (`internal/syncgit`)**: `memory export` / `memory import` en `.memwallet/memory.jsonl` determinístico, idempotente por `content_hash`, pasando siempre por `redact` + `guard`.

### Out of Scope
- Proxy SSE de red, embeddings vectoriales/ONNX, extracción de `opencode.db` (`part`), instaladores multi-SO y harness público (Fase 4 / v2).

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/store/migrations/0006_fase3b_episodes_team.sql` | New | Tabla `episodes`, `memories.episode_id`, `memories.content_hash`, índice único |
| `internal/store/` (`models.go`, `repos_episodes.go`, `repos_memories.go`) | New/Mod | CRUD episodios, linaje `invalidated_by`, dedupe `content_hash` |
| `internal/claude/events.go` + `internal/friction/` | New | Extracción de `ToolEvent` y detector por máquina de estados |
| `internal/llm/` + `internal/extractor/` | New | Cliente HTTP OpenAI-compatible + extractor con redacción previa y fallback |
| `internal/memory/contradiction.go` + `internal/syncgit/` | New | Top-K FTS5 + juez + export/import `.memwallet/memory.jsonl` |
| `internal/daemon/` + `cmd/memwallet/cli.go` + `docs/adr/0020-*.md` | New/Mod | Endpoints `/v1/episodes/*`, `/v1/memories/{id}/*`, `export/import`, CLI, ADR |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| Fuga de secretos al LLM externo | High | `redact.Redact` obligatorio antes de armar el prompt (cubierto por test) |
| JSON roto o timeout del LLM | Medium | Parse estricto + fail-soft inmediato al extractor determinístico |
| Falsos positivos al invalidar | Medium | Solo mismo `project_id` y `confidence >= 0.75`; linaje auditable/reversible |

## Rollback Plan

Migración `0006` es puramente aditiva. Con `MEMWALLET_LLM_URL` vacío el flujo corre 100% determinístico offline sin tocar Fase 1–3A ni `contract_test.go`.

## Dependencies

Cero dependencias externas nuevas (Go stdlib `net/http`, `crypto/sha256`, `encoding/json`).

## Success Criteria

- [ ] Loops de error y churn en transcripts abren/cierran episodios resueltos en SQLite.
- [ ] Ningún secreto sin redactar sale hacia `llm.Client`; ante fallo LLM actúa el fallback determinístico.
- [ ] Contradicciones marcan `invalidated_at` + `invalidated_by` en top-K FTS5 sin `DELETE`.
- [ ] `memory export`/`import` en `.memwallet/memory.jsonl` es determinístico, idempotente y re-sanitizado.
