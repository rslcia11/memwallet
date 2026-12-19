## Exploration: fase5-v11-autonoma (v1.1 — Auto-Brain, Hybrid RRF, Daily Stats & Web UI)

### Current State
- `memwallet` tiene Fases 0–4 completas y archivadas (`58d38b9`), 19/19 paquetes Go 1.26.1 pasando (`CGO_ENABLED=0`, `0 issues` en `golangci-lint`).
- Dogfooding real sobre copia de `memwallet.db` (`2.02 MB`, `14.522` requests, `67` sesiones, `$6,889.37` costo equivalente API, ratio `299.9:1`, `99.9%` cache hit) reveló 4 oportunidades de alto impacto:
  1. **Solo `2` memorias guardadas**: la detección de fricción (`friction analyze`) hoy es manual; `internal/claude/sync.go` (`Syncer.SyncSession`) no dispara análisis automático al terminar sesión.
  2. **Proyecto duplicado `kadapa-connect`**: `projects.root_path` es case-sensitive en SQLite (`internal/store/repos_sessions.go:51`, `repos_projects.go:73`), fragmentando rutas Windows cuando cambia la letra de unidad (`c:\` vs `C:\`) o separadores (`/` vs `\`).
  3. **Solo agregados totales / sesión / proyecto**: `internal/store/repos_stats.go` no expone cortes diarios estilo `ccusage` (`--daily`).
  4. **Solo FTS5 BM25 y solo CLI**: `go.mod` usa `modernc.org/sqlite v1.54.0` puro Go (no incluye `sqlite-vec` C); y el daemon `127.0.0.1:4141` solo sirve `/v1/*` sin dashboard visual local.

### Affected Areas
- `internal/store/` — migración `0007_fase5_embeddings.sql` (`memory_embeddings`), `NormalizeRootPath`, `DailyStats`, `ListProjects`, `EmbeddingRepo`.
- `internal/llm/` — `EmbeddingClient` (`NoopEmbedder` OFF por defecto, `OpenAIEmbedClient` sobre `net/http`, `EmbedderFromEnv`).
- `internal/memory/` — `WithEmbedder`, `CosineSimilarity`, `FuseRRF` (`k=60`) × vitalidad, degradación limpia a FTS5.
- `internal/claude/sync.go` + `cmd/memwallet/cli.go` — hook opcional `OnSynced` para auto-captura de episodios `Resolved && FrictionScore >= 2.0` + lección redactada fail-soft.
- `internal/daemon/` — rutas aditivas `GET /v1/stats/daily`, `GET /v1/projects`, y dashboard embebido `go:embed` en `GET /` (`internal/daemon/webui/index.html`) con CSP estricta y headers de seguridad.
- `cmd/memwallet/cli.go` — flag `stats --daily [--days N]` + wiring de `OnSynced` y `EmbedderFromEnv`.

### Approaches
1. **Option A — 100% Go puro, cero deps nuevas, aditivo (Recomendada)**
   - Embeddings `float32` little-endian en `BLOB` (`memory_embeddings`) + coseno exacto + RRF en Go puro.
   - `OnSynced` callback opcional en `claude.SyncDeps` (sin ciclos de import, mantiene `204` fail-soft).
   - Rutas aditivas `/v1/stats/daily` y `/v1/projects` preservando DTOs congelados (`contract_test.go`).
   - Dashboard single-file HTML/CSS/JS embebido con `go:embed` (cero Node/Vite/CDN, funciona offline).
   - Pros: mantiene `CGO_ENABLED=0` en los 6 targets de GoReleaser, `< 1 ms` en `< 10k` memorias/proyecto, `< 20 KB` de UI, 100% offline-first.
   - Cons: coseno exacto es lineal O(N) por proyecto (totalmente despreciable hasta ~20k memorias por proyecto).
   - Effort: Medium.

2. **Option B — `sqlite-vec` (CGo) + frontend React/Vite**
   - Pros: índice vectorial ANN y ecosistema React.
   - Cons: rompe `CGO_ENABLED=0` y el pipeline GoReleaser multi-SO, agrega Node/npm/bundle al repo y contradice `AGENTS.md`.
   - Effort: High.

### Recommendation
**Option A** — cierra las 4 brechas competitivas frente a `claude-mem`, `agentmemory`/`Mem0` y `ccusage` sin sacrificar un solo principio de arquitectura (`CGO_ENABLED=0`, local-first, binario único, contratos `/v1` congelados).

### Risks
- Ruido por auto-captura de fricción → filtrar estrictamente `Detected && Resolved && FrictionScore >= 2.0`.
- Regresión en rutas Unix → `NormalizeRootPath` solo normaliza letra de unidad y backslashes en rutas estilo Windows (`^[A-Za-z]:[\\/]`).
- Seguridad del Web UI en `127.0.0.1` → CSP `default-src 'self'`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `textContent` / escape HTML estricto (sin `innerHTML` con datos sin escapar).
- Deriva de `StatsResponse` → `/v1/stats/daily` y `/v1/projects` son endpoints nuevos; `/v1/stats` no cambia.

### Ready for Proposal
Yes — listo para ejecutar en un único cambio cohesivo `fase5-v11-autonoma` antes del dogfooding en sprints reales.
