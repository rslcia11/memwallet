# Proposal: fase3-sprints-cerebro — Gobernanza SCRUM, Decay, FTS5 y Anti-Poisoning (Fase 3A)

## Intent

`memwallet` ya tiene un wallet de costos sólido (Fase 1–2), pero su tesis diferencial (`DOCUMENTO_MAESTRO.md` §5) —memoria con ciclo de vida + economía de tokens por sprint— sigue en esqueleto (`sprints`, `vitality`, `hits`, `invalidated_by` sin lógica). Este Slice 3A determinístico (cero dependencia de LLM externo) entrega el ciclo completo SCRUM + decay + búsqueda FTS5 + defensa anti-poisoning, dejando listos los seams para Fase 3B (detector de fricción, extractor LLM y resolutor de contradicciones).

## Scope

### In Scope
- **Gobernanza SCRUM + Token Burndown**: `sprint start|status|close|report`, 1 sprint activo por proyecto (UNIQUE parcial SQLite), auto-asociación de sesiones nuevas al sprint activo, reporte de economía (costo USD, tokens, ratio `input:output` vs `<40:1`, `cache_hit_rate` vs `>80%`, ahorro estimado por caché).
- **Vitality / Decay (Ebbinghaus + ACT-R)** + `RecordHits` en lectura de contexto + **retrospectiva automática** al cerrar sprint (promoción `session/sprint → project` por hits/vitalidad; poda lógica vía `invalidated_at`, nunca `DELETE` físico).
- **Búsqueda local FTS5 (BM25 × vitality)** con `unicode61 remove_diacritics 2` + sanitizador de queries + 5º tool MCP `memory_search`.
- **Inyección cache-aware (`stable` + `dynamic`) + Anti-Poisoning (OWASP LLM01)**: poblar `ContextEnvelope.Stable` (`project`) y `Dynamic` (`sprint/session`) sin romper el wire JSON congelado; framing XML declarativo con escape de delimitadores + guard de imperativos (`internal/memory/guard.go`).

### Out of Scope (Fase 3B)
- Detector estructural de fricción por episodios, extractor LLM (DeepSeek/Haiku/Ollama), embeddings vectoriales, juez LLM de contradicciones y export git `.memwallet/memory.jsonl`.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/store/migrations/0005_fase3_sprints_fts5.sql` | New | `memories.sprint_id`, índice único sprint activo, `memories_fts` + triggers |
| `internal/store/` (`repos_sprints.go`, `repos_memories.go`, `repos_sessions.go`) | New/Mod | CRUD sprints, `RecordHits`, `SearchMemories`, promoción/archivo, auto-sprint |
| `internal/memory/` (`decay.go`, `guard.go`, `service.go`) | New/Mod | Ebbinghaus+ACT-R, detección de injection, `Search`/`Context` |
| `internal/sprint/` | New | Servicio SCRUM + retrospectiva + burndown |
| `internal/daemon/` (`api.go`, `render.go`, `client.go`) | Modified | Rutas `/v1/sprints/*`, `/v1/memories/search`, render XML cache-aware |
| `internal/mcpserver/` + `internal/opencode/shim/shim.mjs` | Modified | 5º tool `memory_search` + espejo XML `stable`/`dynamic` |
| `cmd/memwallet/cli.go` + `docs/adr/0019-*.md` | New/Mod | Subcomandos `sprint` / `memory search` + ADR-0019 |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| Deriva XML entre `render.go` y `shim.mjs` | Medium | Actualizar ambos juntos + ampliar `shim_test.go` |
| Queries FTS5 con puntuación rompen SQL | High | Sanitizador estricto tokenizando entre comillas dobles |
| Ruptura de contrato `/v1` (`DisallowUnknownFields`) | Low | Endpoints nuevos + reusar `ContextEnvelope.Stable`/`Dynamic` existentes |

## Rollback Plan

La migración `0005` es puramente aditiva. Revertir el cambio o deshabilitar las rutas nuevas mantiene intactos wallet, hooks, scanners y los 4 tools MCP actuales.

## Dependencies

Ninguna dependencia externa nueva (`modernc.org/sqlite` ya trae FTS5; decay usa stdlib `math`).

## Success Criteria

- [ ] Solo 1 sprint `active` por proyecto; sesiones nuevas se asocian automáticamente.
- [ ] `sprint report` calcula burndown, ratio `input:output`, `cache_hit_rate` y ahorro por caché.
- [ ] `sprint close` ejecuta retrospectiva: promueve memorias usadas y archiva lógicamente las frías.
- [ ] `memory_search` tolera acentos (`sesion` → `sesión`) y jamás falla con puntuación malformada.
- [ ] `RenderContextEnvelope` envuelve en XML declarativo escapando breakout tags y `contract_test.go` pasa sin cambios.
