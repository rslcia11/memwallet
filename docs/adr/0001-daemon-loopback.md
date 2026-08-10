# ADR-0001 — Daemon HTTP en loopback 127.0.0.1:4141 sin auth

**Fecha:** 2026-08-08 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

RNF-7: el daemon v0.1 expone una API HTTP `/v1` para shim (OpenCode) y
hooks (Claude Code). RF-7 define la comunicación local entre el agente y
el daemon. Local-first (sin telemetría, sin cloud): el daemon vive en la
máquina del founder. La pregunta es dónde y cómo bindear: si el daemon
bindeara a una interfaz externa (0.0.0.0) sin auth, cualquier proceso de la
red local podría leer costos, notas de contexto y registros de requests
(información sensible del dogfooding real). Auth completa (token/credencial)
es funcionalidad que v0.1 no necesita: el único consumidor es local.

## Decisión

El daemon bindea SOLO a `127.0.0.1` con el puerto fijo `4141` por defecto
(`daemon.DefaultAddr = "127.0.0.1:4141"`, sobrescribible por flag en
`cmd/memwallet`) y NO implementa autenticación en v0.1. Regla dura: el bind
por defecto del binario es loopback; bindear a una interfaz externa exige
PRIMERO auth obligatoria (token) — no hay ruta de bind externo sin auth en
ningún momento del roadmap.

## Consecuencias

- El daemon no es alcanzable desde la red local ni remota: sin superficie
  de ataque de red en v0.1 (monousuario local, sin telemetría).
- El shim (B5) y el CLI usan `http://127.0.0.1:4141` por defecto
  (`daemon.DefaultURL()`, env `MEMWALLET_URL` para override).
- Los tests bindean `127.0.0.1:0` (puerto efímero) y verifican que el addr
  efectivo del Server es loopback (T-19, `TestLoopbackBind`).
- Si en el futuro el founder quiere exponer el daemon (p.ej. teléfono/tablet
  para reportes), el cambio exige ADR nuevo con auth obligatoria (token
  local generado al arrancar, tipo Anthropic/OpenCode dev console).
