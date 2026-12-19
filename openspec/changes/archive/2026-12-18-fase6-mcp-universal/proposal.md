# Proposal: fase6-mcp-universal (MCP v2 Universal, Multi-IDE Connect & Codex CLI)

## Intent
Hacer que `memwallet` funcione plug-and-play con **cualquier IA** (Antigravity, Codex CLI, Claude Code, Cursor, Windsurf, OpenCode, etc.) igual que Engram — pero marcando diferencia contra competidores inflados (53–76 tools MCP) usando mejores prácticas oficiales de MCP `go-sdk v1.7.0` y Anthropic, y sumando contabilidad real de **Codex CLI**.

## Scope

### In Scope
1. **MCP Server v2 (`internal/mcpserver`)**: exactamente **7 tools consolidados** (`context`, `remember` con `type`/`scope`/`tags`, `memory_search`, `memory_list`, `memory_evolve` [`history|supersede`], `sprint` [`status|start|report|close`], `stats` [`summary|daily`]), `ServerOptions.Instructions`, `ToolAnnotations` (`OpenWorldHint=false`, `ReadOnlyHint`, `DestructiveHint`) y `buildinfo.Version`.
2. **Conector Universal (`internal/connect` + `memwallet connect`)**: merge no destructivo e idempotente con `.bak` para `antigravity`, `codex`, `cursor`, `windsurf`, `claude`, `opencode`, `all [--dry-run] [--command]` y `print` (snippet genérico), preservando servidores existentes (p. ej. `engram`, `context7`) + reporte en `doctor`.
3. **Backfill Codex CLI (`internal/codex` + `POST /v1/sync/codex` + `memwallet sync codex`)**: escanea `~/.codex/sessions/**/rollout-*.jsonl` con deltas de `token_count` (sin doble conteo), dedupe `codex:<id>`, fail-soft.

### Out of Scope
- Proxy HTTP/SSE passthrough (v2).
- Extensiones propietarias fuera del estándar MCP.
- Cloud sync.

## Approach
**Opción A** de `exploration.md`: 100% Go stdlib + `go-sdk v1.7.0` ya instalado (`CGO_ENABLED=0`, cero deps nuevas), `CodexScanner` opcional en `daemon.Deps` y contratos `/v1` congelados intactos.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/mcpserver/` | Modified | 7 tools, `Instructions`, `ToolAnnotations`, `buildinfo.Version` |
| `internal/connect/` | New | Merge seguro JSON/TOML + `.bak` + `--dry-run` + `print` |
| `internal/paths/` | Modified | `CodexSessionsPath()` (`CODEX_HOME`, override test) |
| `internal/codex/` | New | Parser `rollout-*.jsonl` (delta), `Syncer`, `Scanner` |
| `internal/daemon/` | Modified | `CodexScanner` opcional, `POST /v1/sync/codex`, `Client.SyncCodex` |
| `internal/doctor/` | Modified | Detección de clientes MCP conectados |
| `cmd/memwallet/cli.go` | Modified | `connect <target>`, `sync codex`, wiring `CodexScanner` |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| Pisar otros MCP servers en JSON/TOML | Med | Merge no destructivo + `.bak` + `--dry-run` |
| Doble conteo en Codex `rollout-*.jsonl` | Med | Usar `last_token_usage` / deltas explícitos |
| Deriva en `daemon.New` / `contract_test.go` | Low | `CodexScanner` opcional y rutas aditivas |

## Rollback Plan
Revertir el commit de `fase6-mcp-universal` y restaurar `.bak` de configs de cliente si se ejecutó `connect`. Sin migraciones SQL (`0007` intacta).

## Success Criteria
- [ ] MCP expone 7 tools con `Instructions`, `ToolAnnotations` y tests in-memory.
- [ ] `connect` preserva servidores existentes, crea `.bak` y es idempotente en JSON y TOML.
- [ ] `codex` parsea `rollout-*.jsonl` sin doble conteo y deduplica por `codex:<id>`.
- [ ] `go test -count=1 ./...`, `go vet` (Win+Linux) y `golangci-lint run` en `0 issues`.
