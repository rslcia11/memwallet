# ADR-0015 — Cache writes facturados a tarifa de write (split CacheWrite)

**Fecha:** 2026-08-11 · **Estado:** aceptado · **Cambio:** hotfix dogfooding (Fase 2)

## Contexto

El ADR-0005 (líneas 50-53) documentó una simplificación: `cache_write_*`
era metadata en v0.1 y el Pricer cobraba TODO el bucket de caché a
`cache_read_per_mtok`, con la nota "revisitada si hay workloads
write-heavy".

El dogfooding de Fase 2 encontró que esa simplificación es un BUG de
subfacturación en el path de Claude Code:

- `anthropicNormalizer.Normalize` (normalize.go) metía
  `CacheCreationInputTokens` (escrituras de caché) DENTRO del bucket
  `Cached`, y `DefaultPricer.price` cobraba todo el bucket a
  `CacheReadRate()` (tarifa de read, ~0.1x del input).
- Para Anthropic, las escrituras cuestan **1.25x (TTL 5m) / 2x (TTL 1h)**
  del input → subfacturación de ~10-30x en esos tokens.
- Es el MISMO bug que tuvo ccusage (#899, corregido upstream) — detectado
  por la research de estado del arte (delegación partial-gold-bee, 11/08).
- Los campos `cache_write_per_mtok` / `cache_write_1h_per_mtok` YA existían
  en el schema (ADR-0005) y en `~/.memwallet/pricing.yaml` del founder
  (claude-sonnet-5: write 6.25/10.00; claude-opus-4-8: 1.25/2.00), pero el
  pipeline de pricing no los usaba.
- kimi-k3/Moonshot NO se ve afectado: `cache_write_per_mtok: null` (gratis)
  y el protocolo OpenAI-compatible no expone escrituras separadas. La
  verificación de AC-1 día 1 (46/46 requests correlacionados, fórmula del
  dashboard reproducida al centavo) sigue intacta.

## Decisión

1. **`Usage`** gana un campo `CacheWrite int` separado de `Cached`
   (escrituras ≠ lecturas; buckets independientes).
2. **`anthropicNormalizer`**: `Cached` = solo `CacheReadInputTokens`;
   `CacheWrite` = `CacheCreationInputTokens`; `Input` sigue siendo el total
   inclusive (remanente + reads + writes, contrato `/v1`).
3. **`openaiNormalizer`**: `CacheWrite: 0` (OpenAI-compatible no tiene
   tarifa ni uso de cache write separado).
4. **`Model.CacheWriteRate()`**: `cache_write_per_mtok` si está
   configurado; `null` → 0 (gratis/automático — semántica ya documentada
   en ADR-0005; NO hay fallback a input, a diferencia de `CacheReadRate`).
5. **`DefaultPricer.price`**: la aritmética es
   `uncached×input + cached×cacheRead + cacheWrite×cacheWrite + output×output`
   con `uncached = Input − Cached − CacheWrite` (clamp a 0 ante datos
   inconsistentes `cached + writes > input`). Sin doble cuenta: el total
   inclusive ya incluye los writes dentro de `Input`.
6. **Breakdown 5m/1h**: el parser de transcript de Claude Code
   (`internal/claude/transcript.go:154`) expone
   `CacheCreationInputTokens` como int único sin breakdown → en v0.1 todo
   el bucket se cobra a `CacheWriteRate()` (write-5m, el default de
   Anthropic). Cuando el parser exponga
   `ephemeral_5m_input_tokens`/`ephemeral_1h_input_tokens` (campos ya
   definidos en el SDK de Anthropic), se reparte entre `CacheWriteRate()` y
   `CacheWrite1hPerMtok`.

## Consecuencias

- El path Claude Code (syncer + normalizer + pricer) ahora factura las
  escrituras a tarifa de write. El backfill histórico de julio ($5.3k)
  puede estar materialmente subreportado — cuantificar y decidir backfill
  por separado (no se tocan datos históricos en este ADR).
- kimi-k3 y cualquier modelo con `cache_write_per_mtok: null` no cambian
  su costo (regresión = 0, cubierto por tests).
- `CacheHit` sigue significando "hubo lecturas de caché" (`Cached > 0`);
  las escrituras solas no marcan cache hit.
- La defensa `uncached < 0 → 0` es silenciosa; si se observan datos
  inconsistentes repetidos en producción, considerar loggear el descarte
  para auditar la alineación shim/daemon.

## Referencias

- ADR-0005 (schema pricing, simplificación revisada) · ADR-0007 (shim)
- Research SOTA 11/08: ccusage #899 (mismo bug, corregido upstream);
  semántica oficial Anthropic (SDK typescript vía Context7:
  `cache_creation_input_tokens` con breakdown `ephemeral_5m`/`ephemeral_1h`);
  docs Kimi/Moonshot (pricing flat, sin tarifa de cache write).
