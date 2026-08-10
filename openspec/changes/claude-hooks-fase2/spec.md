# Spec: claude-hooks-fase2

Contabilidad de costos/tokens de sesiones de Claude Code (RF-14, Fase 2):
el daemon captura la sesión vía el hook `SessionEnd`, parsea el transcript
JSONL (main + subagentes), normaliza con el normalizador anthropic de
`internal/wallet` y sincroniza contra el contrato `/v1`. Misma fidelidad que
el shim de opencode (ADR-0007): un request por turno assistant, input total
inclusive, best-effort R4 (el sync NUNCA rompe la sesión de CC).

## ADDED Requirements

### Requirement: REQ-14.1 Parser de transcripts CC

El parser DEBE leer el transcript principal y los de subagentes
(`~/.claude/projects/<proyecto>/<session-uuid>.jsonl` y
`<session-uuid>/subagents/agent-*.jsonl`) y acumular el usage por turno
assistant. DEBE filtrar solo líneas `type=="assistant"` con `message.usage`
presente y DEBE descartar `model=="<synthetic>"`. DEBE deduplicar por
`message.id`/`requestId` (main y subagentes tienen requestIds disjuntos;
ambos se parsean y se suman). DEBE abortar con error tipificado
`ErrTranscriptTooLarge` (sin crash) si un archivo supera las 200.000 líneas,
y DEBE degradar sin crash las líneas malformadas (skip + log).

#### Scenario: Turnos assistant acumulados con cache

- GIVEN un transcript con N líneas assistant con `message.usage`
- WHEN el parser procesa el archivo
- THEN se acumulan exactamente N turnos; las líneas sin usage no generan turno

#### Scenario: Línea malformada no rompe el parse

- GIVEN un transcript con una línea no-JSON en el medio
- WHEN el parser procesa el archivo
- THEN saltea la línea corrupta, loguea y completa el parse de las válidas

#### Scenario: `<synthetic>` descartado

- GIVEN una línea assistant con `message.model == "<synthetic>"` y usage
- WHEN el parser procesa el archivo
- THEN esa línea no genera turno (no se contabiliza)

#### Scenario: requestIds duplicados deduplicados

- GIVEN un transcript con dos líneas que comparten el mismo `requestId`
- WHEN el parser procesa el archivo
- THEN solo se genera un turno (dedupe por requestId/message.id)

#### Scenario: Transcript gigante → error tipificado sin crash

- GIVEN un archivo de más de 200.000 líneas
- WHEN el parser procesa el archivo
- THEN aborta con `ErrTranscriptTooLarge` (sin panic)
- AND el hook responde 204 (best-effort, la sesión CC no se rompe)

### Requirement: REQ-14.2 Normalización al contrato del daemon

El sync DEBE normalizar cada turno con el normalizador anthropic de
`internal/wallet/normalize.go`: `input_tokens` = total inclusive
(`input + cache_creation + cache_read`), `cached_tokens` =
(`cache_read + cache_creation`), `output_tokens` = `output`. Un input
remanente subfactura (bug del shim corregido en ADR-0007 addendum): el
parser DEBE aplicar el mismo criterio que el shim de opencode.

#### Scenario: cache_read + cache_creation sumados a input

- GIVEN un turno con input=100, cache_read=40, cache_creation=10, output=20
- WHEN se normaliza con el normalizador anthropic
- THEN input_tokens=150, cached_tokens=50, output_tokens=20

### Requirement: REQ-14.3 Sync de sesión al daemon

El sync DEBE crear una sesión daemon con `agent="claude-code"` (modelo del
transcript) y DEBE registrar UN request por turno assistant (D1, igual que
el shim). DEBE cerrar la sesión al final del transcript. DEBE ser idempotente:
el dedupe se hace por `sessionId` del transcript — si el mismo transcript se
sincroniza de nuevo (SessionEnd repetido), NO debe duplicar sesión ni requests.

#### Scenario: Sesión CC real → requests por turno correctos

- GIVEN un SessionEnd con `transcript_path` de una sesión con T turnos assistant
- WHEN el sync parsea y sincroniza
- THEN se crea 1 sesión `agent="claude-code"` con T requests de tokens normalizados
- AND la sesión queda cerrada al final del transcript

#### Scenario: Subagentes sumados al total

- GIVEN un transcript principal + transcripts de subagentes (requestIds disjuntos)
- WHEN el sync procesa main + subagentes
- THEN los requests de main y subagentes se suman en la misma sesión

#### Scenario: Re-sync idempotente por sessionId

- GIVEN un transcript ya sincronizado (mismo `sessionId`)
- WHEN SessionEnd se dispara de nuevo y re-sincroniza
- THEN no se crean sesión ni requests duplicados (dedupe por sessionId)

### Requirement: REQ-14.4 Hook HTTP SessionEnd

El daemon DEBE exponer `POST /v1/hooks/claude/session-end` con el payload
real de CC `{session_id, transcript_path, cwd, hook_event_name, reason}`
(realineo: reemplaza a SessionStop del esqueleto ADR-0010). El handler DEBE
responder SIEMPRE 204 (best-effort R4): un error de parse/sync/db NUNCA rompe
la sesión de CC. El instalador DEBE configurar timeout por hook de 60s
(default de CC: 1.5s).

#### Scenario: SessionEnd válido → 204 y sync completo

- GIVEN un POST a session-end con payload real y `transcript_path` existente
- WHEN el hook dispara el sync
- THEN responde 204 (body vacío) y el sync corre completo dentro del timeout

#### Scenario: Sync falla → la sesión CC no se rompe

- GIVEN un POST a session-end con `transcript_path` inexistente o DB caída
- WHEN el hook intenta sincronizar y falla
- THEN responde 204 igual y loguea el error (best-effort R4)

### Requirement: REQ-14.5 Instalador `memwallet hooks install/uninstall`

`memwallet hooks install` DEBE hacer merge JSON en `~/.claude/settings.json`
preservando los hooks existentes (`rtfm`, `session-stop`, etc.) y agregando
`SessionEnd` + `allowedHttpHookUrls` + timeout por hook de 60s (D2). DEBE
crear un backup antes de escribir. `memwallet hooks uninstall` DEBE remover
solo el hook de memwallet y restaurar el backup previo (rollback).

#### Scenario: Merge preserva hooks existentes

- GIVEN un settings.json con hooks `rtfm` y `session-stop`
- WHEN `memwallet hooks install` escribe el merge
- THEN los hooks existentes se preservan y quedan `SessionEnd` + allowedHttpHookUrls

#### Scenario: Uninstall restaura el backup

- GIVEN un settings.json instalado por `hooks install` (backup `.bak` existente)
- WHEN `memwallet hooks uninstall` corre
- THEN se restaura el settings.json previo (sin hooks de memwallet)

### Requirement: REQ-14.6 Migración del CHECK de memories.source

La migración `internal/store/migrations/0002_*.sql` DEBE ampliar el CHECK de
`memories.source` para admitir `'claude-code'` además de `'shim'`/`'manual'`.
Es aditiva (no altera filas existentes) y habilita el futuro sin romper la
restricción (en Fase 2 el sync no genera memorias).

#### Scenario: source 'claude-code' aceptado

- GIVEN la DB migrada a 0002
- WHEN se intenta insertar una memoria con `source='claude-code'`
- THEN el INSERT tiene éxito (CHECK ampliado)

### Requirement: REQ-14.7 Pricing claude-opus-4-8 / claude-sonnet-4-6

El `pricing.default.yaml` DEBE incluir `claude-opus-4-8` ($5/$25/$0.50/
$6.25-write5m/$10-write1h) y `claude-sonnet-4-6` ($3/$15/$0.30/$3.75/$6.00),
tarifas oficiales verificadas 2026-08-10. Sin `date_expires` (no son intro).

#### Scenario: Modelo sin precio → cost_usd NULL (fail-soft)

- GIVEN una sesión CC con un modelo sin tarifa en el pricing
- WHEN el sync registra el request
- THEN el request se registra igual y `cost_usd` queda NULL (fail-soft R4)

### Requirement: REQ-14.8 ADR-0013

El cambio DEBE documentar en `docs/adr/0013-hooks-claude-fase2.md`: transcript
como única fuente de tokens, `SessionEnd` como evento único, dedupe por
sessionId, normalización con input total inclusive y las tarifas verificadas.

#### Scenario: ADR redactado

- GIVEN el cambio completado
- WHEN se audita la documentación
- THEN ADR-0013 existe y registra las decisiones de esta fase
