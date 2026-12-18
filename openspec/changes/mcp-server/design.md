# Design: mcp-server — memwallet como servidor MCP

## Technical Approach

Proceso stdio-MCP separado (`memwallet mcp-serve`) que actúa como fachada
delgada sobre el daemon HTTP ya existente vía `internal/daemon/client.go`. Al
arrancar, verifica y levanta el daemon si hace falta. Cero lógica de negocio
nueva — solo un transporte nuevo sobre código que ya existe.

## Architecture Decisions

### Decision: proceso stdio separado, no un modo dual en la misma instancia

**Choice**: `mcp-serve` es un subcomando distinto que arranca su propio
proceso, habla SOLO stdio-MCP.
**Alternatives considered**: servir stdio y HTTP desde la misma instancia del
daemon.
**Rationale**: limitación real y documentada del ecosistema MCP — stdio y
HTTP compiten por los mismos recursos del proceso, mezclarlos en una
instancia causa conflictos (research 2026). Separar procesos es el patrón
recomendado.

### Decision: mcp-serve supervisa/levanta el daemon HTTP (cierra ADR-0016 parcialmente)

**Choice**: healthcheck a `/health` al conectar; si falla, lanza `memwallet
daemon` desacoplado antes de aceptar tools.
**Alternatives considered**: (a) exigir arranque manual, igual que hoy; (b)
construir el auto-spawn Watchman/lockfile completo de ADR-0016.
**Rationale**: (a) no resuelve el pedido de "persistente como Engram". (b) es
trabajo mayor sin necesidad inmediata — el contrato MCP YA garantiza que
`mcp-serve` se lanza cada sesión, así que "supervisar y levantar si hace
falta" en ese arranque logra el ~90% del valor de (b) sin construir el
mecanismo completo. El resto (apagado por inactividad) queda documentado
como pendiente, igual que ADR-0016 ya lo dejaba.

### Decision: 4 tools, mapeo directo a handlers HTTP existentes

**Choice**: `remember`, `context`, `memory_list`, `stats`.
**Alternatives considered**: exponer los 11 handlers HTTP 1:1 como tools; un
god-tool único con un parámetro `action`.
**Rationale**: research 2026 recomienda 5-8 tools por servidor, uno por
intención de usuario real. Los handlers de sesión/request/sync son plumbing
que usan hooks/shim automáticamente — un agente conversacional nunca los
llama directo. El god-tool viola "un tool por intención".

## Data Flow

    Claude Code
        │ (lanza al iniciar sesión, contrato MCP)
        ▼
    memwallet mcp-serve (stdio)
        │
        ├─ healthcheck GET /health ──✗──> exec.Command("memwallet","daemon",...)
        │                                        │
        │        <── reintenta healthcheck ──────┘
        ▼
    daemon HTTP (127.0.0.1:4141) ── internal/daemon/client.go ── Server/Service/Repos existentes

## File Changes

| File | Action | Description |
|------|--------|--------------|
| `internal/mcpserver/server.go` | Create | registro de tools + wiring del SDK |
| `internal/mcpserver/tools.go` | Create | 4 handlers de tools, cada uno llama `daemon.Client` |
| `internal/mcpserver/supervisor.go` | Create | healthcheck + spawn del daemon |
| `internal/mcpserver/supervisor_test.go` | Create | tests del supervisor (daemon vivo / caído / no arranca) |
| `internal/mcpserver/tools_test.go` | Create | tests table-driven de los 4 tools contra un daemon fake |
| `cmd/memwallet/cli.go` | Modify | subcomando `mcp-serve` |
| `go.mod` / `go.sum` | Modify | agrega `modelcontextprotocol/go-sdk` |
| `docs/adr/0017-mcp-server-stdio-bridge.md` | Create | ADR de esta decisión |

## Interfaces / Contracts

```go
// internal/mcpserver/supervisor.go
type DaemonSupervisor struct {
    baseURL       string
    healthTimeout time.Duration
}
func (s *DaemonSupervisor) EnsureRunning(ctx context.Context) error
```

Reutiliza `daemon.Client` existente (`internal/daemon/client.go`) para los 4
tools — sin cliente HTTP nuevo.

## Testing Strategy

| Layer | What to Test | Approach |
|-------|--------------|----------|
| Unit | Supervisor: daemon vivo (skip spawn), caído (spawn + reintenta), nunca levanta (error claro) | table-driven, daemon fake vía `httptest.Server` |
| Unit | Cada tool: input MCP → llamada al client, respuesta → output MCP, error del daemon → error MCP | table-driven, mismo patrón que `internal/opencode/scanner_test.go` |
| Integration | `mcp-serve` real + daemon real: primer tool call dispara spawn si hace falta | manual/dogfooding, no automatizado en esta fase |

## Migration / Rollout

No migración de datos. Rollout: registrar `claude mcp add memwallet --
memwallet mcp-serve` una vez; el daemon HTTP y los hooks/shim siguen
funcionando idénticos si no se registra.

## Open Questions

- [x] ¿El daemon spawneado por `mcp-serve` pasa flags fijos o lee config?
      **Resuelto**: fijo (`mcpServeDaemonArgs` en cli.go) — `--hooks-claude
      --scan-claude` (`--scan-opencode` queda OFF hasta el cutover del shim
      documentado en ADR-0016 para evitar doble conteo). Config queda como mejora futura.
- [x] Windows: ¿el proceso hijo queda desacoplado del padre stdio?
      **Resuelto**: `SpawnDaemon` NO fija `CREATE_NEW_PROCESS_GROUP` a
      propósito — ese campo de `syscall.SysProcAttr` no existe en
      Linux/WSL y el binario compila para ambos (AGENTS.md). El riesgo
      aceptado (Ctrl+C heredado) es bajo porque mcp-serve lo lanza Claude
      Code, no una consola interactiva. Documentado en supervisor.go.

## Desviaciones del diseño encontradas al implementar

- `RootPath` en `remember`/`context` es un argumento EXPLÍCITO requerido,
  no inferido de `os.Getwd()` del proceso (a diferencia de `cmdRemember`
  en el CLI). Razón: `mcp-serve` es un proceso de larga vida que puede
  sobrevivir a varias sesiones/proyectos de Claude Code — su propio cwd no
  identifica el proyecto actual del agente de forma confiable. Mismo
  criterio que Engram (`mem_save(project: "...")` siempre explícito).
- El tool `context` maneja TANTO `no_context` (proyecto existe, sin nota)
  COMO `not_found` (el proyecto ni se creó todavía) como el mismo caso
  "sin contexto previo" — encontrado por un test que llamaba `context`
  sobre un `root_path` que nunca pasó por `remember`. `cmdContext` del CLI
  no ve `not_found` acá porque primero resuelve `ProjectByID` (que ya
  habría fallado antes); el tool no pasa por ese paso.
