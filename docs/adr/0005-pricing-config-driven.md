# ADR-0005 — Pricing config-driven (YAML versionado, schema final)

**Fecha:** 2026-08-05 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

Las tarifas de los providers cambian y varían por modelo/proveedor. Se
quiere agregar/actualizar un modelo sin rebuild (cero fricción en
dogfooding) y que el cálculo de costo (RF-2) quede desacoplado del
código (RNF-1). El addendum Q2 (2026-08-05) fijó las tarifas oficiales
de 10 modelos y el schema final; el gotcha de normalización Anthropic se
resuelve en los adapters de provider (`wallet/normalize.go`, T-9), NO en
este loader.

## Decisión

Tarifas en YAML versionado (`gopkg.in/yaml.v3` v3.0.1 — única dep nueva
de dominio; verificada en la fuente oficial vía Context7 antes de
integrar: timestamps fecha-only `YYYY-MM-DD` resueltos a `time.Time`,
`KnownFields(true)` para fail-fast). Schema:

- `version: 1` obligatoria; `currency: USD` canónico con override por
  modelo (`currency` opcional, validado `[A-Z]{3}`); `per_million_tokens`
  (ausente → true; false → error).
- Campos por MTok USD: `input_per_mtok`, `output_per_mtok`,
  `cache_read_per_mtok` (ausente → fallback a input, documentado),
  `cache_write_per_mtok` NULLABLE (**null = gratis/automático; 0 ES
  ILEGAL**), `cache_write_1h_per_mtok` opcional, `date_effective` +
  `date_expires` (intro pricing; fechas sin comillas; `date_expires`
  exclusiva), `estimate: bool` (default: todas las tarifas del default
  son oficiales), `source_url` (trazabilidad).
- **IDs únicos por ventana**: un mismo id puede repetirse SOLO si las
  ventanas de vigencia no se solapan (intro → tarifa regular); el Pricer
  elige la entrada vigente según reloj (inyectable en tests).
- Validación **fail-fast** (config inválida → daemon no arranca) +
  fail-soft por modelo (sin tarifa vigente → `cost_usd = NULL` +
  warning, R4).
- Default embebido con `go:embed pricing.default.yaml` (10 modelos
  oficiales del addendum Q2, `estimate: false`). El daemon usa
  `~/.memwallet/pricing.yaml` si existe, si no el default (paths ya los
  resuelve `internal/paths.PricingPath`, T-1).

## Consecuencias

- Agregar modelo = editar YAML, cero rebuild.
- claude-sonnet-5 (intro $2/$10) tiene `date_expires: 2026-08-31`; al
  expirar se cobra NULL (fail-soft) hasta editar el YAML (guía en
  comentario del archivo). La tarifa post-intro $3/$15 NO se inventa
  como estimación (`estimate` debe ser false).
- `cache_write_*` es metadata en v0.1: el Pricer cobra todo lo cacheado
  a `cache_read` (el `Usage{Input,Output,Cached}` del design no expresa
  el split write; simplificación documentada, revisitada si hay
  workloads write-heavy).
- Tarifas desactualizadas = riesgo de sub/sobrecobro: la fecha de
  verificación (2026-08-05) queda en `source_url` por modelo.
