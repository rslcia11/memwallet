# Arquitectura de `memwallet`

Documentación técnica integral del objetivo, diseño modular, modelo de datos, flujos críticos y decisiones de arquitectura de **memwallet** (Fases 0–6 completas y archivadas).

---

## 1. Objetivo y problema real

`memwallet` nace de un problema medido en sesiones reales de desarrollo con agentes de código:

- **Ratio entrada:salida desproporcionado (150–200:1)** frente al rango saludable de 30–80:1.
- **Sesiones maratónicas** arrastradas durante días (200k+ tokens de contexto) porque abrir una sesión nueva borra decisiones, patrones y errores ya resueltos.
- **Cache misses costosos** al retomar sesiones tras pausas largas (pagando el reenvío íntegro del historial incluso en confirmaciones triviales).
- **Drift de contexto** (efecto *lost in the middle*): a medida que el historial crece, el agente ignora convenciones iniciales e improvisa variantes peores.

### Dos pilares inseparables

1. **Economía de tokens medible**: contabilidad exacta por sesión, proyecto, sprint y día (`cached_tokens`, `cache_write_tokens`, ratio `input:output`, `%` de cache hit y costo USD normalizado por proveedor).
2. **Memoria con ciclo de vida**: captura basada en fricción, invalidación explícita de contradicciones, decaimiento temporal (Ebbinghaus/ACT-R), promoción/archivo en retrospectivas SCRUM y recuperación híbrida cache-aware.

> *Todos saben guardar; nadie sabe olvidar bien.*

---

## 2. Principios arquitectónicos

| Principio | Implementación concreta |
|-----------|-------------------------|
| **Clean / Screaming Architecture** | `cmd/memwallet` es el entrypoint/composición root; `internal/` agrupa los paquetes por dominio. Las dependencias apuntan hacia adentro (`store` provee persistencia; el resto consume interfaces chicas del lado consumidor). |
| **Go puro sin CGo (`CGO_ENABLED=0`)** | Persistencia sobre `modernc.org/sqlite` con FTS5 nativo (`unicode61 remove_diacritics 2`) y vectores `float32` en `BLOB`. Un único binario estático para Windows, WSL, Linux y macOS. |
| **Local-first y sin telemetría** | Todos los datos viven en `~/.memwallet/memwallet.db` (override vía `MEMWALLET_HOME`). Cero llamadas de red salvo que el usuario active explícitamente `MEMWALLET_LLM_*` o `MEMWALLET_EMBED_*`. |
| **Frontera única HTTP `/v1` (`ADR-0011`)** | El CLI y el servidor MCP **nunca** consultan SQLite directamente: todo pasa por `daemon.Client` contra `http://127.0.0.1:4141`. |
| **Loopback y fail-soft** | Bind estricto a `127.0.0.1` (`ADR-0001`). Si el daemon cae o un extractor falla, la sesión del agente continúa sin bloquearse. |
| **Seguridad OWASP LLM01** | Redacción obligatoria de secretos antes de persistir o salir hacia cualquier LLM (`internal/redact`) + framing XML declarativo `<memwallet_context data_only="true">` (`internal/memory/guard.go`). |
| **Mínima superficie de dependencias** | Solo 3 dependencias directas en `go.mod`: `github.com/modelcontextprotocol/go-sdk`, `gopkg.in/yaml.v3` y `modernc.org/sqlite`. |

---

## 3. Arquitectura general

```mermaid
flowchart TD
    subgraph Clients["Clientes y Agentes AI"]
        AG["Antigravity"]
        CX["OpenAI Codex CLI"]
        CU["Cursor"]
        WS["Windsurf"]
        CC["Claude Code"]
        OC["OpenCode"]
        OT["Zed / Cline / otros MCP"]
    end

    subgraph Surfaces["Superficies de Entrada"]
        CONN["memwallet connect (JSON / TOML + .bak)"]
        MCP["memwallet mcp-serve (MCP v2: 7 tools + Supervisor)"]
        CLI["memwallet CLI (stats, remember, sprint, sync, doctor, bench)"]
        UI["Web UI embebida (go:embed, CSP estricta, 0 CDN)"]
    end

    subgraph Daemon["Daemon HTTP Loopback (127.0.0.1:4141)"]
        API["API REST /v1/* + Hooks /v1/hooks/claude/*"]
        HOOK["Auto-Fricción (OnSynced)"]
    end

    subgraph Domain["Paquetes de Dominio (internal/)"]
        WAL["wallet (pricing + normalizers)"]
        MEM["memory (decay + hybrid RRF + contradictions + guard)"]
        SPR["sprint (SCRUM + burndown + retro)"]
        FRI["friction + extractor + llm (opt-in)"]
        ING["claude + opencode + codex (backfill idempotente)"]
        SEC["redact + syncgit + paths + doctor + bench"]
    end

    subgraph Storage["Capa de Datos (internal/store)"]
        DB[("SQLite WAL (modernc.org/sqlite)")]
        FTS["FTS5 (memories_fts)"]
        VEC["memory_embeddings (float32 BLOB)"]
        JSONL[".memwallet/memory.jsonl (Git team sync)"]
    end

    Clients --> CONN
    Clients --> MCP
    Clients --> CLI
    UI --> API
    MCP --> API
    CLI --> API
    CC --> API
    OC --> API
    API --> HOOK
    API --> WAL
    API --> MEM
    API --> SPR
    API --> FRI
    API --> ING
    API --> SEC
    WAL --> DB
    MEM --> DB
    MEM --> FTS
    MEM --> VEC
    SPR --> DB
    FRI --> DB
    ING --> DB
    SEC --> JSONL
```

---

## 4. Mapa de paquetes

### Entrypoint
- `cmd/memwallet`: composición root única (`cli.go`, `main.go`), wiring de repos, servicios, `daemon.Server`, `mcp-serve`, `connect`, `hooks`, `sync {claude,opencode,codex}`, `doctor`, `bench` y `version`.

### Dominio e infraestructura (`internal/`)

| Paquete | Responsabilidad principal |
|---------|---------------------------|
| `internal/bench` | Harness reproducible de KPIs en dos modos: sintético determinista (SQLite temporal) y vivo vía `daemon.Client` (`--from-db`). |
| `internal/buildinfo` | Metadata de compilación (`Version`, `Commit`, `Date`, plataforma) inyectada con `-ldflags`. |
| `internal/claude` | Parser de transcripts JSONL de Claude Code, eventos de herramientas (`events.go`), instalador de hooks `SessionEnd`, `Syncer` con `OnSynced` y `Scanner` de backfill. |
| `internal/codex` | Parser de `~/.codex/sessions/**/rollout-*.jsonl` con delta accounting (`last_token_usage` / deltas de `total_token_usage`), `Syncer` (`codex:<id>`) y `Scanner`. |
| `internal/connect` | Conector MCP universal no destructivo e idempotente (merge JSON `mcpServers` / OpenCode `mcp`, upsert TOML `[mcp_servers.memwallet]` en Go puro, backup `.bak`, `--dry-run`, `DetectAll`, `RenderGenericSnippet`). |
| `internal/daemon` | Servidor HTTP loopback (`/v1/*`), DTOs de contrato (`api.go`), `Client` estricto (`DisallowUnknownFields`), renderizado CLI/envelope y Web UI embebida en `internal/daemon/webui/`. |
| `internal/doctor` | Diagnóstico local sin filtrar secretos: daemon, SQLite, shim OpenCode, hook Claude, variables LLM y clientes MCP (`mcp_clients`). |
| `internal/extractor` | Extracción de lecciones desde episodios de fricción con `redact.Redact` obligatorio antes del LLM y fallback determinista offline. |
| `internal/friction` | Detector estructural de episodios de fricción (4 señales, `FrictionScore`, detección de resolución). |
| `internal/hooks` | Handlers HTTP `/v1/hooks/claude/{session-start,session-end,pre-compact}` activados explícitamente con `--hooks-claude` o `MEMWALLET_HOOKS_CLAUDE=1`. |
| `internal/llm` | Clientes OpenAI-compatible opcionales sobre `net/http` (`NoopClient` y `NoopEmbedder` apagados por defecto; opt-in vía `MEMWALLET_LLM_*` y `MEMWALLET_EMBED_*`). |
| `internal/mcpserver` | Servidor MCP stdio v2 (`go-sdk v1.7.0`): `ServerOptions.Instructions`, `ToolAnnotations`, 7 tools consolidados y `DaemonSupervisor` race-free con detach multi-OS. |
| `internal/memory` | Servicio de memoria con ciclo de vida: decay Ebbinghaus/ACT-R, contradicciones (`supersede`/`history`), búsqueda híbrida RRF (`k=60`) en Go puro y framing anti-poisoning (`guard.go`). |
| `internal/opencode` | Plugin shim embebido (`memwallet-shim.js`, kill switch `MEMWALLET_DISABLED=1`), instalador y `Scanner`/`Syncer` perezoso sobre `opencode.db`. |
| `internal/paths` | Resolución cross-platform Windows/WSL/Linux/macOS de rutas de datos, pricing, settings de Claude y sesiones de Codex (`CODEX_HOME`, `MEMWALLET_CODEX_SESSIONS`). |
| `internal/redact` | Frontera única de redacción determinista de secretos (API keys, tokens, URIs de DB, passwords). |
| `internal/sprint` | Ciclo de vida SCRUM (`start`, `status`, `report`, `close`), burndown de tokens, ahorro estimado por caché y retrospectiva automática. |
| `internal/store` | Apertura SQLite en modo WAL, migraciones embebidas versionadas, normalización de rutas Windows (`NormalizeRootPath`) y repositorios tipados. |
| `internal/syncgit` | Exportación e importación idempotente de memorias estables en `.memwallet/memory.jsonl` con `content_hash` SHA-256 para equipos. |
| `internal/wallet` | Tabla de tarifas histórica config-driven (`pricing.default.yaml` embebido + override local), `Pricer` y normalizadores Anthropic vs OpenAI (`cache_read` / `cache_write` / `cached`). |

---

## 5. Modelo de datos y migraciones SQLite

Todas las migraciones viven embebidas en `internal/store/migrations/` y se aplican de forma secuencial e idempotente al abrir la base de datos (`ADR-0003`).

| Migración | Propósito |
|-----------|-----------|
| `0001_init.sql` | Esquema base: `projects`, `sessions`, `requests`, `memories`. |
| `0002_memories_source_claude.sql` | Amplía procedencia (`source`) de memorias para Claude Code. |
| `0003_sessions_external_id.sql` | Columna `external_id` única para deduplicación idempotente de backfill (`claude:*`, `opencode:*`, `codex:*`). |
| `0004_requests_cache_write_tokens.sql` | Trazabilidad end-to-end de `cache_write_tokens` (prompt caching Anthropic). |
| `0005_fase3_sprints_fts5.sql` | Tablas `sprints` (`idx_sprints_active_project`), columnas de vitalidad/uso y tabla virtual FTS5 `memories_fts` (`unicode61 remove_diacritics 2`). |
| `0006_fase3b_episodes_team.sql` | Tabla `episodes`, `memories.episode_id`, `memories.content_hash` (SHA-256) y soporte de linaje `supersede`/`history` anti-ciclos. |
| `0007_fase5_embeddings.sql` | Tabla `memory_embeddings` almacenando vectores `float32` little-endian en `BLOB` (búsqueda híbrida RRF sin extensiones CGo). |

---

## 6. Flujos críticos

### 6.1 Superficie MCP v2 (7 tools consolidados)

Siguiendo las guías de diseño de herramientas para agentes, `internal/mcpserver` evita inflar el prompt con decenas de micro-tools y expone exactamente **7 tools** con `ServerOptions.Instructions` y `ToolAnnotations` (`OpenWorldHint=false` en todos):

| Tool | Read-Only | Destructive | Propósito |
|------|-----------|-------------|-----------|
| `context` | `true` | — | Recupera contexto cache-aware (`Stable` + `Dynamic`) para `root_path` al iniciar trabajo. |
| `remember` | `false` | `false` | Persiste memoria redactada (`content`, `type`, `scope`, `tags`). |
| `memory_search` | `true` | — | Búsqueda FTS5 BM25 (o híbrida RRF con embeddings) ponderada por vitalidad. |
| `memory_list` | `true` | — | Listado filtrable por `project_id`, `type`, `scope`, `limit`. |
| `memory_evolve` | `false` | `false` | Linaje auditable (`action=history` \| `supersede`) sin borrar historial. |
| `sprint` | `false` | `false` | Gestión SCRUM y burndown (`action=status` \| `start` \| `report` \| `close`). |
| `stats` | `true` | — | Costos, ratio `input:output` y `%` cache hit (`mode=summary` \| `daily`). |

`DaemonSupervisor` garantiza que el daemon loopback esté vivo al ejecutar cada tool call (con *double-checked locking* y *detach* multi-OS), sin bloquear el handshake inicial de MCP.

### 6.2 Ingesta y contabilidad multi-agente

```mermaid
flowchart LR
    CC["Claude Code (hooks + JSONL)"] --> NORM_A["Normalizer Anthropic (input = non-cached + cache_read + cache_write)"]
    OC["OpenCode (shim.mjs + opencode.db)"] --> NORM_O["Normalizer OpenAI (prompt_tokens incluye cached)"]
    CX["Codex CLI (rollout-*.jsonl)"] --> DELTA["Delta accounting (last_token_usage o delta total_token_usage)"]
    DELTA --> NORM_O
    NORM_A --> PRICE["wallet.Pricer (pricing.yaml)"]
    NORM_O --> PRICE
    PRICE --> DB[("SQLite requests + sessions (dedupe external_id)")]
```

- **Anthropic**: `input_tokens` es únicamente el remanente no cacheado; el normalizador suma `cache_read_input_tokens` y `cache_creation_input_tokens` para no subfacturar.
- **OpenAI / Codex / Moonshot / DeepSeek / z.ai**: `prompt_tokens` ya es el total de entrada; `cached_tokens` es un subconjunto. En Codex CLI se usa `last_token_usage` o diferencias consecutivas de `total_token_usage` para impedir doble conteo exponencial.
- **Deduplicación**: `external_id` único (`codex:<id>`, etc.) garantiza que re-ejecutar cualquier `sync` sea 100% idempotente.

### 6.3 Ciclo de vida de memoria

```mermaid
sequenceDiagram
    participant S as Sync / SessionEnd
    participant F as friction.Detector
    participant E as extractor (redact-first)
    participant M as memory.Service
    participant DB as SQLite (FTS5 + BLOB)
    participant A as Agente MCP

    S->>F: OnSynced (tool_use / tool_result)
    F->>E: Episodio resuelto (score >= 2.0)
    E->>E: redact.Redact obligatorio antes de LLM opt-in
    E->>M: Lección candidata + metadata
    M->>DB: ResolveContradictions + Store + Embedding (opcional)
    A->>M: context / memory_search
    M->>DB: FTS5 BM25 + Cosine RRF (k=60) × Vitalidad Ebbinghaus
    M-->>A: XML <memwallet_context data_only="true">
```

Al ejecutar `memwallet sprint close`, la retrospectiva evalúa la vitalidad acumulada: promueve lecciones reforzadas a memoria estable de proyecto y archiva lógicamente ruido efímero.

---

## 7. Seguridad y privacidad

- **Bind loopback exclusivo**: el daemon escucha únicamente en `127.0.0.1` (`ADR-0001`).
- **Redacción obligatoria en frontera única**: `internal/redact` reemplaza claves API (`sk-ant-...`, `ghp_...`, `gho_...`), credenciales en URIs y secretos antes de persistir o de enviar prompts a un LLM opcional.
- **Anti-memory-poisoning (OWASP LLM01)**: `internal/memory/guard.go` envuelve las memorias en `<memwallet_context data_only="true">`, escapa etiquetas de cierre y marca payloads imperativos con `injection_suspect`.
- **Dashboard offline con CSP estricta**: `default-src 'self'`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, cero CDNs ni fuentes externas.
- **Opt-in explícito para IA externa**: sin `MEMWALLET_LLM_URL` ni `MEMWALLET_EMBED_URL`, ningún dato sale de la máquina.
- **Diagnóstico seguro**: `memwallet doctor` nunca imprime valores de claves de entorno (solo `api_key_set=true/false`).

---

## 8. Registro de decisiones (ADRs) y roadmap

Todas las Fases **0 a 6** están completas, verificadas y archivadas bajo `openspec/changes/archive/`.

| ADR | Decisión |
|-----|----------|
| [ADR-0001](docs/adr/0001-daemon-loopback.md) | Daemon HTTP solo en loopback |
| [ADR-0002](docs/adr/0002-sqlite-sin-cgo.md) | SQLite puro Go sin CGo (`modernc.org/sqlite`) |
| [ADR-0003](docs/adr/0003-migraciones-versionadas.md) | Migraciones embebidas versionadas |
| [ADR-0004](docs/adr/0004-esquema-datos-v01.md) | Esquema de datos inicial v0.1 |
| [ADR-0005](docs/adr/0005-pricing-config-driven.md) | Pricing histórico config-driven |
| [ADR-0006](docs/adr/0006-redaccion-secretos.md) | Redacción obligatoria de secretos |
| [ADR-0007](docs/adr/0007-shim-opencode-best-effort.md) | Shim de OpenCode best-effort |
| [ADR-0008](docs/adr/0008-seams-extension-open-closed.md) | Seams de extensión open-closed |
| [ADR-0009](docs/adr/0009-proxy-red-fuera-v01.md) | Proxy de red fuera de v0.1 |
| [ADR-0010](docs/adr/0010-hooks-claude-code-esqueleto.md) | Hooks de Claude Code (esqueleto opt-in) |
| [ADR-0011](docs/adr/0011-cli-consumidor-http.md) | CLI como consumidor puro HTTP `/v1` |
| [ADR-0012](docs/adr/0012-home-windows-wsl.md) | Resolución de rutas Windows/WSL |
| [ADR-0013](docs/adr/0013-hooks-claude-fase2.md) | Hooks de Claude Code (Fase 2) |
| [ADR-0014](docs/adr/0014-sync-claude-backfill.md) | Backfill de transcripts de Claude Code |
| [ADR-0015](docs/adr/0015-cache-write-pricing.md) | Pricing y trazabilidad de `cache_write_tokens` |
| [ADR-0016](docs/adr/0016-opencode-scanner-daemon-lazy.md) | Scanner perezoso de `opencode.db` |
| [ADR-0017](docs/adr/0017-mcp-server-stdio-bridge.md) | Servidor MCP stdio con supervisor |
| [ADR-0018](docs/adr/0018-fase2-hardening-sota.md) | Hardening SOTA (`DaemonSupervisor`, UTF-8, HTTP timeout) |
| [ADR-0019](docs/adr/0019-fase3-cerebro-deterministico.md) | Sprints SCRUM, decay, FTS5 y anti-poisoning |
| [ADR-0020](docs/adr/0020-fase3b-friccion-contradicciones.md) | Fricción (`episodes`), extractor LLM opt-in, contradicciones y sync Git |
| [ADR-0021](docs/adr/0021-fase4-lanzamiento.md) | `buildinfo`, `doctor`, `bench` dual, GoReleaser v2 e instaladores SHA-256 |
| [ADR-0022](docs/adr/0022-fase5-v11-autonoma.md) | Auto-fricción, `stats --daily`, búsqueda híbrida RRF y Web UI embebida |
| [ADR-0023](docs/adr/0023-fase6-mcp-universal.md) | MCP v2 (7 tools), conector universal multi-IA y backfill Codex CLI |
