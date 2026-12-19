# ADR-0023: Fase 6 — MCP v2 Universal, Conector Multi-IA y Backfill Codex CLI

- **Estado**: Aceptado
- **Fecha**: 2026-12-18
- **Cambio SDD**: `fase6-mcp-universal`

## Contexto

`memwallet` ya ofrecía contabilidad de costos, sprints SCRUM, decay Ebbinghaus/ACT-R, búsqueda híbrida RRF, auto-fricción y dashboard embebido, pero su superficie de conexión seguía sesgada hacia Claude Code y OpenCode (`connect opencode`, 5 tools MCP básicos sin `Instructions` ni `ToolAnnotations`, sin soporte de backfill para OpenAI Codex CLI).

Para operar como memoria persistente y wallet universal en cualquier IDE/agente (Antigravity, Codex CLI, Cursor, Windsurf, Claude Code, OpenCode, Zed, Cline), necesitamos:

1. Una superficie MCP consolidada de alta intención que los modelos usen correctamente sin desperdiciar tokens en docenas de tools redundantes.
2. Registro idempotente y no destructivo en los archivos de configuración JSON/TOML de cada cliente sin sobrescribir otros servidores MCP (`engram`, `context7`, etc.).
3. Backfill idempotente de sesiones de OpenAI Codex CLI (`~/.codex/sessions/**/rollout-*.jsonl`) sin doble conteo de tokens acumulativos.

## Decisiones

1. **MCP Server v2 (`internal/mcpserver`)**
   - Usar `buildinfo.Version` en `mcp.Implementation.Version`.
   - Configurar `mcp.ServerOptions.Instructions` describiendo el flujo recomendado (`context` al iniciar, `remember` para decisiones/lecciones, `memory_search` antes de repetir trabajo, `sprint` para ciclos SCRUM, `stats` para auditoría de costos).
   - Consolidar exactamente **7 tools** con `ToolAnnotations` precisas (`OpenWorldHint=false` en todos):
     - `context` (read-only)
     - `remember` (extendido con `type`, `scope`, `tags`)
     - `memory_search` (read-only)
     - `memory_list` (read-only)
     - `memory_evolve` (`supersede` | `history`)
     - `sprint` (`start` | `status` | `close` | `report`)
     - `stats` (`mode=summary|daily`)

2. **Conector Universal Multi-IA (`internal/connect` + `internal/doctor`)**
   - Soportar 6 clientes nativos: `antigravity`, `codex`, `cursor`, `windsurf`, `claude`, `opencode`, más `all` (solo clientes detectados) y `print` (snippets JSON/TOML genéricos).
   - Merge JSON no destructivo (`mcpServers`, o `mcp` con `type: "local"` en OpenCode) y upsert TOML puro Go (`[mcp_servers.memwallet]` para Codex CLI), con backup `.bak`, escritura atómica, idempotencia y `--dry-run`.
   - Mantener `memwallet connect opencode` instalando `memwallet-shim.js` por compatibilidad (flag `--mcp` agrega además la entrada MCP en `opencode.json`).
   - Agregar check opcional `mcp_clients` en `doctor` reportando clientes detectados vs conectados.

3. **Backfill Codex CLI (`internal/paths`, `internal/codex`, `internal/daemon`)**
   - `paths.CodexSessionsPath()`: `MEMWALLET_CODEX_SESSIONS` → `$CODEX_HOME/sessions` → `~/.codex/sessions`.
   - Parser `codex.ParseRollout`: prioriza `last_token_usage`; si solo llega `total_token_usage` acumulativo, calcula deltas turno a turno para impedir doble conteo. Normaliza con el normalizador OpenAI existente (`wallet.NormalizerFor("openai")`).
   - Dedupe por `external_id = "codex:<session_id>"`.
   - Ruta aditiva `POST /v1/sync/codex` con `Deps.CodexScanner` opcional (responde `503` si no está configurado; no altera contratos `/v1` congelados) y CLI `memwallet sync codex`.

## Alternativas consideradas

- **Dependencia externa de parser TOML**: descartada. Un upsert delimitado por sección `[mcp_servers.memwallet]` en Go puro evita sumar dependencias y mantiene `CGO_ENABLED=0` con huella mínima.
- **20+ tools MCP granulares (1 por subcomando)**: descartado. Infla el contexto del sistema en cada turno del LLM y aumenta la tasa de error al elegir tool.

## Consecuencias

- Cero nuevas dependencias externas; `CGO_ENABLED=0` intacto; contratos `/v1` congelados intactos (`contract_test.go`).
- Cualquier cliente MCP puede conectarse en un comando (`memwallet connect all`) o copiando `memwallet connect print`.
- El costo y uso de caché de Codex CLI se unifica junto a Claude Code y OpenCode en la misma DB local y dashboard web.
