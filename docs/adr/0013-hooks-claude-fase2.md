# ADR-0013 — Hooks Claude Code: contabilidad vía SessionEnd + transcript

**Fecha:** 2026-08-10 · **Estado:** aceptado · **Cambio:** claude-hooks-fase2

## Contexto

RF-14 (Fase 2): contabilizar las sesiones de Claude Code (CC). El esqueleto
de ADR-0010 dejó la interfaz tipada pero sin integración real. El problema
es la fuente de tokens: los hooks de CC NO exponen el usage/tokens del
modelo en sus payloads (a diferencia del shim de OpenCode, que lee la
respuesta de la API). La única fuente confiable de tokens es el
**transcript JSONL** que CC escribe por sesión
(`~/.claude/projects/<proyecto>/<session-uuid>.jsonl` + `subagents/agent-*.jsonl`),
con el usage de cada turno assistant. Las feature requests de CC para
exponer costos/tokens en los hooks están cerradas (verificado en docs
oficiales 2026-08-10), así que el transcript es la vía.

## Decisiones

### SessionEnd como evento único

Entre los hooks de CC, **SessionEnd** es el único que entrega
`transcript_path` con la ruta del transcript completo al terminar la sesión
(realineo: reemplaza al `SessionStop` del esqueleto ADR-0010). El sync
completo se dispara desde ese evento; SessionStart y PreCompact quedan como
no-op en v0.1. Timeout por hook de 60s (el default de CC, 1.5s, es
insuficiente para parsear y sincronizar un transcript).

### Transcript main + subagentes como fuente

Se parsea el transcript principal y los de subagentes
(`<session>/subagents/agent-*.jsonl`) con el parser puro de stdlib en
`internal/claude/transcript.go` (límite 200k líneas → error tipificado sin
crash; líneas malformadas → skip; `<synthetic>` y sin `message.usage` → no
generan turno; dedupe por requestId con fallback a message.id, global entre
archivos).

### Dedupe por sessionId: columna `external_id`

El re-sync (SessionEnd repetido) no debe duplicar. Se agrega
`sessions.external_id TEXT` nullable + índice UNIQUE parcial
(`idx_sessions_external_id ... WHERE external_id IS NOT NULL`): el lookup
`SessionByExternalID(sessionId)` decide el skip; el índice es el
guarda-races ante dos SessionEnd concurrentes. El shim de OpenCode no se
toca (la columna queda disponible para él en el futuro).

### Normalización con input total inclusive

Mismo criterio que el shim de OpenCode (ADR-0007 addendum): cada turno se
normaliza con el normalizador anthropic de `internal/wallet`
(`input = input + cache_read + cache_creation`, `cached =
cache_read + cache_creation`, `output = output`). Un input remanente
subfactura MUCHO (gotcha Q2); el transcript reporta el remanente no cacheado.

### Modelo de la sesión: el más frecuente no-synthetic

Los requests no guardan modelo (la sesión es la unidad de pricing): se elige
el modelo más frecuente no-synthetic del transcript, robusto a subagent
overrides. **Limitación documentada:** un mix de modelos precio los turnos
minoritarios a la tarifa del dominante (acotado y aceptable en v0.1).

### Sync directo a repos (sin HTTP loopback)

El syncer (`internal/claude/sync.go`) define interfaces chicas propias
(SessionRepo/RequestRepo/Pricer, lado consumidor) implementadas por los
repos del store; reusa los MISMO seams del daemon (`wallet.Pricer` +
normalizador anthropic). Sin serialización HTTP contra sí mismo. Los errores
de repo/pricing se loguean y se sigue (best-effort R4: el sync nunca rompe
la sesión de CC, el hook responde 204 igual).

### Migraciones 0002/0003 + runner con FK-off

La migración 0002 amplía el CHECK de `memories.source` para admitir
`'claude-code'` (habilita el futuro sin romper la restricción; Fase 2 no
genera memorias). SQLite exige table-rebuild para ampliar un CHECK, y la
tabla tiene FK self-ref (`invalidated_by`) → el runner nuevo detecta el
marker `-- requires_fk_off` y ejecuta en una conexión dedicada con
`PRAGMA foreign_keys=OFF` fuera de la tx (no-op dentro de transacciones) y
restaura FK=ON al final (GOTCHA pool: el DSN lo aplica al crear la conexión,
no al reutilizarla). La 0003 agrega `external_id` (aditiva).

### Instalador con merge + backup

`memwallet hooks install` hace merge JSON en `~/.claude/settings.json`
(`MEMWALLET_CLAUDE_SETTINGS` override para tests) preservando los hooks
existentes (`rtfm`, `session-stop`, etc.), agrega `SessionEnd` +
`allowedHttpHookUrls` + timeout 60, y crea un backup `.bak` del estado
pre-instalación solo si el settings aún no contiene nuestro URL (la
instalación idempotente no pisa el backup original). `hooks uninstall`
restaura el `.bak` (rollback) o remueve solo nuestro hook (best-effort).

### Tarifas opus-4-8 y sonnet-4-6 verificadas

`claude-opus-4-8` ($5/$25/$0.50/$6.25-write5m/$10-write1h) y
`claude-sonnet-4-6` ($3/$15/$0.30/$3.75/$6.00), `provider: anthropic`,
sin `date_expires` (no son intro), tarifas oficiales verificadas 2026-08-10
en `pricing.default.yaml`.

## Consecuencias

- La contabilidad de CC está completa para v0.1: SessionEnd → transcript →
  normalización → sync directo a repos → sesión `agent="claude-code"`.
- El sync es best-effort y asíncrono respecto a CC: un fallo jamás rompe la
  sesión (204 siempre; único no-204: JSON inválido → 400).
- Off por defecto: sin `--hooks-claude` / `MEMWALLET_HOOKS_CLAUDE=1` las
  rutas no existen; sin `hooks install` CC no hace POST a nada.
- El mix de modelos queda a tarifa del modelo dominante (limitación
  documentada; columna `model` en requests = trabajo futuro si se vuelve
  común).
- `isCompactSummary` post-compactación se cuenta como turno normal: vigilar
  en dogfooding si infla los totales (abierto).
