# memwallet

Contabilidad local-first de costos de tokens y memoria persistente con ciclo de vida para cualquier agente de código (**Antigravity**, **Codex CLI**, **Cursor**, **Windsurf**, **Claude Code**, **OpenCode** y clientes **MCP**).

- **Go puro sin CGo** (`modernc.org/sqlite` + FTS5) — un solo binario multi-SO (Windows, WSL, Linux, macOS).
- **Local-first sin telemetría** — tus datos viven en `~/.memwallet/memwallet.db`.
- **Seguridad OWASP LLM01** — redacción obligatoria de secretos en frontera única + framing XML `<memwallet_context data_only="true">`.

## Quickstart (< 2 minutos)

```bash
# 1. Verificar entorno y ejecutar benchmark reproducible
memwallet version
memwallet doctor
memwallet bench

# 2. Iniciar daemon loopback (127.0.0.1:4141)
memwallet daemon

# 3. Conectar tus agentes (no destructivo, crea backup .bak)
memwallet connect all --dry-run  # previsualizar clientes detectados
memwallet connect all            # conectar Antigravity, Codex, Cursor, Windsurf, Claude, OpenCode
memwallet connect opencode       # instala shim plugin de OpenCode (+ --mcp para registrar MCP)
memwallet hooks install          # instala hook SessionEnd de Claude Code
memwallet connect print          # snippet JSON/TOML para Zed, Cline u otro cliente MCP

# 4. Sincronizar historial y ver costos reales (totales o diarios estilo ccusage)
memwallet sync claude
memwallet sync opencode
memwallet sync codex
memwallet stats
memwallet stats --daily --days 14

# 5. Abrir dashboard local embebido (offline, cero CDN)
# http://127.0.0.1:4141/
```

## Capacidades principales

| Pilar | Qué hace hoy |
|-------|--------------|
| **Wallet de costos** | Costo por sesión/proyecto/día (`stats --daily`) con tarifas históricas (`pricing.default.yaml`), `cached_tokens`, `cache_write_tokens`, ratio `input:output`, `%` cache hit rate y normalización de rutas Windows. |
| **Sprints SCRUM + Burndown** | `sprint start\|status\|close\|report`, auto-asociación de sesiones/memorias, ahorro estimado de caché y retrospectiva automática. |
| **Decay + Búsqueda Híbrida RRF** | Vitalidad Ebbinghaus/ACT-R, promoción/archivo lógico, FTS5 BM25 × vitalidad y embeddings opcionales `float32` BLOB + coseno + RRF (`k=60`) en Go puro (`MEMWALLET_EMBED_*`, degradando limpio a FTS5). |
| **Auto-Fricción y Lecciones** | `OnSynced` en `SessionEnd`/`sync claude` + `friction analyze` detectan 4 señales estructurales y guardan episodios resueltos (`score >= 2.0`) con lecciones redactadas (`NoopClient` offline por defecto, opt-in `MEMWALLET_LLM_*`). |
| **Contradicciones + Equipo** | `memory supersede`, `memory history` (cadena auditable anti-ciclos), y `memory export\|import` sobre `.memwallet/memory.jsonl` con SHA-256 e idempotencia sanitizada. |
| **Superficies** | CLI completo, Daemon HTTP loopback (`/v1/*`), Dashboard Web embebido (`go:embed` en `http://127.0.0.1:4141/`), servidor **MCP stdio v2** (7 tools con `Instructions` y `ToolAnnotations`: `context`, `remember`, `memory_search`, `memory_list`, `memory_evolve`, `sprint`, `stats`). |
| **Multi-IA Universal** | `connect <cliente\|all\|print> [--dry-run] [--command]` con merge JSON/TOML idempotente y `.bak` para Antigravity, Codex CLI, Cursor, Windsurf, Claude Code y OpenCode + `sync codex` con delta accounting. |

## Seguridad y Privacidad

- **Redacción previa obligatoria (`internal/redact`)**: secretos (`sk-ant-...`, `ghp_...`, URIs de DB, passwords) se reemplazan por placeholders antes de persistir o de enviar prompts a cualquier LLM opcional.
- **Anti-memory-poisoning (`internal/memory/guard.go`)**: las memorias se inyectan como datos declarativos XML con atributos de procedencia, escape de etiquetas de cierre y tag `injection_suspect` para payloads imperativos.
- **LLM apagado por defecto**: sin `MEMWALLET_LLM_URL` ni `MEMWALLET_LLM_MODEL` ningún texto sale de tu máquina.

## Benchmark reproducible

```bash
# Modo sintético determinista (SQLite temporal aislada, sin red)
memwallet bench
memwallet bench --json

# Modo vivo sobre tus métricas reales (vía daemon loopback)
memwallet bench --from-db
```

## Instalación desde release (con verificación SHA-256)

```bash
# Linux / macOS / WSL
MEMWALLET_REPO=<owner>/memwallet sh scripts/install.sh

# Windows (PowerShell)
.\scripts\install.ps1 -Repo "<owner>/memwallet"

# Verificación offline contra artefacto local
.\scripts\install.ps1 -LocalArchive .\memwallet.zip -Checksums .\checksums.txt -InstallDir .\bin
```

## Licencia

Apache License 2.0 — ver [LICENSE](LICENSE).
