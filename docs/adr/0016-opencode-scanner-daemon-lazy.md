# ADR-0016 — Scanner de opencode.db reemplaza la dependencia del daemon para captura; el daemon deja de ser un requisito de disponibilidad

**Fecha:** 2026-08-13 · **Estado:** aceptado (parcial — ver "Pendiente") · **Cambio:** opencode-scanner

## Contexto

El founder pidió que la captura de memwallet "esté siempre activa" sin arrancar nada a mano, al estilo de cómo se instalan servidores MCP (`engram`, `context7`: se configuran una vez y quedan disponibles), y remarcó que el proyecto es agnóstico de editor/modelo, no atado solo a Claude Code/OpenCode (ver DOCUMENTO_MAESTRO.md §5 principio 3).

Verificado en vivo durante la sesión de diseño: `claude mcp list` reportó
`SessionEnd hook [http://127.0.0.1:4141/...] failed: connect ECONNREFUSED` — el
hook de Claude Code (`type: "http"`, `settings.json`) y el shim de OpenCode
(`fetch()` en `shim.mjs`) dependen de que el daemon loopback (ADR-0001) esté
corriendo en el instante exacto del evento. El daemon hoy se arranca a mano
(`go run ./cmd/memwallet daemon`), así que cualquier evento que ocurra sin el
daemon vivo se pierde.

Investigación de estado del arte (research previo a esta ADR, ver engram
`memwallet/architecture/roadmap-agnostic-proxy`):

- **ccusage** (github.com/ryoppippi/ccusage): cero daemon, cero hooks — parsea
  los transcripts JSONL de Claude Code on-demand. El `internal/claude/scanner.go`
  de memwallet ya sigue este patrón como red de seguridad del hook.
- **OpenCode ya persiste localmente** en `~/.local/share/opencode/opencode.db`
  (SQLite propio, Drizzle ORM) — verificado directo en la máquina del founder:
  la tabla `message.data` (JSON) trae `tokens.input/output/reasoning/cache.
  {read,write}` YA desagregados, exactamente la semántica que
  `internal/wallet.Usage` necesita, sin las heurísticas frágiles que el shim
  viene reconstruyendo (bug #17566 de reasoning doble-contado, ADR-0007; fix
  de cache write, ADR-0015).
- Patrones de "daemon perezoso" (Bazel, Gradle, Watchman): healthcheck →
  spawn detached + lockfile si no responde → auto-apagado por inactividad.
  Válidos para comandos INTERACTIVOS (`stats`, `remember`, `context preview`),
  no para capturar eventos de un proceso externo (OpenCode) que no tiene por
  qué saber si el daemon está vivo.
- Windows Service real (Tailscale, Docker Desktop): exige instalador con
  privilegios elevados. Descartado para una herramienta personal local-first
  (demasiado pesado, ADR-0001 ya fijó "sin auth, monousuario local").

## Decisión

1. **Se agrega un scanner de `opencode.db`** (`internal/opencode/scanner.go` +
   `sync.go`), mismo patrón que `internal/claude` (dedupe por `external_id`,
   umbral de actividad 24h default, `--force`/`--dry-run`/`--project`/`--since`,
   probe barato antes de parsear). Lee `session`+`message` de la DB de OpenCode
   en modo **solo lectura** (`mode=ro`, memwallet NUNCA escribe ahí) y
   construye `wallet.Usage` DIRECTO desde los campos ya desagregados de cada
   mensaje `assistant`, reusando `wallet.NormalizerFor("anthropic")` (la forma
   de los datos de opencode.db es estructuralmente la misma que la semántica
   Anthropic: remanente + cache read + cache write por separado).
2. **El daemon deja de ser un requisito de disponibilidad para la captura.**
   El hook HTTP de Claude Code y el push en vivo del shim de OpenCode quedan
   como best-effort (ya lo eran de facto); la fuente de verdad pasa a ser el
   scanner, corrible a mano (`memwallet sync opencode`) o por ticker
   (`--scan-opencode`, mismo mecanismo que `--scan-claude`, OFF por defecto
   por ahora — ver Pendiente).
3. **El daemon SIGUE siendo necesario** para todo lo interactivo (`stats`,
   `remember`, `context preview`, y el propio comando `sync` — ADR-0011: el
   CLI nunca toca SQL directo, solo habla con el daemon vía HTTP). Esto no
   cambia con esta ADR.
4. Nueva ruta de datos: `paths.OpencodeDBPath()` resuelve
   `~/.local/share/opencode/opencode.db` en Windows y Unix/WSL por igual
   (confirmado empíricamente — OpenCode usa esa ruta XDG-style incluso en
   Windows nativo), con override `MEMWALLET_OPENCODE_DB` (mismo patrón que
   `MEMWALLET_CLAUDE_PROJECTS`, ADR-0012).

## Consecuencias

- Ningún evento de OpenCode se pierde por daemon caído: el scanner puede
  correr en cualquier momento posterior y sincronizar lo pendiente.
- Se elimina la necesidad de reconstruir `input_tokens`/reasoning con
  heurísticas en el shim para lo que pase por el scanner — los campos ya
  vienen limpios de opencode.db.
- El esquema de memwallet NO persiste `cache_write_tokens` como columna cruda
  (gap ya documentado, hoy solo se refleja en `cost_usd`) — fuera de alcance
  de esta ADR.

## Pendiente (fuera de alcance de este cambio, explícitamente NO resuelto hoy)

- **Cutover del shim**: mientras el shim de OpenCode siga posteando en vivo
  Y el scanner también sincronice la misma sesión, hay riesgo de doble conteo
  (el shim crea sesiones con `external_id` NULL; el scanner las crea con
  `external_id = <id de sesión de opencode>` — no se dedupean entre sí). Antes
  de apagar el push del shim hace falta correr el scanner en `--dry-run`
  contra sesiones reales y comparar contra el dashboard del provider, mismo
  criterio que se usó para validar el scanner de Claude Code (AC-2). Hacerlo
  en el mismo commit que el código nuevo, sin verificación empírica previa,
  sería exactamente el tipo de atajo que este proyecto existe para evitar.
- **Lazy-daemon con auto-spawn** (Watchman/Bazel-style) para que los comandos
  interactivos tampoco requieran arranque manual: no implementado en esta
  ADR — requiere lockfile con `LockFileEx` en Windows, healthcheck, spawn
  detached y apagado por inactividad. Documentado como próximo paso.
- **Proxy universal (Modo A)**: sigue en el roadmap sin bajarse (decisión
  previa, engram `memwallet/architecture/roadmap-agnostic-proxy`), es la
  única arquitectura que cumple "cualquier modelo o editor" sin escribir un
  conector bespoke por cada uno.
