# Tasks: fase5-v11-autonoma (v1.1 — Auto-Brain, Hybrid RRF, Daily Stats & Web UI)

## Phase 1: Schema, Path Normalization, Daily Stats & Embeddings Repo (`internal/store`)

- [x] 1.1 Crear `internal/store/migrations/0007_fase5_embeddings.sql` (`memory_embeddings`) y actualizar `internal/store/migrations_test.go` a versión 7 (REQ-H1).
- [x] 1.2 Crear `internal/store/paths_norm.go` (`NormalizeRootPath`) y aplicarlo en `repos_projects.go` y `repos_sessions.go` + agregar `ProjectRepo.ListProjects` (REQ-D1).
- [x] 1.3 Agregar `DailyStat`, `DailyStatsQuery` y `StatsRepo.DailyStats` en `internal/store/models.go` y `repos_stats.go` (REQ-D1).
- [x] 1.4 Crear `internal/store/repos_embeddings.go` (`EncodeVector`, `DecodeVector`, `UpsertEmbedding`, `ListEmbeddingsByProject`) y tests en `internal/store/fase5_test.go` (REQ-D1, REQ-H1).

## Phase 2: Pure-Go Hybrid Search (`internal/llm`, `internal/memory`)

- [x] 2.1 Crear `internal/llm/embeddings.go` (`EmbeddingClient`, `NoopEmbedder`, `OpenAIEmbedClient`, `EmbedderFromEnv`) + `embeddings_test.go` con `httptest.Server` (REQ-H1).
- [x] 2.2 Crear `internal/memory/hybrid.go` (`EmbeddingRepo`, `CosineSimilarity`, `FuseRRF`), conectar `WithEmbedder` en `service.go` (embed best-effort redactado en `SaveMemory` + fusión RRF en `Search` con fallback a FTS5) + `hybrid_test.go` (REQ-H1).

## Phase 3: Auto-Capture Friction (`internal/claude`, `cmd/memwallet`)

- [x] 3.1 Agregar `SyncedSessionInfo` y callback opcional `OnSynced` fail-soft en `internal/claude/sync.go` + tests en `sync_test.go` (REQ-A1).
- [x] 3.2 Implementar helper `buildAutoFrictionHook` en `cmd/memwallet/cli.go` (solo `Detected && Resolved && FrictionScore >= 2.0`, guarda episodio + lección redactada) y tests de integración (REQ-A1).

## Phase 4: Daemon API, CLI Daily Stats & Embedded Web UI

- [x] 4.1 Agregar `GET /v1/stats/daily` y `GET /v1/projects` en `internal/daemon/{interfaces,api,client,render}.go` preservando `StatsResponse` congelado (REQ-D1).
- [x] 4.2 Crear `internal/daemon/webui/index.html` single-file (`go:embed`, SVG chart diario, sprint activo, búsqueda híbrida + linaje, episodios, cero CDN, DOM seguro) y servirlo en `GET /{$}` con CSP, `X-Frame-Options: DENY` y `X-Content-Type-Options: nosniff` (REQ-U1).
- [x] 4.3 Agregar `internal/daemon/fase5_test.go` probando `/v1/stats/daily`, `/v1/projects`, `GET /` (headers, CSP, sin URLs externas) y `contract_test.go` intacto.
- [x] 4.4 Agregar `--daily` y `--days` a `cmdStats` en `cmd/memwallet/cli.go`, wirear `EmbedderFromEnv` en `runDaemon`, y cubrir con tests en `cmd/memwallet/cli_test.go`.

## Phase 5: Docs & Full Verification

- [x] 5.1 Crear `docs/adr/0022-fase5-v11-autonoma.md` y actualizar `README.md`, `docs/estado-2026-12-18.md` y `AGENTS.md`.
- [x] 5.2 Ejecutar verificación completa: `go test -count=1 ./...`, `go vet ./...`, `$env:GOOS='linux'; go vet ./...`, `golangci-lint run` (`0 issues`, nunca `go build`).
