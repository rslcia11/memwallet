# ADR-0004 — Esquema de datos v0.1 (una DB global)

**Fecha:** 2026-08-05 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

El maestro §6.1 planteaba alternativa: una DB por proyecto en
`~/.memwallet/projects/{id}/`. RNF-7 (local-first) + AC-1 (stats
costo/sesión Y /proyecto) + RNF-3 (una sola cadena de migraciones) piden
una decisión única sobre el esquema inicial.

## Decisión

UNA base global `~/.memwallet/memwallet.db` con la tabla `projects` como
agrupador (migración `0001_init.sql`, derivada del §6.4 del maestro):

- `projects` (upsert por `root_path`), `sprints` (RESERVADA para SCRUM Fase
  2, sin lógica en v0.1), `sessions`, `requests` (CHECKs: tokens ≥ 0,
  `cost_usd` NULL = sin tarifa, `cache_hit IN (0,1)`), `memories`
  (CHECKs type/scope/source; columnas de decay `hits/vitality/last_hit_at`
  ya desde 0 para Fase 3; `invalidated_*` para Fase 2) + 6 índices.
- `episodes` y `embeddings` NO se crean en v0.1: entran por migración 0002+
  cuando exista la feature (fricción Fase 2).
- Sin índice FTS en v0.1 (no hay búsqueda full-text en scope; buscar = LIKE).
- El request NO duplica `model`: lo hereda de su sesión.
- Timestamps TEXT RFC3339Nano UTC (legibles en dogfooding, ordenables);
  dinero REAL; tokens INTEGER; booleanos INTEGER 0/1.
- La nota de contexto (RF-5/RF-6) se persiste como `memories` con
  `type='fact', scope='session'`, distinguida por `source='shim'|'manual'`.

## Consecuencias

- Stats agregadas triviales (JOIN projects) y una sola cadena de
  migraciones. Costo aceptado: datos de proyectos mezclados en un archivo —
  irrelevante para monousuario local.
- La tabla `memories.invalidated_by` auto-referencia permite invalidación
  sin borrado (Fase 2).
- Gap detectado en apply (T-5): `projects.name` NO es UNIQUE, por lo que
  resolver un `project_name` a proyecto sin root_path (flow manual `remember`
  del endpoint 6) no tiene upsert directo por nombre. Resolución propuesta
  para T-17: el CLI pasa `root_path` (cwd) en `remember`, o se agrega
  UNIQUE(name) en una migración futura. Decisión diferida a daemon/CLI.
