# Specification: fase6-mcp-universal (MCP v2 Universal, Multi-IDE Connect & Codex CLI)

## Purpose

Especifica los requisitos para convertir `memwallet` en un servidor MCP universal de bajo overhead de tokens, con instalador no destructivo multi-cliente y backfill de costos para Codex CLI.

## ADDED Requirements

### Domain 1 — MCP Server v2 (`mcp-v2`)

#### Requirement: REQ-U2 7 tools consolidados con Instructions y ToolAnnotations
`mcpserver.Build` MUST configure `mcp.ServerOptions{Instructions: ...}` explaining when to call `context`, `remember`, `memory_search`, `memory_evolve`, `sprint`, and `stats`, report `buildinfo.Version`, and register exactly 7 cohesive tools:
1. `context` (`ReadOnlyHint=true`, `OpenWorldHint=false`)
2. `remember` (optional `type`: `fact|pattern|lesson|decision`, `scope`: `project|sprint|session`, `tags`; `DestructiveHint=false`, `OpenWorldHint=false`)
3. `memory_search` (`ReadOnlyHint=true`, `OpenWorldHint=false`)
4. `memory_list` (`ReadOnlyHint=true`, `OpenWorldHint=false`)
5. `memory_evolve` (`action`: `history|supersede`; `OpenWorldHint=false`, `DestructiveHint=false`)
6. `sprint` (`action`: `status|start|report|close`; `OpenWorldHint=false`, `DestructiveHint=false`)
7. `stats` (`mode`: `summary|daily`, optional `days`, `project_id`; `ReadOnlyHint=true`, `OpenWorldHint=false`)

##### Scenario: In-memory MCP client discovers instructions, 7 tools, and annotations
- GIVEN an in-memory MCP session connected to `mcpserver.Build`
- WHEN the client inspects initialization instructions and calls `ListTools`
- THEN `Instructions` is non-empty, `ListTools` returns exactly 7 tools with accurate `ReadOnlyHint`/`OpenWorldHint=false` annotations, and `remember` accepts `type`, `scope`, and `tags`.

##### Scenario: Consolidated tools execute history/supersede, sprint, and daily stats
- GIVEN a live test daemon wired to `mcpserver.Build`
- WHEN `memory_evolve(action="supersede")`, `memory_evolve(action="history")`, `sprint(action="start"|"status"|"report"|"close")`, and `stats(mode="daily")` are called
- THEN each tool returns structured non-error results matching the daemon state.

---

### Domain 2 — Universal Multi-Agent Connector (`connect`)

#### Requirement: REQ-C2 Merge no destructivo e idempotente para clientes MCP
`internal/connect` and `memwallet connect <antigravity|codex|cursor|windsurf|claude|opencode|all|print> [--dry-run] [--command <bin>]` MUST preserve all pre-existing MCP servers (JSON `mcpServers`, OpenCode `mcp`, Codex TOML `[mcp_servers.*]`), create a `.bak` backup before modifying an existing file, write atomically, and remain idempotent across re-runs. `opencode` MUST preserve installing the existing `memwallet-shim.js` plugin alongside registering `mcp.memwallet`.

##### Scenario: JSON merge preserves existing servers and stays idempotent
- GIVEN `~/.gemini/antigravity/mcp_config.json` containing `"engram"` and `"context7"`
- WHEN `connect` runs twice for `antigravity`
- THEN `"engram"` and `"context7"` remain untouched, `"memwallet"` is added once with `args: ["mcp-serve"]`, a `.bak` file exists, and the second run reports unchanged/already configured.

##### Scenario: TOML upsert preserves Codex config and other mcp_servers
- GIVEN `~/.codex/config.toml` containing `model = "gpt-5"` and `[mcp_servers.other]`
- WHEN `connect` runs twice for `codex`
- THEN existing keys and `[mcp_servers.other]` remain intact, `[mcp_servers.memwallet]` is added once with `command` and `args = ["mcp-serve"]`, and re-running does not duplicate sections.

##### Scenario: Dry-run makes zero filesystem mutations
- GIVEN any client target with `--dry-run`
- WHEN `connect` runs
- THEN it outputs the preview diff/snippet without creating or modifying files.

---

### Domain 3 — Codex CLI Session Backfill (`codex`)

#### Requirement: REQ-X1 Parser rollout-*.jsonl con deltas y dedupe codex:<id>
`internal/codex` MUST scan `CODEX_HOME/sessions` (`~/.codex/sessions` default, `MEMWALLET_CODEX_SESSIONS` override), parse `rollout-*.jsonl` extracting `session_meta` (`id`, `cwd`), `turn_context.model`, and `event_msg` `token_count` using `last_token_usage` (or delta between consecutive `total_token_usage` entries when `last_token_usage` is absent) to prevent double counting, and normalize cached tokens (`cached_input_tokens` subset of `input_tokens`). Sync MUST dedupe by `external_id = "codex:<session_id>"` and expose `POST /v1/sync/codex` + `memwallet sync codex`.

##### Scenario: Cumulative total_token_usage events produce delta turns without double counting
- GIVEN a `rollout-*.jsonl` with two `token_count` events (`total_token_usage` input `1000` then `2600` without `last_token_usage`)
- WHEN parsed and synced
- THEN total persisted input tokens equal `2600` (deltas `1000` and `1600`), not `3600`.

##### Scenario: Re-running Codex scanner is idempotent
- GIVEN a previously synced Codex session
- WHEN `Scanner.Run` runs again
- THEN `Synced == 0` and `Skipped == 1` with zero duplicate requests.
