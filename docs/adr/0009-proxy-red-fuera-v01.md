# ADR-0009 — Proxy de red entre agentes y providers FUERA de v0.1

**Fecha:** 2026-08-09 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

La visión del producto (DOCUMENTO_MAESTRO) incluye un proxy local que
intercepta el tráfico entre agentes de código y los LLM providers para
contabilizar tokens y aplicar pricing en el punto exacto. El modo de entrada
v0.1 (AGENTS.md) NO es proxy: es un daemon local que recibe eventos
best-effort del shim de OpenCode y de los hooks de Claude Code (ADR-0007,
ADR-0010). La pregunta es si el proxy debe construirse en v0.1 o después.

## Decisión

El proxy de red es explícitamente **Fase 2**, fuera del alcance de v0.1
(RF-9/RF-10 se cumplen vía shim/hooks, no vía intercepción de tráfico).
Razones:

- **Dogfooding primero**: el valor de v0.1 es medir y corregir el ciclo de
  memoria con el uso real del founder, no construir infraestructura de red.
- **Complejidad**: el proxy exige manejo de streams, reconnects, TLS,
  fallback al proveedor directo y una semántica de contabilidad distinta
  (usage real vs. eventos del SDK). El shim ya obtiene usage normalizado
  del SDK (ADR-0007) sin interceptar nada.
- **Contrato estable**: el daemon `/v1` es el contrato canónico (ADR-0011);
  el proxy Fase 2 consumirá el MISMO contrato, por lo que v0.1 no se
  descarta.

Los hooks de Claude Code (RF-14) son el esqueleto que reemplaza al shim en
esa vía: tipados en `internal/hooks`, SIEMPRE 204 (R4), off por defecto
(`--hooks-claude` / `MEMWALLET_HOOKS_CLAUDE=1`), interfaz `ClaudeHook` lista
para Fase 2 (ADR-0010).

## Consecuencias

- v0.1 no intercepta tráfico: la contabilidad depende del agente reportando
  (best-effort, ADR-0007) — aceptado con retry-off y logs.
- El roadmap no cambia: Fase 2 = proxy + SCRUM (sprints) + decay.
- Si el dogfooding revela datos faltantes por best-effort, el proxy sube de
  prioridad con evidencia en mano (decisión informada, no especulativa).
