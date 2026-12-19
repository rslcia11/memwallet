## Exploration: fase6-mcp-universal (MCP v2 Universal, Multi-IDE Connect & Codex CLI Backfill)

### Current State
- `internal/mcpserver/{server.go,tools.go}` usa `github.com/modelcontextprotocol/go-sdk v1.7.0` y expone 5 tools básicos (`remember`, `context`, `memory_list`, `memory_search`, `stats`), sin `ServerOptions.Instructions`, sin `ToolAnnotations`, con `version = "0.1.0"` hardcodeado, y `remember` sin `type`/`scope`/`tags`. No expone `supersede`, `history`, `sprint` ni `stats_daily`.
- Verificado vía Context7 + `go doc`: `go-sdk v1.7.0` soporta nativamente `mcp.ServerOptions{Instructions: ...}` y `mcp.ToolAnnotations{Title, ReadOnlyHint, DestructiveHint *bool, IdempotentHint, OpenWorldHint *bool}`.
- Verificado en la máquina real del founder (paths oficiales):
  - Antigravity: `%USERPROFILE%\.gemini\antigravity\mcp_config.json` → **presente**
  - Codex CLI: `%USERPROFILE%\.codex\config.toml` y `%USERPROFILE%\.codex\sessions` → **presentes**
  - Windsurf: `%USERPROFILE%\.codeium\windsurf\mcp_config.json` → **presente**
  - Claude Code: `%USERPROFILE%\.claude.json` → **presente**
  - OpenCode: `%USERPROFILE%\.config\opencode\opencode.json` → **presente**
  - Cursor: `%USERPROFILE%\.cursor\mcp.json` → soportado (aún no creado en esta máquina)
- Hoy solo existen `connect opencode` (shim JS) y `hooks install` (Claude Code); no hay instalador universal MCP ni backfill de costos para Codex CLI (`~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl`).
- Docs oficiales de Codex CLI: `token_count` events dentro de `event_msg` contienen `last_token_usage` y `total_token_usage` (`cached_input_tokens` es subconjunto de `input_tokens`). Para evitar doble conteo hay que usar `last_token_usage` o deltas de `total_token_usage`.

### Affected Areas
- `internal/mcpserver/` — consolidar a 7 tools de alta intención, `ServerOptions.Instructions`, `ToolAnnotations`, `buildinfo.Version` dinámico y tests con transporte in-memory.
- `internal/connect/` (new) — conector universal idempotente con backup `.bak` para JSON (`mcpServers` / OpenCode `mcp`) y TOML (`[mcp_servers.memwallet]`) sin deps TOML externas.
- `internal/paths/paths.go` — `CodexSessionsPath()` (`CODEX_HOME/sessions`, default `~/.codex/sessions`, override `MEMWALLET_CODEX_SESSIONS`).
- `internal/codex/` (new) — parser `rollout-*.jsonl` (delta accounting), `Syncer` (dedupe `codex:<session_id>`), `Scanner`.
- `internal/daemon/` — `CodexScanner` opcional en `Deps`, ruta aditiva `POST /v1/sync/codex` + `Client.SyncCodex` sin tocar DTOs congelados.
- `internal/doctor/` — visibilidad de clientes MCP conectados (`antigravity`, `codex`, `cursor`, `windsurf`, `claude`, `opencode`).
- `cmd/memwallet/cli.go` — `connect <agente|all|print> [--dry-run] [--command]`, `sync codex`, wiring de `CodexScanner`.

### Approaches
1. **Option A — 7 tools consolidados + `Instructions` + `ToolAnnotations` + conector universal + Codex backfill (Recomendada)**
   - Sigue la guía oficial de Anthropic ("Writing Effective Tools for Agents" + Progressive Disclosure): 7 tools cohesivos (`< ~900` tokens de schema) frente a `agentmemory` (53 tools) o `lean-ctx` (76 tools).
   - `ServerOptions.Instructions` enseña el protocolo `memwallet` automáticamente a cualquier IA MCP sin editar archivos de reglas a mano.
   - Conector puro Go sin deps nuevas (merge JSON preservando servidores existentes + upsert de sección TOML `[mcp_servers.memwallet]`).
   - Pros: universal igual que Engram, contexto ultra-liviano, cero deps nuevas, `CGO_ENABLED=0`.
   - Cons: el parser TOML es acotado a bloques `[mcp_servers.memwallet]` (más que suficiente para merge seguro con `.bak`).
   - Effort: Medium.

2. **Option B — Exponer 15+ micro-tools 1:1 con cada endpoint REST**
   - Pros: mapeo literal.
   - Cons: anti-patrón de Anthropic; infla el prompt de cada turno y confunde la selección de herramientas del modelo.
   - Effort: Low (pero peor producto).

### Recommendation
**Option A** — diferencia real contra la competencia: máxima capacidad con mínimo overhead de tokens (`7` tools anotados + `Instructions`) + instalación 1 comando para los 6 clientes líderes + costos reales también de Codex CLI.

### Risks
- Romper `mcp_config.json` o `config.toml` con otros servidores (`engram`, `context7`, `gitkraken`) → parseo/merge no destructivo + backup `.bak` previo + `--dry-run`.
- Doble conteo en `rollout-*.jsonl` de Codex → usar `last_token_usage` / deltas de `total_token_usage`.
- Romper tests existentes que arman `daemon.Deps` → `CodexScanner` es **opcional** en `Deps` (no panica si es nil).

### Ready for Proposal
Yes — listo para proponer y ejecutar con aprobación del founder.
