# ADR-0008 — Seams de extensión (Open/Closed) sin frameworks

**Fecha:** 2026-08-09 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

RNF-2: el design §4 exige "extension points" — el sistema debe crecer sin
modificar lo que ya funciona (principio Open/Closed). El riesgo es el patrón
típico de v1: agregar un endpoint toca el router entero, agregar un pricing
toca el cálculo, etc. Sin una estrategia explícita, cada extensión nueva
rompe o re-testea todo el contrato.

## Decisión

Tres seams estructurales, todos sin frameworks (stdlib + DI explícita,
AGENTS.md):

1. **Seam #1 — Pricing** (`internal/wallet.Pricer`): interfaz chica
   `Price(modelID, Usage) (Cost, error)`. La composición root inyecta
   `wallet.NewPricer(pricing)` (config-driven, ADR-0005); un pricing
   remoto o el proxy v2 implementan la misma interfaz sin tocar el daemon.
   Conectado al normalizador por proveedor: `Pricer.PriceProvider`
   (adapters Anthropic/OpenAI, gotcha Q2).

2. **Seam #2 — Redactor** (`internal/memory.Redactor`): interfaz chica
   `Redact(string) (Redaction, error)` inyectada en `memory.Service` como
   `RedactorFunc(redact.Redact)` (func-adapter). El daemon NO importa
   redact: consume el Service ya compuesto. Un redactor ML futuro reemplaza
   la impl sin tocar dominio ni store (ADR-0006).

3. **Seam estructural — Router** (`http.ServeMux` Go 1.22+ con patterns
   de método): agregar un endpoint = `Server.Register(pattern, handler)`,
   NUNCA tocar handlers existentes. El `contract_test` congelado (RNF-4)
   lo prueba: registra `GET /v1/ext-test` y re-ejecuta el contrato completo
   sin modificar el test (evolución tolerante server / consumidor estricto).

Las interfaces de store también son chicas y consumer-side (AGENTS.md):
`daemon.SessionRepo/RequestRepo/ProjectRepo/StatsRepo/Store` y las propias
de `memory` — definidas en el lado del consumidor, implementadas por los
repos concretos de `internal/store` (el daemon y memory NUNCA tocan SQL,
ADR-0011). Desvío documentado: memory define las suyas en `memory` (no en
daemon) porque importar daemon sería un ciclo.

## Consecuencias

- Extensiones típicas v1 (nuevo modelo de pricing, nuevo evento del shim,
  nuevo endpoint para el CLI) son aditivas: no re-testean el contrato.
- El precio de los seams es la composición explícita en un solo lugar
  (`cmd/memwallet/runDaemon` y los helpers de test replican el mismo wiring)
  — sin singletons, sin service locator.
- contract_test como "canario": si un cambio futuro modifica el wire format
  sin intención, falla a propósito (RNF-4).
