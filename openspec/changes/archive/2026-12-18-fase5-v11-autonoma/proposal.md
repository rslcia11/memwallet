# Proposal: fase5-v11-autonoma (v1.1 — Auto-Brain, Hybrid RRF, Daily Stats & Web UI)

## Intent
Cerrar las 4 brechas competitivas detectadas frente a `claude-mem`, `agentmemory`/`Mem0` y `ccusage` para que el founder pueda hacer dogfooding real en proyectos activos: hoy `friction analyze` es manual (solo `2` memorias en `14.522` requests), `kadapa-connect` se duplica por rutas Windows, no hay `stats --daily`, no hay búsqueda híbrida vectorial y no existe dashboard visual local.

## Scope

### In Scope
1. **Auto-captura de fricción**: callback opcional `OnSynced` en `claude.Syncer` (`SessionEnd` y `sync claude`) que persiste episodios solo cuando `Detected && Resolved && FrictionScore >= 2.0` y extrae lecciones redactadas fail-soft.
2. **Stats diarios estilo `ccusage` + normalización de rutas Windows**: `NormalizeRootPath`, `ListProjects`, `DailyStats` (`GET /v1/stats/daily`, `GET /v1/projects`) y `memwallet stats --daily [--days N]` sin tocar `StatsResponse`.
3. **Búsqueda híbrida en Go puro (FTS5 + embeddings + RRF)**: migración `0007_fase5_embeddings.sql` (`memory_embeddings` `float32` BLOB), `llm.EmbeddingClient` (`NoopEmbedder` OFF por defecto, opt-in `MEMWALLET_EMBED_*`), similitud coseno + RRF (`k=60`) × vitalidad, degradando a FTS5 si está apagado o falla.
4. **Web UI local embebida (`go:embed`)**: dashboard single-file en `http://127.0.0.1:4141/` con KPIs, gráfico SVG diario, sprint activo, búsqueda híbrida + linaje de memorias y episodios de fricción (cero CDN/Node, CSP estricta).

### Out of Scope
- Proxy HTTP/SSE passthrough (v2).
- Cloud sync o autenticación remota (el daemon sigue solo en `127.0.0.1`).
- Extensiones CGo (`sqlite-vec`) o build frontend Node/Vite.

## Approach
**Opción A** de `exploration.md`: 100% Go stdlib (`CGO_ENABLED=0`), cero dependencias nuevas, contratos `/v1` congelados intactos.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/store/` | Modified | Migración `0007`, `NormalizeRootPath`, `DailyStats`, `ListProjects`, `EmbeddingRepo` |
| `internal/llm/` | Modified | `EmbeddingClient`, `NoopEmbedder`, `OpenAIEmbedClient`, `EmbedderFromEnv` |
| `internal/memory/` | Modified | `WithEmbedder`, coseno, fusión RRF × vitalidad |
| `internal/claude/sync.go` | Modified | Hook opcional `OnSynced` fail-soft |
| `internal/daemon/` + `webui/` | New/Mod | `/v1/stats/daily`, `/v1/projects`, dashboard `go:embed` en `GET /` |
| `cmd/memwallet/cli.go` | Modified | `stats --daily [--days N]` + wiring `OnSynced` y `EmbedderFromEnv` |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| Ruido por episodios automáticos | Med | Exigir `Resolved && FrictionScore >= 2.0` |
| XSS en dashboard con memorias untrusted | Med | `textContent`/escape + CSP `default-src 'self'` |
| Regresión `StatsResponse` | Low | Endpoints aditivos nuevos; `contract_test.go` intacto |
| Fragmentación rutas Unix | Low | Normalización acotada a patrón `^[A-Za-z]:[\\/]` |

## Rollback Plan
Revertir el commit de `fase5-v11-autonoma` (migración `0007` es aditiva con tabla nueva `memory_embeddings`; no altera tablas previas).

## Success Criteria
- [ ] `SessionEnd`/`sync claude` auto-captura episodios resueltos sin romper nunca el `204`.
- [ ] `stats --daily` y `NormalizeRootPath` unifican rutas Windows y reportan costo diario.
- [ ] Búsqueda híbrida RRF funciona con fake embedder y degrada limpia a FTS5 con `NoopEmbedder`.
- [ ] `GET /` sirve dashboard offline con CSP y `19/19`+ paquetes verdes + `0` lint issues.
