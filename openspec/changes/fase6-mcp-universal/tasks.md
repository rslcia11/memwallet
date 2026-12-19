# Tasks: fase6-mcp-universal (MCP v2 Universal, Multi-IDE Connect & Codex CLI)

## Phase 1: MCP Server v2 (`internal/mcpserver`)

- [x] 1.1 Actualizar `internal/mcpserver/server.go` con `ServerOptions.Instructions`, `buildinfo.Version` y `ToolAnnotations` en los 7 tools (`context`, `remember`, `memory_search`, `memory_list`, `memory_evolve`, `sprint`, `stats`) (REQ-U2).
- [x] 1.2 Ampliar `internal/mcpserver/tools.go` (`remember` con `type`/`scope`/`tags`, `memory_evolve`, `sprint`, `stats` con `mode=summary|daily`) y validar `OpenWorldHint=false` (REQ-U2).
- [x] 1.3 Actualizar `internal/mcpserver/tools_test.go` incluyendo prueba in-memory de `ListTools` (7 tools, `Instructions`, `ToolAnnotations`) e invocación real contra daemon temp (REQ-U2).

## Phase 2: Universal Multi-Agent Connector (`internal/connect`, `internal/doctor`)

- [x] 2.1 Crear `internal/connect/connect.go` soportando `antigravity`, `codex`, `cursor`, `windsurf`, `claude`, `opencode` con merge no destructivo JSON/TOML, backup `.bak`, escritura atómica, `DryRun`, `PrintSnippet` y `DetectAll` (REQ-C2).
- [x] 2.2 Crear `internal/connect/connect_test.go` verificando preservación de otros servers (`engram`, `context7`, `[mcp_servers.other]`), `.bak`, idempotencia y `DryRun` (REQ-C2).
- [x] 2.3 Agregar check opcional `mcp_clients` en `internal/doctor/doctor.go` + test en `doctor_test.go` (REQ-C2).

## Phase 3: Codex CLI Session Backfill (`internal/paths`, `internal/codex`, `internal/daemon`)

- [x] 3.1 Agregar `CodexSessionsPath()` en `internal/paths/paths.go` (`CODEX_HOME/sessions`, override `MEMWALLET_CODEX_SESSIONS`) + test en `paths_test.go` (REQ-X1).
- [x] 3.2 Crear `internal/codex/{rollout,sync,scanner}.go` (delta accounting de `total_token_usage`/`last_token_usage`, dedupe `codex:<id>`) + `codex_test.go` (REQ-X1).
- [x] 3.3 Agregar `CodexScanner` opcional en `internal/daemon/{interfaces,server,api,client}.go`, ruta aditiva `POST /v1/sync/codex` y test HTTP (REQ-X1).

## Phase 4: CLI Wiring, Docs & Verification

- [x] 4.1 Actualizar `cmd/memwallet/cli.go` (`connect <antigravity|codex|cursor|windsurf|claude|opencode|all|print> [--dry-run] [--command]`, `sync codex`, wiring `CodexScanner` y `doctor`) + tests en `cli_test.go`.
- [x] 4.2 Crear `docs/adr/0023-fase6-mcp-universal.md` y actualizar `README.md`, `docs/estado-2026-12-18.md` y `AGENTS.md`.
- [x] 4.3 Ejecutar verificación completa: `go test -count=1 ./...`, `go vet ./...`, `$env:GOOS='linux'; go vet ./...`, `golangci-lint run` (`0 issues`, nunca `go build`).
