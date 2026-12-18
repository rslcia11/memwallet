# memwallet

Contabilidad local-first de costos de tokens y memoria persistente con ciclo de vida para agentes de código (**Claude Code**, **OpenCode**, **MCP**).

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

# 3. Conectar tus agentes
memwallet connect opencode       # instala shim plugin de OpenCode
memwallet hooks install          # instala hook SessionEnd de Claude Code
claude mcp add memwallet -- memwallet mcp-serve

# 4. Sincronizar historial y ver costos reales
memwallet sync claude
memwallet sync opencode
memwallet stats
```

## Capacidades principales

| Pilar | Qué hace hoy |
|-------|--------------|
| **Wallet de costos** | Costo por sesión/proyecto/modelo con tarifas históricas (`pricing.default.yaml`), `cached_tokens`, `cache_write_tokens`, ratio `input:output` y `%` cache hit rate. |
| **Sprints SCRUM + Burndown** | `sprint start\|status\|close\|report`, auto-asociación de sesiones/memorias, ahorro estimado de caché y retrospectiva automática. |
| **Decay + FTS5** | Vitalidad Ebbinghaus/ACT-R, promoción de memorias calientes y archivo lógico de frías. Búsqueda `memory search` BM25 × vitalidad insensible a diacríticos. |
| **Fricción y Lecciones** | `friction analyze --transcript <path> --auto-extract` detecta 4 señales estructurales y guarda episodios (`episodes`). Extractor offline por defecto (`NoopClient`), opt-in OpenAI-compatible vía `MEMWALLET_LLM_*`. |
| **Contradicciones + Equipo** | `memory supersede`, `memory history` (cadena auditable anti-ciclos), y `memory export\|import` sobre `.memwallet/memory.jsonl` con SHA-256 e idempotencia sanitizada. |
| **Superficies** | CLI completo, Daemon HTTP loopback (`/v1/*`), servidor MCP stdio (5 tools: `remember`, `context`, `memory_list`, `memory_search`, `stats`). |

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
