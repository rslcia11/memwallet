# ADR-0011 — CLI = consumidor HTTP del contrato /v1 (sin SQL directo)

**Fecha:** 2026-08-09 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

RF-11 (stats) y RF-12 (remember) piden comandos de CLI, y el daemon ya
expone el contrato HTTP `/v1` (RF-7/RF-8). La tentación de la mayoría de los
CLIs de herramientas locales-first es abrir la SQLite directamente para
"mayor velocidad" o "menos código". Pero el contrato `/v1` es la ÚNICA API
pública del sistema: el shim la consume (ADR-0007), los hooks la consumirán
(ADR-0010) y el proxy Fase 2 la consumirá (ADR-0009). Si el CLI abre la DB
con otra semántica (p.ej. redacción directa, queries que no pasan por el
Service), aparecen DOS versiones de la verdad y la redacción de secretos
(ADR-0006) se puede esquivar por un camino alternativo.

## Decisión

El CLI (`cmd/memwallet`, T-22) es un CONSUMIDOR MÁS del contrato `/v1`:
SOLO habla con el daemon vía `daemon.Client` (tipado, RNF-4, con
`DefaultURL()` y el envelope de error materializado como `APIError`).
Nunca SQL directo, nunca `internal/store`, nunca redacción local. La
composición root (store + memory.Service + wallet + redactor) vive en
`runDaemon` — el CLI ni siquiera la importa en los subcomandos de consulta.

Implicancias de diseño:

- Los DTOs del contrato viven en `internal/daemon/api.go` (una sola fuente
  de verdad, comentada en el archivo): el server los decodifica y el Client
  los codifica/decodifica. El CLI usa los mismos tipos — sin duplicación.
- `daemon.Client` es estricto al decodificar responses
  (DisallowUnknownFields): si el daemon agrega un campo al wire, el CLI
  falla A PROPÓSITO (RNF-4 — los cambios de contrato son deliberados).
- El CLI resuelve las rutas de datos (`~/.memwallet`) con `internal/paths`
  (ADR-0012) SOLO para lo que es local por naturaleza: la DB del daemon y
  el pricing al arrancarlo (`daemon` subcomando).
- Los endpoints que el CLI usa y el contrato no tenía se agregan como
  endpoints del contrato (p.ej. `GET /v1/projects/{id}` para
  `context preview --project <id>`, adición Batch 5) — el contrato crece
  con necesidades reales de sus consumidores, nunca se bifurca.

## Consecuencias

- Un solo camino de datos: toda escritura pasa por el dominio (redacción
  en el punto único, ADR-0006; pricing, ADR-0005) y todo error tiene la
  forma del contrato (envelope `{"error":{code,message}}`).
- Costo: `stats`/`remember` requieren el daemon corriendo (no funcionan
  contra DB fría). Aceptado en v0.1 (local-first, daemon de un proceso);
  si el founder quiere stats sin daemon, se agrega un endpoint, no SQL.
- `daemon.Client` y `contract_test` garantizan que el CLI nunca se
  desincroniza del wire format (RNF-4).
