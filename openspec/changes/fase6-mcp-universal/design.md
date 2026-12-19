# Design: fase6-mcp-universal (MCP v2 Universal, Multi-IDE Connect & Codex CLI)

## Technical Approach

Cero dependencias nuevas (`CGO_ENABLED=0`), respetando ADR-0011 (MCP y CLI solo hablan con `daemon.Client`) y los contratos `/v1` congelados:
1. **`internal/mcpserver` v2**: 7 tools consolidados siguiendo Anthropic tool-design guidelines + `ServerOptions.Instructions` + `ToolAnnotations` del SDK oficial `go-sdk v1.7.0`.
2. **`internal/connect`**: motor unificado para JSON (`mcpServers` / OpenCode `mcp`) y TOML (`[mcp_servers.memwallet]`) con escritura atómica, backup `.bak` previo, `--dry-run` y `print`.
3. **`internal/codex`**: parser fail-soft de `rollout-*.jsonl` reutilizando el normalizador OpenAI de `internal/wallet`, `Syncer` con dedupe `codex:<session_id>` y `Scanner` opcional conectado a `POST /v1/sync/codex`.

## Architecture Decisions

| Decision | Choice | Alternatives | Rationale |
|----------|--------|--------------|-----------|
| Diseño MCP | 7 tools consolidados (`context`, `remember`, `memory_search`, `memory_list`, `memory_evolve`, `sprint`, `stats`) | 15+ micro-tools 1:1 | Minimiza tokens de schema en cada prompt (<900 tokens vs 53–76 tools en competidores) |
| Reglas por IA | `mcp.ServerOptions.Instructions` | Crear `CLAUDE.md`/`CURSORRULES` manuales | Funciona automáticamente en todo cliente MCP compatible sin ensuciar repos del usuario |
| TOML Codex | Upsert de bloque `[mcp_servers.memwallet]` en Go puro | Añadir librería TOML externa | Cero deps nuevas; preserva comentarios y tablas existentes intactas |
| Contabilidad Codex | `last_token_usage` o delta de `total_token_usage` | Sumar `total_token_usage` crudo | Evita doble conteo exponencial en sesiones largas |
| `daemon.Deps.CodexScanner` | Campo opcional (503 si nil) | Campo requerido (panic) | Cero ruptura en tests existentes y patrón consistente con `Sprints`/`Episodes` |

## Data Flow

```
  Antigravity / Codex / Cursor / Windsurf / Claude / OpenCode / Any MCP Client
    └──► memwallet connect <target|all|print> ──► atomic merge + .bak (JSON/TOML)
    └──► memwallet mcp-serve (Instructions + 7 annotated tools) ──► daemon.Client ──► /v1/*

  ~/.codex/sessions/**/rollout-*.jsonl
    └──► internal/codex.{ParseRollout,Syncer,Scanner} (delta token_count, dedupe codex:<id>)
           └──► POST /v1/sync/codex ◄── memwallet sync codex
```

## File Changes

| File | Action | Description |
|------|--------|-------------|
| `internal/mcpserver/server.go`, `tools.go`, `tools_test.go` | Modify | `Instructions`, `ToolAnnotations`, `buildinfo.Version`, 7 tools consolidados + test in-memory |
| `internal/connect/connect.go`, `connect_test.go` | Create | Targets (`antigravity`, `codex`, `cursor`, `windsurf`, `claude`, `opencode`), JSON/TOML merge, `.bak`, `DryRun`, `RenderGenericSnippet`, `DetectStatus` |
| `internal/paths/paths.go`, `paths_test.go` | Modify | `CodexSessionsPath()` (`CODEX_HOME/sessions`, override `MEMWALLET_CODEX_SESSIONS`) |
| `internal/codex/rollout.go`, `sync.go`, `scanner.go`, `codex_test.go` | Create | Parser `rollout-*.jsonl` (delta), `Syncer`, `Scanner` + tests |
| `internal/daemon/interfaces.go`, `server.go`, `api.go`, `client.go` | Modify | `CodexScanner` opcional, `POST /v1/sync/codex`, `Client.SyncCodex` |
| `internal/doctor/doctor.go` | Modify | Check opcional `mcp_clients` mostrando clientes detectados/conectados |
| `cmd/memwallet/cli.go`, `cli_test.go` | Modify | `connect` universal, `sync codex`, wiring `CodexScanner` + tests |
| `docs/adr/0023-fase6-mcp-universal.md`, `README.md`, `docs/estado-2026-12-18.md`, `AGENTS.md` | Create/Mod | Documentación multi-IA y ADR-0023 |

## Interfaces / Contracts

- **MCP Tools (`internal/mcpserver`)**:
  - `RememberArgs`: `RootPath`, `ProjectName`, `Content`, `Type?`, `Scope?`, `Tags?`
  - `MemoryEvolveArgs`: `Action` (`history|supersede`), `MemoryID`, `SupersededByID?`, `Reason?`
  - `SprintArgs`: `Action` (`status|start|report|close`), `RootPath?`, `ProjectName?`, `Goal?`, `SprintID?`
  - `StatsArgs`: `Mode?` (`summary|daily`), `ProjectID?`, `Days?`, `From?`, `To?`
- **`internal/connect`**:
  - `type Target string` (`antigravity|codex|cursor|windsurf|claude|opencode`)
  - `func Connect(target Target, opts Options) (Result, error)`
  - `func DetectAll(getenv func(string) string) []ClientStatus`
- **Endpoint nuevo**:
  - `POST /v1/sync/codex` (`SyncCodexRequest` == shape `SyncClaudeRequest`) → `SyncCodexResponse` (shape `SyncClaudeResponse`).

## Testing Strategy

| Layer | What to Test | Approach |
|-------|--------------|----------|
| MCP v2 | `Instructions`, exact 7 tools, `ToolAnnotations`, `remember` type/scope/tags, `memory_evolve`, `sprint`, `stats(daily)` | In-memory MCP transport + daemon real |
| Connect | JSON (`mcpServers` + OpenCode `mcp`), TOML (`[mcp_servers.memwallet]`), preserve existing servers, `.bak`, idempotency, `--dry-run` | Temp dirs |
| Codex | `rollout-*.jsonl` (`last_token_usage` y delta `total_token_usage`), `cached_input_tokens`, idempotencia `codex:<id>`, `DryRun` | Temp dirs + real store |
| Repo gates | Regresión total y lint | `go test -count=1 ./...`, `go vet`, `GOOS=linux go vet`, `golangci-lint run` |

## Migration / Rollout

No migration required (`0007_fase5_embeddings.sql` intacta).
