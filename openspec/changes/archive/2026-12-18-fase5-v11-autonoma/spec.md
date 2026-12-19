# Specification: fase5-v11-autonoma (v1.1 — Auto-Brain, Hybrid RRF, Daily Stats & Web UI)

## Purpose

Especifica los requisitos delta para captura automática de fricción, métricas diarias estilo `ccusage` con normalización de rutas Windows, búsqueda híbrida FTS5 + embeddings con RRF en Go puro, y dashboard web local embebido (`go:embed`).

## ADDED Requirements

### Domain 1 — Auto-Capture Friction (`auto-friction`)

#### Requirement: REQ-A1 Auto-captura fail-soft de fricción en SessionEnd y sync claude
`claude.SyncDeps` MUST expose an optional `OnSynced` callback invoked after persisting a synced session. When wired in `cmd/memwallet`, the callback MUST parse tool events via `claude.ParseToolEvents`, run `friction.Detector.Analyze`, and ONLY when `Detected && Resolved && FrictionScore >= 2.0`, persist the episode and run redacted lesson extraction (`SaveMemoryAndResolve`). Errors MUST be logged and swallowed so hooks ALWAYS remain fail-soft (`204`).

##### Scenario: Transcript with resolved friction auto-creates episode and redacted lesson
- GIVEN a Claude JSONL transcript with 2+ identical tool errors followed by an edit and clean pass
- WHEN `SyncSession` completes
- THEN `OnSynced` fires once, persists one `episodes` row (`resolved=true`), and saves one redacted `lesson` memory linked via `episode_id`.

##### Scenario: Clean or unresolved transcript creates zero episodes
- GIVEN a clean session transcript (no friction) or an unresolved episode
- WHEN `SyncSession` completes
- THEN zero episodes and zero automatic memories are created.

##### Scenario: Callback error never breaks sync or hook
- GIVEN an `OnSynced` callback that fails or panics/errors softly
- WHEN `SyncSession` runs
- THEN `SyncSession` still succeeds and the HTTP hook returns `204`.

---

### Domain 2 — Daily Stats & Windows Path Normalization (`daily-stats`)

#### Requirement: REQ-D1 Reportes diarios y canonicalización de rutas Windows
The system MUST provide `store.NormalizeRootPath(raw string) string` unifying Windows drive letter casing (`c:\repo` == `C:\repo`) and slash direction (`C:/repo/` == `C:\repo`) while preserving Unix paths unchanged. `SessionRepo.CreateSession` and `ProjectRepo` lookups/upserts MUST normalize `root_path`. The system MUST expose additive `GET /v1/stats/daily?days=N&project_id=` and `GET /v1/projects`, plus `memwallet stats --daily [--days N]`, returning `date`, `requests`, `input_tokens`, `output_tokens`, `cached_tokens`, `cache_write_tokens`, `cost_usd`, `cache_hit_rate`, and `io_ratio` WITHOUT modifying frozen `StatsResponse`.

##### Scenario: Windows path variants resolve to one project
- GIVEN sessions created with `c:/Users/Dev/kadapa-connect/` and `C:\Users\Dev\kadapa-connect`
- WHEN persisted through `SessionRepo` or `ProjectRepo`
- THEN both map to the exact same `project_id` with zero duplicate project entries.

##### Scenario: Daily stats API and CLI return chronological rollup
- GIVEN requests spanning multiple UTC dates
- WHEN `GET /v1/stats/daily?days=30` and `memwallet stats --daily --days 30` run
- THEN daily buckets are returned ordered by date with accurate `cost_usd`, `cache_hit_rate`, and `io_ratio`, while `GET /v1/stats` passes `contract_test.go` unchanged.

---

### Domain 3 — Pure-Go Hybrid Search (`hybrid-search`)

#### Requirement: REQ-H1 Embeddings BLOB + similitud coseno + fusión RRF
Migration `0007_fase5_embeddings.sql` MUST add `memory_embeddings(memory_id PRIMARY KEY REFERENCES memories(id) ON DELETE CASCADE, model TEXT, dims INTEGER, vector BLOB, created_at TEXT)` without CGo. `internal/llm` MUST expose `EmbeddingClient` (`NoopEmbedder` OFF by default, opt-in via `MEMWALLET_EMBED_URL` + `MEMWALLET_EMBED_MODEL` + optional `MEMWALLET_EMBED_API_KEY`). When enabled, `memory.Service.SaveMemory` MUST compute and store the redacted content's embedding best-effort, and `memory.Service.Search` MUST fuse FTS5 BM25 ranking and exact cosine similarity via Reciprocal Rank Fusion (`k=60`) weighted by `vitality`. When disabled or failing, `Search` MUST degrade cleanly to FTS5.

##### Scenario: Semantic hit surfaced via hybrid RRF when FTS5 misses
- GIVEN an enabled `EmbeddingClient` (stub in test) and stored memory `"configurar JWT en middleware HTTP"` whose vector matches query `"autenticación API"`
- WHEN `Search("autenticación API")` executes
- THEN hybrid RRF returns the semantically matching memory with `score > 0`.

##### Scenario: Disabled or failing embedder degrades cleanly to FTS5
- GIVEN `NoopEmbedder` (default) or an embedder returning HTTP 500
- WHEN `SaveMemory` and `Search` execute
- THEN both succeed without error using FTS5 BM25 × vitality.

---

### Domain 4 — Embedded Local Web UI (`webui`)

#### Requirement: REQ-U1 Dashboard local embebido offline-first
The daemon MUST serve a self-contained single-file HTML/CSS/JS dashboard embedded via `go:embed` at `GET /` on loopback (`127.0.0.1:4141`), with headers `Content-Security-Policy: default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'`, `X-Frame-Options: DENY`, and `X-Content-Type-Options: nosniff`. The dashboard MUST render KPI totals, an inline SVG daily cost chart, active sprint burndown, project filter, hybrid memory search with history lineage, and friction episodes using zero external CDNs and safe DOM escaping (`textContent`).

##### Scenario: Dashboard serves with strict security headers and zero external assets
- GIVEN the daemon running on loopback
- WHEN `GET /` is requested
- THEN it responds `200 OK` with `text/html; charset=utf-8`, the required CSP/`X-Frame-Options`/`X-Content-Type-Options` headers, and HTML referencing zero `http://`/`https://` external CDNs or scripts.
