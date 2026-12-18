# Tasks: fase4-lanzamiento (Fase 4 — Lanzamiento v1.0)

## Phase 1: Build Metadata & Local Diagnostics

- [x] 1.1 Crear `internal/buildinfo/buildinfo.go` y `buildinfo_test.go` (`Version`, `Commit`, `Date`, `Info`, `Get()`, `String()`) (REQ-L1).
- [x] 1.2 Actualizar `internal/daemon/server.go` y `internal/daemon/api.go` para devolver `buildinfo.Version` en `handleHealth` manteniendo intactos los 3 campos de `HealthResponse` (REQ-L1).
- [x] 1.3 Crear `internal/doctor/doctor.go` y `doctor_test.go` verificando daemon, DB, OpenCode shim, Claude hook, env LLM (sin filtrar `MEMWALLET_LLM_API_KEY`) y `MEMWALLET_DISABLED` (REQ-L2).

## Phase 2: Reproducible Evaluation Harness (`internal/bench`)

- [x] 2.1 Implementar `internal/bench/bench.go` con `RunSynthetic` (SQLite temp aislada usando `store`, `memory`, `wallet`, `redact`, `guard`, `sprint`, latencias P50/P95 y cleanup) y `RunLive` (consumiendo `LiveClient` sin SQL directo) (REQ-L3).
- [x] 2.2 Crear `internal/bench/bench_test.go` validando KPIs sintéticos (`cost_reduction_pct >= 30`, `input:output < 40`, `cache_hit_rate > 0.80`, `secret_leaks == 0`, `injection_flagged == true`), `RunLive` con mock y error ante daemon caído (REQ-L3).

## Phase 3: CLI Wiring (`cmd/memwallet`)

- [x] 3.1 Cablear `version`, `doctor [--json]` y `bench [--from-db] [--json]` en `cmd/memwallet/cli.go` y actualizar `usage` (REQ-L1, REQ-L2, REQ-L3).
- [x] 3.2 Agregar tests de integración CLI en `cmd/memwallet/cli_test.go` cubriendo `version`, `doctor` (plain/JSON sin fuga de API key), `bench` sintético (plain/JSON) y `bench --from-db` (daemon activo y caído).

## Phase 4: Release Packaging, Installers, Docs & Verification

- [x] 4.1 Crear `LICENSE` (Apache 2.0), `.goreleaser.yaml` (v2: `CGO_ENABLED=0`, `formats: [tar.gz]`, `format_overrides` `zip` Windows, `sha256` `checksums.txt`) y `.github/workflows/{ci,release}.yml` (REQ-L4).
- [x] 4.2 Crear `scripts/install.sh` y `scripts/install.ps1` con `MEMWALLET_REPO` configurable, verificación SHA-256 obligatoria y modo offline local-archive (REQ-L4).
- [x] 4.3 Probar `scripts/install.ps1` en PowerShell real sobre un zip temporal (caso checksum válido → instala; caso checksum adulterado → exit no-cero y no instala) (REQ-L4).
- [x] 4.4 Crear `README.md` y `docs/adr/0021-fase4-lanzamiento.md`, y actualizar `docs/estado-2026-12-18.md` y `AGENTS.md`.
- [x] 4.5 Ejecutar verificación final: `go test -count=1 ./...`, `go vet ./...`, `GOOS=linux go vet ./...` y `golangci-lint run` (`0 issues`, nunca `go build`).
