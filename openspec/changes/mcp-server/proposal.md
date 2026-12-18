# Proposal: mcp-server — memwallet como servidor MCP con persistencia real

## Intent

El founder pidió persistencia "como Engram" (siempre disponible, sin arrancar
nada a mano). El daemon HTTP actual (ADR-0001) no lo logra: nada en Claude
Code sabe lanzarlo, porque habla HTTP plano, no MCP. Además ADR-0016 dejó
pendiente el auto-spawn del daemon (estilo Watchman) como trabajo futuro sin
resolver. Este cambio cierra ambos huecos con un solo mecanismo: un proceso
stdio-MCP que Claude Code lanza automáticamente (contrato del protocolo MCP),
y que además supervisa/levanta el daemon HTTP si no está corriendo.

## Scope

### In Scope

- Nuevo subcomando `memwallet mcp-serve`: proceso stdio-MCP separado (SDK
  oficial `modelcontextprotocol/go-sdk`), NO comparte proceso con el daemon
  HTTP (limitación real de transportes: stdio y HTTP no conviven en la misma
  instancia, confirmado por research 2026).
- 4 tools MCP mapeados 1:1 a handlers HTTP existentes: `remember`, `context`,
  `memory_list`, `stats` — un tool por intención de usuario (5-8 tools
  recomendado por research 2026).
- Supervisor de daemon: al arrancar, `mcp-serve` chequea `/health` contra el
  daemon; si no responde, lo levanta como proceso hijo antes de aceptar el
  primer tool call. Cierra el hueco de auto-spawn de ADR-0016 sin construir
  el mecanismo Watchman/lockfile completo.
- Registro: `claude mcp add memwallet -- memwallet mcp-serve`.
- ADR-0017 documentando la decisión de transporte separado.

### Out of Scope

- Lazy-shutdown por inactividad (Watchman-style completo) — el daemon queda
  vivo hasta cerrar Windows o matar el proceso. Documentado como futuro.
- Exponer `health`, `create_session`, `add_request`, `close_session`,
  `sync_*` como tools MCP — son plumbing interno que usan hooks/shim, no
  intenciones de un agente conversacional.
- Cutover del daemon HTTP — sigue siendo la vía primaria de hooks/shim; MCP
  es una segunda puerta, no reemplazo.

## Capabilities

### New Capabilities
- `mcp-server`: expone memwallet como servidor MCP (remember/context/
  memory_list/stats) con auto-spawn del daemon HTTP.

### Modified Capabilities
None.

## Approach

1. `mcp-serve` usa el SDK oficial, transporte stdio.
2. Cada tool hace una llamada HTTP al daemon local (127.0.0.1:4141) — reusa
   `internal/daemon/client.go` ya existente, cero lógica de negocio duplicada.
3. Al conectar: healthcheck; si falla, lanza `memwallet daemon --hooks-claude
   --scan-claude --scan-opencode` desacoplado, reintenta con backoff corto
   antes de aceptar tool calls.
4. Falla-suave: si el daemon no levanta, los tools devuelven error MCP claro
   (no crashean el proceso stdio) — mismo principio R4 que ya rige el proyecto.

## Affected Areas

| Area | Impact | Description |
|------|--------|--------------|
| `internal/mcpserver/` | New | tools + supervisor de daemon |
| `cmd/memwallet/cli.go` | Modified | subcomando `mcp-serve` |
| `internal/daemon/client.go` | Reused | tools llaman al daemon por el cliente HTTP existente |
| `docs/adr/0017-mcp-server-stdio-bridge.md` | New | ADR de la decisión de transporte |
| `go.mod` | Modified | dependencia `modelcontextprotocol/go-sdk` |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|--------------|
| stdio y HTTP no conviven en un proceso | Confirmado | Proceso separado desde el diseño, no un parche después |
| Daemon no arranca (puerto ocupado, binario roto) | Low | Healthcheck con timeout + error MCP explícito, nunca crash silencioso |
| Doble intento de arranque si el daemon ya está subiendo | Low | Bind de puerto falla si ya hay uno vivo; daemon es idempotente al arrancar |

## Rollback Plan

`claude mcp remove memwallet` desregistra el servidor — Claude Code deja de
lanzarlo. El daemon HTTP y los hooks/shim existentes no se tocan, siguen
funcionando exactamente igual sin `mcp-serve` (aditivo puro).

## Dependencies

- `modelcontextprotocol/go-sdk` (Go, oficial, mantenido con Google, soporta
  stdio).

## Success Criteria

- [ ] `claude mcp add memwallet -- memwallet mcp-serve` deja memwallet
      disponible en toda sesión nueva de Claude Code sin arrancar nada a mano.
- [ ] Si el daemon no está corriendo, `mcp-serve` lo levanta solo antes del
      primer tool call.
- [ ] Los 4 tools devuelven los mismos datos que sus endpoints HTTP
      equivalentes (paridad, no reimplementación).
- [ ] Daemon y hooks/shim existentes siguen funcionando sin cambios si
      `mcp-serve` no está registrado.
