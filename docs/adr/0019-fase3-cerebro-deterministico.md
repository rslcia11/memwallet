# ADR-0019 — Fase 3A determinística: gobernanza SCRUM, decay, FTS5 y anti-poisoning

**Fecha:** 2026-12-18 · **Estado:** aceptado · **Cambio:** `fase3-sprints-cerebro`

## Contexto

Con el wallet (Fase 1) y el servidor MCP + hardening SOTA (Fase 2, ADR-0017/0018) completos, la tesis diferencial de `memwallet` (`DOCUMENTO_MAESTRO.md` §5) —gobernanza SCRUM por sprints, decay por uso, recuperación rápida y defensa contra envenenamiento de memoria— seguía sin lógica en las columnas reservadas de `0001_init.sql`. Mezclar de golpe la parte determinística con extractores LLM/embeddings habría acoplado dos riesgos distintos (esquema/ciclo de vida vs prompts/costos externos).

## Decisión

1. **División de Fase 3 en Slice 3A (determinístico, Go puro) y Slice 3B (LLM)**:
   - **Migración `0005_fase3_sprints_fts5.sql`**: agrega `memories.sprint_id`, índice único parcial `idx_sprints_active_project` (a lo sumo un sprint `active` por proyecto, atómico ante concurrencia) y tabla virtual `memories_fts` (`unicode61 remove_diacritics 2`) con triggers y `rebuild` inicial.
   - **Vitality / Decay (`internal/memory/decay.go`)**: curva de olvido de Ebbinghaus (`R = exp(-t/S)`) con refuerzo tipo ACT-R por `hits` (`S = S0(scope) + 2*hits`) en Go puro con reloj inyectable. Al recuperar contexto (`memory.Service.Context`) se incrementan `hits` y `last_hit_at`.
   - **Retrospectiva automática (`internal/sprint/service.go`)**: `sprint close` promueve memorias usadas (`hits >= 2 && vitality >= 0.60`) a `scope='project'` y archiva lógicamente (`invalidated_at`, nunca `DELETE`) las frías (`scope='session' && hits == 0 && vitality < 0.25`), además de reportar burndown, ratio `input:output`, `cache_hit_rate` y ahorro estimado de caché por modelo.
   - **Búsqueda local FTS5 (`memory search` + MCP `memory_search`)**: sanitizador estricto (`SanitizeFTSQuery`, envuelve tokens alfanuméricos en comillas) y re-rank `BM25 × (0.2 + 0.8*vitality)`.
   - **Defensa en profundidad anti-memory-poisoning (OWASP LLM01, `internal/memory/guard.go` + `render.go` + `shim.mjs`)**: `SaveMemory` ejecuta detección en modo flag+neutralización (`injection_suspect`, fail-soft R4) y `RenderContextEnvelope` envuelve `stable_context` + `dynamic_context` en `<memwallet_context data_only="true">` con atributos de provenance (`id`, `scope`, `source`, `trust`) y escape de etiquetas de cierre contra delimiter breakout.

## Consecuencias

- Positivo: cero dependencias nuevas y cero CGo; `contract_test.go` (`DisallowUnknownFields`) sigue intacto porque los endpoints `/v1/sprints/*` y `/v1/memories/search` son aditivos y `GET /v1/context` reutiliza los campos existentes `Stable`/`Dynamic` y `Manifest`.
- Positivo: la base queda lista para Slice 3B (detector de fricción, extractor barato, juez de contradicciones y export git).
- Tradeoff aceptado: los umbrales de retrospectiva (`2 / 0.60 / 0.25`) son defaults fijos en Slice 3A y pasarán a config YAML junto con las preferencias del extractor en Slice 3B.
