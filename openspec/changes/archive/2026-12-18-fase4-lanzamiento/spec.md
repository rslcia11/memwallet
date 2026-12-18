# Specification: fase4-lanzamiento (Fase 4 — Lanzamiento v1.0)

## Purpose

Especifica los requisitos delta para empaquetado reproducible, metadata de versión, diagnóstico local (`doctor`), harness de evaluación dual (`bench`), instaladores verificados por SHA-256 y documentación pública sin romper los contratos `/v1` existentes.

## ADDED Requirements

### Domain 1 — Build Metadata & Version (`buildinfo`)

#### Requirement: REQ-L1 Metadata de versión inyectable sin deriva de contrato
The system MUST expose `Version` (default `"0.1.0"`), `Commit` (default `"dev"`), and `Date` (default `"unknown"`) in `internal/buildinfo` injectable via Go `-ldflags`. `memwallet version` MUST output version, commit, date, and `GOOS/GOARCH`. `GET /v1/health` MUST return `buildinfo.Version` while preserving the exact frozen 3-field `HealthResponse` (`status`, `version`, `db`).

##### Scenario: Default build metadata and health shape
- GIVEN a default binary built without `-ldflags`
- WHEN `memwallet version` and `GET /v1/health` are executed
- THEN `version` reports `"0.1.0"` and `TestContractHealthShape` passes unchanged.

##### Scenario: Overridden release metadata
- GIVEN `buildinfo.Version` is overridden to `"1.0.0"` (via `-ldflags` or test override)
- WHEN `memwallet version` and `GET /v1/health` run
- THEN both report `"1.0.0"`.

---

### Domain 2 — Local Diagnostics (`doctor`)

#### Requirement: REQ-L2 Diagnóstico integral local sin fuga de secretos
The system MUST provide `internal/doctor` and `memwallet doctor [--json]` checking: daemon reachability, SQLite DB file status, OpenCode shim plugin (`memwallet-shim.js`), Claude Code `SessionEnd` hook, LLM configuration (`MEMWALLET_LLM_URL`, `MEMWALLET_LLM_MODEL`, API key presence as boolean only), and `MEMWALLET_DISABLED` kill switch. The command MUST NEVER print `MEMWALLET_LLM_API_KEY`.

##### Scenario: Healthy local environment
- GIVEN daemon reachable, DB present, OpenCode plugin and Claude hook installed, and `MEMWALLET_DISABLED` unset
- WHEN `memwallet doctor` runs
- THEN it exits `0` with `ok` status checks.

##### Scenario: Missing daemon or integrations degrade gracefully
- GIVEN daemon unreachable and integrations missing
- WHEN `memwallet doctor` or `memwallet doctor --json` runs
- THEN it prints actionable `warn` hints (never crashes or panics) and emits valid JSON when `--json` is set.

##### Scenario: API key never leaks
- GIVEN `MEMWALLET_LLM_API_KEY="super-secret-value-123"`
- WHEN `memwallet doctor` and `memwallet doctor --json` run
- THEN output reports key configured status without ever containing `"super-secret-value-123"`.

---

### Domain 3 — Reproducible Evaluation Harness (`bench`)

#### Requirement: REQ-L3 Harness reproducible dual (sintético + vivo)
The system MUST provide `internal/bench` and `memwallet bench [--from-db] [--json]`:
1. **Synthetic mode (default)**: executes an isolated temporary SQLite pipeline using real `store`, `memory`, `wallet`, `redact`, `guard`, and `sprint` packages comparing Baseline vs Managed sessions. It MUST report cost reduction (`>= 30%`), managed `input:output` ratio (`< 40:1`), `cache_hit_rate` (`> 80%`), `secret_leaks == 0`, `injection_flagged == true`, and P50/P95 latencies (`Context`, `Search`), removing its temporary directory on exit.
2. **Live mode (`--from-db`)**: fetches telemetry strictly through `daemon.Client` (`Stats` + `ListMemories`, preserving ADR-0011 — no direct SQL from CLI), computes live KPIs, and runs a zero-leak audit over returned memories using `redact.Redact`.

##### Scenario: Synthetic benchmark passes KPI gates
- GIVEN default `memwallet bench` (plain or `--json`)
- WHEN executed with zero external network dependencies
- THEN all KPI assertions pass (`cost_reduction_pct >= 30`, `managed_input_output_ratio < 40`, `managed_cache_hit_rate > 0.80`, `secret_leaks == 0`, `injection_flagged == true`), returning exit `0`.

##### Scenario: Live benchmark via daemon client
- GIVEN a running daemon with recorded sessions and memories
- WHEN `memwallet bench --from-db --json` runs
- THEN it outputs valid JSON with live token/cost KPIs and `secret_leaks: 0`.

##### Scenario: Live benchmark with daemon unreachable
- GIVEN no daemon listening at `MEMWALLET_URL`
- WHEN `memwallet bench --from-db` runs
- THEN it prints a clear error and exits non-zero (`1`).

---

### Domain 4 — Release Packaging, Verified Installers & Docs (`release`)

#### Requirement: REQ-L4 Empaquetado GoReleaser v2 e instaladores SHA-256
The repository MUST include `.goreleaser.yaml` (GoReleaser v2: `CGO_ENABLED=0`, `formats: [tar.gz]`, `format_overrides` `zip` on Windows, `sha256` `checksums.txt`, `-ldflags` injecting `internal/buildinfo`), `.github/workflows/{ci,release}.yml`, `scripts/install.sh` and `scripts/install.ps1` (configurable `MEMWALLET_REPO`, mandatory SHA-256 verification against `checksums.txt`, and offline local-archive mode), Apache 2.0 `LICENSE`, `README.md`, and `docs/adr/0021-fase4-lanzamiento.md`.

##### Scenario: Installer accepts valid local archive and checksum
- GIVEN a local zip archive and matching SHA-256 entry in `checksums.txt`
- WHEN `scripts/install.ps1 -LocalArchive <zip> -Checksums <checksums.txt> -InstallDir <tmp>` runs
- THEN the binary is extracted into `<tmp>` with exit `0`.

##### Scenario: Installer rejects tampered archive
- GIVEN a local zip archive whose SHA-256 does NOT match `checksums.txt`
- WHEN `scripts/install.ps1 -LocalArchive <zip> -Checksums <checksums.txt> -InstallDir <tmp>` runs
- THEN it exits non-zero and does NOT install the binary into `<tmp>`.
