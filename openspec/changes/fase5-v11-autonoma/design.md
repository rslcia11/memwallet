# Design: fase5-v11-autonoma (v1.1 — Auto-Brain, Hybrid RRF, Daily Stats & Web UI)

## Technical Approach

Extensión 100% Go stdlib (`CGO_ENABLED=0`, cero deps nuevas) preservando los contratos `/v1` congelados y la arquitectura limpia de `memwallet`:
1. **Store (`0007`)**: nueva tabla `memory_embeddings` (`float32` little-endian `BLOB`) + `NormalizeRootPath` + `DailyStats` + `ListProjects` + `EmbeddingRepo`.
2. **Hybrid Search (`llm` + `memory`)**: `EmbeddingClient` OpenAI-compatible (`/embeddings` vía `net/http`) + `NoopEmbedder` por defecto + coseno exacto + RRF (`k=60`) × vitalidad.
3. **Auto-Friction (`claude` + `cmd/memwallet`)**: callback opcional `OnSynced` en `claude.SyncDeps` para evitar ciclos de import entre `claude`, `extractor`, `memory` y `store`.
4. **API + CLI + Web UI (`daemon` + `webui` + `cmd/memwallet`)**: endpoints aditivos `GET /v1/stats/daily` y `GET /v1/projects`, CLI `stats --daily [--days N]`, y dashboard single-file embebido con `go:embed` servido en `GET /`.

## Architecture Decisions

| Decision | Choice | Alternatives | Rationale |
|----------|--------|--------------|-----------|
| Almacén vectorial | `float32` LE `BLOB` en SQLite + coseno exacto + RRF en Go puro | `sqlite-vec` (CGo) | Preserva `CGO_ENABLED=0` en los 6 targets GoReleaser; `<1 ms` hasta ~10k memorias/proyecto |
| Fusión de ranking | Reciprocal Rank Fusion (`1 / (60 + rank)`) × `(0.2 + 0.8*vitality)` | Suma lineal de BM25 + coseno | BM25 y coseno tienen escalas incompatibles; RRF es estable sin calibrar hiperparámetros |
| Auto-captura fricción | Callback opcional `OnSynced` en `claude.SyncDeps` | Importar `extractor`/`memory` en `claude` | Evita acoplamiento/ciclos y mantiene `Syncer` testeable aislado y fail-soft (`204`) |
| Rutas Windows | `NormalizeRootPath` aplicado en `SessionRepo` y `ProjectRepo` | `COLLATE NOCASE` global en SQLite | No rompe case-sensitivity en Linux/WSL y unifica `c:/foo/` con `C:\foo` |
| Web UI | Single-file `internal/daemon/webui/index.html` con `go:embed` | React/Vite/Tailwind/CDN | Cero build JS, cero deps npm, 100% offline, instantáneo en `127.0.0.1:4141/` |

## Data Flow

```
  Claude SessionEnd / sync claude
    └──► claude.Syncer.SyncSession ──► OnSynced(ctx, SyncedSessionInfo)
                                          └──► claude.ParseToolEvents
                                          └──► friction.Detector (Resolved && Score >= 2.0)
                                          └──► store.EpisodeRepo.SaveEpisode
                                          └──► extractor.Extract (redact-first)
                                          └──► memory.Service.SaveMemoryAndResolve (+ best-effort Embed)

  CLI: memwallet stats --daily [--days N] ──► GET /v1/stats/daily ──► store.StatsRepo.DailyStats
  Browser: GET http://127.0.0.1:4141/     ──► go:embed webui/index.html ──► fetch('/v1/...')
  Search:  memory.Service.Search          ──► FTS5 BM25 + Cosine(BLOB) ──► RRF(k=60) × Vitality
```

## File Changes

| File | Action | Description |
|------|--------|-------------|
| `internal/store/migrations/0007_fase5_embeddings.sql` | Create | Tabla `memory_embeddings` (`memory_id PK`, `model`, `dims`, `vector BLOB`, `created_at`) |
| `internal/store/paths_norm.go` | Create | `NormalizeRootPath(raw string) string` (Windows drive upper + `\`, Unix intacto) |
| `internal/store/repos_projects.go`, `repos_sessions.go` | Modify | Aplicar `NormalizeRootPath` + `ListProjects` |
| `internal/store/repos_stats.go`, `models.go` | Modify | `DailyStat`, `DailyStatsQuery`, `DailyStats` |
| `internal/store/repos_embeddings.go` | Create | `EmbeddingRepo` (`UpsertEmbedding`, `ListEmbeddingsByProject`) + helpers `EncodeVector`/`DecodeVector` |
| `internal/store/migrations_test.go`, `fase5_test.go` | Modify/Create | Tests migración `0007`, `NormalizeRootPath`, `DailyStats`, `ListProjects`, `EmbeddingRepo` |
| `internal/llm/embeddings.go`, `embeddings_test.go` | Create | `EmbeddingClient`, `NoopEmbedder`, `OpenAIEmbedClient`, `EmbedderFromEnv` |
| `internal/memory/hybrid.go`, `hybrid_test.go`, `service.go` | Create/Mod | `EmbeddingRepo` opcional, `WithEmbedder`, `CosineSimilarity`, `FuseRRF`, hybrid `Search` |
| `internal/claude/sync.go`, `sync_test.go` | Modify | `SyncedSessionInfo` + callback opcional `OnSynced` fail-soft |
| `internal/daemon/interfaces.go`, `server.go`, `api.go`, `client.go`, `render.go` | Modify | `GET /v1/stats/daily`, `GET /v1/projects`, `GET /` (Web UI) + `RenderDailyStats` |
| `internal/daemon/webui/index.html` | Create | Dashboard offline single-file (`go:embed`, SVG chart, safe DOM) |
| `internal/daemon/fase5_test.go` | Create | Tests `/v1/stats/daily`, `/v1/projects`, `GET /` headers & CSP |
| `cmd/memwallet/cli.go`, `cli_test.go` | Modify | Wiring `OnSynced` + `EmbedderFromEnv` + `stats --daily [--days N]` + tests |
| `docs/adr/0022-fase5-v11-autonoma.md`, `README.md`, `docs/estado-2026-12-18.md`, `AGENTS.md` | Create/Mod | Documentación y ADR-0022 |

## Interfaces / Contracts

- **`store.NormalizeRootPath(raw string) string`**: normaliza letra de unidad a mayúscula y `/` → `\` solo cuando `raw` matchea ruta Windows (`^[A-Za-z]:[\\/]`), recorta trailing slash (salvo `C:\`).
- **`llm.EmbeddingClient`**:
  ```go
  type EmbeddingClient interface {
      Enabled() bool
      Model() string
      Embed(ctx context.Context, text string) ([]float32, error)
  }
  ```
- **`claude.SyncedSessionInfo`**:
  ```go
  type SyncedSessionInfo struct {
      SessionID      int64
      ProjectID      int64
      ProjectName    string
      Cwd            string
      TranscriptPath string
  }
  ```
- **Endpoints nuevos**:
  - `GET /v1/stats/daily?days=30&project_id=` → `DailyStatsResponse{Days []DailyStatView, TotalDays int}`
  - `GET /v1/projects` → `ListProjectsResponse{Projects []ProjectResponse, Total int}`
  - `GET /` → `text/html; charset=utf-8` (CSP estricta, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`)

## Testing Strategy

| Layer | What to Test | Approach |
|-------|--------------|----------|
| Store | `0007` upgrade, `NormalizeRootPath` (Win/Unix), `DailyStats`, `ListProjects`, `EncodeVector`/`DecodeVector`, `EmbeddingRepo` | SQLite temp file + table-driven |
| LLM / Memory | `OpenAIEmbedClient` (`httptest.Server`), `NoopEmbedder`, `CosineSimilarity`, `FuseRRF`, hybrid hit & HTTP-500 fallback to FTS5 | Unit + real SQLite |
| Auto-Friction | `OnSynced` dispara con fricción resuelta (`>=2.0`), ignora limpia/no resuelta, fail-soft ante error | Real `Syncer` + store temp |
| Daemon / Web UI / CLI | `/v1/stats/daily`, `/v1/projects`, `GET /` headers/CSP/sin CDN, `stats --daily --days N` | Daemon efímero real |

## Migration / Rollout

Migración aditiva `0007_fase5_embeddings.sql` (solo crea `memory_embeddings`). No modifica tablas existentes ni DTOs congelados en `contract_test.go`.
