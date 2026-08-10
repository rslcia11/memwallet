# ADR-0010 — Hooks Claude Code: esqueleto tipado, off por defecto

**Fecha:** 2026-08-09 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

RF-14: contabilizar también las sesiones de Claude Code (CC). CC no tiene
plugin SDK como OpenCode: su mecanismo de extensión son los hooks
(`SessionStart`, `SessionStop`, `PreCompact`, etc.) que llaman a comandos
locales. Los payloads son JSON con forma específica de CC. El riesgo de
integrar hooks "en serio" (parsear todos los payloads, manejar todos los
campos, probar contra el CC real) es alto y el founder usa OpenCode como
primera vía (dogfooding). La pregunta es qué construir ahora y qué después.

## Decisión

En v0.1 se construye el **esqueleto** de los hooks: `internal/hooks` con los
payloads oficiales tipados (SessionStart/SessionStop/PreCompact), la
interfaz `ClaudeHook` y handlers HTTP que SIEMPRE responden 204 — R4: un
hook que falla rompe la sesión de CC, así que el daemon nunca falla ante un
payload desconocido o malformado (único no-204: JSON inválido → 400
bad_request con el envelope de error espejo del contrato, ADR-0011).

Registro SOLO con `--hooks-claude` / `MEMWALLET_HOOKS_CLAUDE=1` (off por
defecto): no hay superficie de hooks activa en v0.1 hasta que el founder
decida usar CC. La implementación real (traducir payloads de CC a requests
`/v1` del daemon, p.ej. SessionStop con cost → POST requests) es Fase 2:
cuando el founder experimente con CC, la interfaz ya está tipada y los
payloads ya se decodifican.

El handler es TOLERANTE con campos extra (forward-compat: CC puede agregar
campos a los payloads sin romper el daemon — misma política que el server
del contrato, RNF-4).

## Consecuencias

- v0.1 sin hooks activos: si el founder usa CC antes de Fase 2, las sesiones
  no se contabilizan (documentado; el shim de OpenCode es la vía v0.1).
- Los tests cubren el contrato de hooks (204 siempre, tolerancia, 400 solo
  para JSON inválido) sin depender del CC real.
- El esqueleto es la base tipada para Fase 2: no se re-descubre el schema
  de payloads cuando llegue la integración completa.

## Revisado por verify W-1

**Fecha:** 2026-08-10 · **Hallazgo:** W-1 del verify de sprint-1-wallet

El verify detectó que esta decisión prometía el registro condicional de las
rutas (`--hooks-claude` / `MEMWALLET_HOOKS_CLAUDE=1`) pero el flag no existía
en `cmd/memwallet` (grep = 0 referencias). Resuelto en `cmd/memwallet/cli.go`:

- `memwallet daemon --hooks-claude` y/o `MEMWALLET_HOOKS_CLAUDE=1` activan el
  registro de `POST /v1/hooks/claude/{session-start,session-stop,pre-compact}`
  vía el seam estructural `Server.Register` (ADR-0008) — el contrato /v1 no
  se toca.
- Off por defecto (sin flag/env): las rutas NO existen, el ServeMux responde
  404 (cero superficie de hooks en v0.1, como decide este ADR).
- Tests: `TestHooksClaudeRegistro` (tabla: off→404 ×3 rutas; on→204 ×3,
  204 tolerancia campos extra, 400 JSON inválido), `TestHooksClaudeEnabledEnv`
  (resolución flag/env, solo `=1` activa), `TestRunDaemonFlagInvalido`.

La decisión del ADR se mantiene sin cambios; esta sección solo documenta el
cierre de la brecha implementación→decisión.
