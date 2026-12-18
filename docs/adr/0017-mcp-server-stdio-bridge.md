# ADR-0017 — Servidor MCP stdio separado del daemon HTTP, con supervisión de arranque

**Fecha:** 2026-08-22 · **Estado:** aceptado · **Cambio:** mcp-server

## Contexto

El founder pidió que memwallet quede "persistente como Engram" — disponible
en toda sesión de Claude Code sin arrancar nada a mano. El daemon HTTP actual
(ADR-0001) no lo logra: habla HTTP plano, no MCP, así que nada en Claude Code
sabe que tiene que lanzarlo. ADR-0016 ya había identificado esta necesidad
("al estilo de cómo se instalan servidores MCP") pero dejó el auto-spawn
(patrón Watchman/Bazel: lockfile, healthcheck continuo, apagado por
inactividad) como trabajo futuro sin resolver.

Research 2026 (SDK oficial `modelcontextprotocol/go-sdk`, mantenido con
Google) confirma una limitación real del ecosistema: los transportes stdio y
HTTP no pueden convivir en la misma instancia de proceso — compiten por los
mismos recursos. El patrón recomendado para daemons de larga vida que además
quieren exponerse por MCP es separar procesos, con el daemon existente
intacto y un proceso stdio delgado que actúa como cliente/supervisor.

## Decisión

memwallet expone un segundo transporte (MCP stdio) vía un proceso separado
(`memwallet mcp-serve`), que actúa como fachada delgada sobre el daemon HTTP
existente y lo supervisa/levanta al arrancar si no está corriendo. El daemon
HTTP sigue siendo la vía primaria de hooks/shim; MCP es aditivo, no
reemplazo.

## Alternativas consideradas

| Opción | Pros | Contras | Por qué no |
|--------|------|---------|-------------|
| Servir stdio+HTTP desde la misma instancia | Un solo proceso | Conflicto real de recursos de transporte (confirmado por research) | Descartado — limitación técnica, no preferencia |
| Exigir arranque manual del daemon (status quo) | Cero trabajo nuevo | No resuelve el pedido de persistencia | No cumple el objetivo |
| Auto-spawn completo estilo Watchman (ADR-0016 íntegro, ahora) | Solución "correcta" a largo plazo | Trabajo mayor (lockfile, healthcheck continuo, apagado por inactividad) sin necesidad inmediata — el contrato MCP ya resuelve "quién lanza esto" | Diferido, no descartado — ver Consecuencias |

## Consecuencias

- Positivo: memwallet queda disponible en cada sesión de Claude Code sin
  acción manual, cerrando el pedido del founder y el principio 3 del
  DOCUMENTO_MAESTRO (agnóstico de editor, siempre activo).
- Positivo: resuelve ~90% del valor de ADR-0016 (auto-spawn) reusando el
  contrato de lanzamiento de MCP en vez de construir un supervisor propio
  desde cero.
- Negativo/aceptado: el daemon no se apaga solo por inactividad — queda vivo
  hasta cerrar sesión de Windows o matar el proceso. Documentado como
  pendiente, no bloqueante.
- Negativo/aceptado: dos procesos (`mcp-serve` + daemon) en vez de uno —
  complejidad operativa levemente mayor, mitigada porque `mcp-serve` es una
  fachada delgada sin lógica de negocio propia.
