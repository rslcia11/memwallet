# ADR-0022: Fase 5 (v1.1) — Auto-Fricción, Stats Diarios, Búsqueda Híbrida RRF y Web UI Embebida

- **Estado**: Aceptado (2026-12-18)
- **Contexto**: Tras completar y probar en vivo Fases 0–4 (`58d38b9`), el dogfooding real (`14.522` requests, `2` memorias manuales, `kadapa-connect` duplicado por rutas Windows, `299.9:1` I/O) evidenció 4 palancas clave para igualar y superar a `claude-mem`, `agentmemory`/`Mem0` y `ccusage`: captura automática de fricción, métricas diarias estilo `ccusage` + normalización de rutas Windows, búsqueda híbrida vectorial y visor web local.

## Decisiones

1. **Auto-captura fail-soft de fricción (`internal/claude/sync.go`, `cmd/memwallet/cli.go`)**:
   - `claude.SyncDeps` expone un callback opcional `OnSynced(ctx, SyncedSessionInfo)` ejecutado tras cerrar la sesión sincronizada, envuelto con `recover()` y log de errores para preservar siempre el contrato fail-soft (`204` en hooks).
   - `buildAutoFrictionHook` solo persiste episodios cuando `Detected && Resolved && FrictionScore >= 2.0`, evitando ruido en sesiones limpias o interrumpidas, y extrae lecciones redactadas en frontera vía `extractor.Service` + `memory.Service.SaveMemoryAndResolve`.

2. **Normalización de rutas Windows + Stats diarios (`internal/store/paths_norm.go`, `repos_stats.go`, `repos_projects.go`, `repos_sessions.go`)**:
   - `store.NormalizeRootPath` unifica letra de unidad a mayúscula y `/` → `\` únicamente en rutas estilo Windows (`^[A-Za-z]:[\\/]`), dejando intacta la sensibilidad a mayúsculas de rutas Unix/WSL.
   - `ProjectRepo` y `SessionRepo` resuelven variantes históricas Windows vía `LOWER(REPLACE(root_path, '/', '\')) = LOWER(?)`.
   - `GET /v1/stats/daily`, `GET /v1/projects` y `memwallet stats --daily [--days N]` se agregan de forma aditiva preservando intacto el `StatsResponse` congelado.

3. **Búsqueda híbrida en Go puro sin CGo (`0007_fase5_embeddings.sql`, `internal/llm/embeddings.go`, `internal/memory/hybrid.go`)**:
   - `modernc.org/sqlite v1.54.0` es puro Go y no incluye `sqlite-vec` (C). En lugar de introducir CGo y romper los 6 targets de GoReleaser, `memory_embeddings` guarda vectores `float32` little-endian en `BLOB` y `internal/memory` calcula similitud coseno exacta + **Reciprocal Rank Fusion (`k=60`) × vitalidad** en Go puro.
   - `llm.EmbedderFromEnv` mantiene `NoopEmbedder` apagado por defecto; opt-in vía `MEMWALLET_EMBED_URL`, `MEMWALLET_EMBED_MODEL` y `MEMWALLET_EMBED_API_KEY`. Ante ausencia o fallo del endpoint de embeddings, `Search` degrada silenciosamente a FTS5 BM25.

4. **Dashboard local embebido (`internal/daemon/webui/`)**:
   - Single-file `index.html` servido en `GET /{$}` vía `go:embed` sobre loopback `127.0.0.1:4141/`, con CSP estricta (`default-src 'self'`), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, gráfico SVG diario, burndown de sprint activo, búsqueda híbrida con linaje `/history` y episodios de fricción.
   - Cero Node, cero Vite, cero CDN y manipulación DOM segura (`createElement`/`textContent`, sin `innerHTML` con datos del servidor).

## Consecuencias

- `memwallet` mantiene `CGO_ENABLED=0`, cero dependencias nuevas y todos los contratos `/v1` congelados intactos.
- Al iniciar `memwallet daemon`, cualquier sesión de Claude Code con fricción resuelta genera conocimiento útil automáticamente y el usuario dispone de métricas diarias y visor web en `http://127.0.0.1:4141/`.
