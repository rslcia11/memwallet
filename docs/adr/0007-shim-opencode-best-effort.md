# ADR-0007 — Shim OpenCode best-effort (JS embebido, no SDK Go)

**Fecha:** 2026-08-09 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

RF-9/RF-10: contabilizar el costo de tokens de las sesiones de OpenCode
desde el inicio (dogfooding primero). El plugin SDK de OpenCode se puede
escribir en JS o TypeScript; el repositorio de opencode NO expone un SDK Go
oficial, y compilar un binario Go como sidecar del agente es infraestructura
extra que v0.1 no justifica (Fase 2 experimenta con el daemon real). La
pregunta es cómo acoplar el plugin al contrato `/v1` del daemon sin romper
la sesión del agente si el daemon está caído (R4).

## Decisión

El shim es un archivo JS autocontenido (`internal/opencode/shim/shim.mjs`),
**embebido en el binario** con `go:embed` (`internal/opencode/shim.go`): el
binario es la única fuente de verdad, instalar = copiar el texto al
directorio de plugins de opencode (T-21, `memwallet connect opencode`), nunca
un archivo suelto. Best-effort estricto (R4/RNF-6, ES-8):

- Cada request al daemon es `fetch` con `AbortSignal.timeout(500)` y
  `keepalive:true`, fire-and-forget, con `.catch` → log local
  (`~/.memwallet/shim.log`, env `MEMWALLET_LOG`). El shim NUNCA lanza hacia
  opencode: si el daemon está caído, la sesión del agente sigue.
- Kill switch: `MEMWALLET_DISABLED=1` apaga el plugin sin desinstalarlo.
- Base URL: `MEMWALLET_URL` (default `http://127.0.0.1:4141`, ADR-0001).
- Sin cola en v0.1 (retry-off): si un POST falla, se descarta y se loguea.
- Ciclo de vida (design §7 + addendum Q1): inyección de contexto por
  `client.session.prompt({body:{noReply:true, parts:[{type:"text",text}]}})`
  (NO instructions/compacting — mecanismo verificado en las docs oficiales
  del SDK), status en una línea vía `tui.showToast` (Q3, NUNCA stdout),
  registro LAZY de la sesión daemon en el primer mensaje con modelID,
  deltas de tokens POR MENSAJE (key `${sessionID}/${messageID}`),
  cierre por compacting/idle (grace 10 min)/deleted.
- Instalación en `~/.config/opencode/plugins/` (xdg-basedir; ruta verificada
  en apply contra las docs y el código fuente de opencode;
  `MEMWALLET_OPENCODE_PLUGINS` permite override). El archivo se instala con
  extensión `.js` (`memwallet-shim.js`): la doc oficial dice "Place
  JavaScript or TypeScript files in the plugin directory" y Bun los trata
  como ESM.

**Descubrimiento de apply (semántica de tokens, gotcha Q2):** opencode
NORMALIZA el usage por provider (`llm/src/protocols/anthropic-messages.ts`:
"we sum them to derive the inclusive inputTokens"). Por eso
`message.tokens.input` YA es el total inclusive (uncached + cache read +
cache write para Anthropic). El shim NO suma cache a input:

- `input_tokens` = Δ `tokens.input` (total, ya normalizado)
- `cached_tokens` = Δ `tokens.cache.read` (subconjunto, facturado a
  cache_read_rate por el wallet)
- `output_tokens` = Δ (`tokens.output` + `tokens.reasoning`) — Anthropic
  factura reasoning como output y opencode no lo desglosa
- `tokens.cache.write` NO se contabiliza en v0.1 (design §5)

## Consecuencias

- El shim y el daemon no comparten código: el contrato `/v1` es el único
  acoplamiento (ADR-0011). Los tests estructurales de `internal/opencode`
  detectan deriva (envs/rutas/contrato espejo en `shim.go`).
- `memwallet context preview` del CLI renderiza el MISMO texto que inyecta
  el shim (`renderContextEnvelope` es espejo de `renderEnvelope`) — Q3.
- La contabilidad depende del shim corriendo: si el plugin no se instala o
  el daemon está caído, no hay datos (aceptado en v0.1; el retry/cola es
  candidato a Fase 2 con el proxy).
- Un cambio de eventos del SDK puede romper el shim sin error visible: la
  verificación e2e es parte del dogfooding (Fase 2).

## Addendum 2026-08-10 — opencode ≥ AI SDK v6: input = remanente no cacheado

**CORRIGE la sección "Descubrimiento de apply" de este ADR** (la semántica
de tokens asumida ahí resultó FALSA en la versión instalada).

### Contexto

Dogfooding del 10/08: `cached_tokens > input_tokens` en 72 de 77 requests de
la sesión real (ej: input=8517, cached=99072). Causa raíz: opencode ≥ AI SDK
v6 (instalada: 1.2.27) ya NO normaliza `message.tokens.input` a total
inclusive — lo reporta como **remanente no cacheado** (`inputTokens −
cacheRead − cacheWrite`). El shim reenviaba ese remanente como
`input_tokens`, violando el contrato del daemon (api.go: "input = total de
entrada (uncached + cached)"). El pricer, con cached>input, clampéa
`cached := input` y cobra todo el input a tarifa cache → 2-20x por debajo
con un modelo tarifado.

### Decisión (3 capas, defensa en profundidad)

1. **Shim (raíz):** `reportTokens` reconstruye el total inclusive antes de
   POSTear: `input_tokens = Δ tokens.input + Δ tokens.cache.read`
   (remanente + cache read; cache write NO se contabiliza en v0.1).
2. **Daemon (defensa en el punto de entrada):** en `handleAddRequest`, si
   `cached_tokens > input_tokens` → `input_tokens += cached_tokens` antes de
   pricear/persistir. `cached>input` solo ocurre cuando input no es
   inclusive (casos: normal input>cached sin cambio; cached=0 sin cambio;
   edge cached==input sin cambio — no remanente detectable).
3. **Backfill 10/08:** `UPDATE requests SET input_tokens = input_tokens +
   cached_tokens WHERE cached_tokens > input_tokens;` (solo los invertidos;
   los no invertidos ya están correctos o no son detectables — no se tocan).

### Riesgo vigente

Si una versión futura de opencode vuelve a reportar `input` inclusive, la
suma del shim duplicaría cache read. Mitigación: el chequeo de la defensa
del daemon (`cached>input`) es el MISMO detector en ambos casos, y esta
sección debe reverificarse en cada upgrade de opencode. Además, el fix del
shim solo toma efecto al reiniciar opencode; hasta entonces los requests del
shim viejo siguen llegando invertidos (el backfill es idempotente y puede
re-ejecutarse). La defensa del daemon se activa cuando el daemon se
reconstruya y reinicie.
