# Design: fase4-lanzamiento (Fase 4 — Lanzamiento v1.0)

## Technical Approach

Implementación 100% Go stdlib + YAML/scripts declarativos (cero dependencias nuevas, cero CGo), manteniendo la arquitectura limpia de `memwallet` (`ADR-0011`: el CLI nunca toca SQL directo) y dejando cada entregable verificable localmente sin depender aún de un remote en GitHub.

## Architecture Decisions

| Decision | Choice | Alternatives | Rationale |
|----------|--------|--------------|-----------|
| Metadata de versión | `internal/buildinfo` (`Version`, `Commit`, `Date`) por `-ldflags` | `const version` hardcodeado en `daemon/server.go` | Fuente única para `memwallet version` y `GET /v1/health` sin romper `HealthResponse` |
| Diagnóstico local | `internal/doctor` con `Deps` inyectables (`Health`, `Getenv`, `Stat`, rutas) | Checks cableados dentro de `cmd/memwallet/cli.go` | Tests unitarios puros sin depender del estado real del filesystem o red del host |
| Harness de benchmark | `internal/bench` dual: fixture temporal aislada (real store/memory/wallet/redact/guard/sprint) + `--from-db` vía `daemon.Client` | Solo synthetic fixture o CLI leyendo SQLite directo | Reproducible por cualquiera en CI y respeta ADR-0011 al auditar datos reales |
| Release automation | GoReleaser v2 (`formats: [tar.gz]`, `format_overrides` `zip` Windows, `checksum` `sha256`) | GoReleaser v1 (`format:`) o scripts ad-hoc | Verificado vía Context7; evita sintaxis deprecada y genera checksums reproducibles |
| Instaladores multi-SO | `scripts/install.sh` + `scripts/install.ps1` con `MEMWALLET_REPO` configurable, SHA-256 obligatorio y modo `-LocalArchive`/`--local-archive` | Descarga directa sin checksum | Mitiga riesgo supply-chain de `curl\|sh` / `irm\|iex` y permite pruebas offline reales |

## Data Flow

```
  CLI: memwallet version ──► internal/buildinfo (Version/Commit/Date + GOOS/GOARCH)
                                      │
  daemon GET /v1/health ──────────────┘ (HealthResponse 3 campos congelados)

  CLI: memwallet doctor  ──► internal/doctor (daemon.Health + paths + hooks/shim + env seguro)

  CLI: memwallet bench
    ├── (default)  ──► internal/bench.RunSynthetic (temp SQLite: store+memory+wallet+redact+guard+sprint)
    └── (--from-db)──► internal/bench.RunLive (daemon.Client Stats + ListMemories + redact audit)

  Tag v* ──► .github/workflows/release.yml ──► GoReleaser v2 (CGO_ENABLED=0)
                                                 └── archives (.tar.gz / .zip) + checksums.txt
                                                       └── scripts/install.{sh,ps1} (SHA-256 check)
```

## File Changes

| File | Action | Description |
|------|--------|-------------|
| `internal/buildinfo/buildinfo.go`, `buildinfo_test.go` | Create | `Version`, `Commit`, `Date`, `Info`, `Get()`, `String()` |
| `internal/daemon/server.go` | Modify | Usar `buildinfo.Version` en `handleHealth` (3 campos intactos) |
| `internal/doctor/doctor.go`, `doctor_test.go` | Create | Checks estructurados (`Check`, `Report`, `Deps`, `Run`, `Render`) sin exponer API keys |
| `internal/bench/bench.go`, `bench_test.go` | Create | `RunSynthetic` (temp SQLite real) + `RunLive` (`LiveClient` interfaz) + `RenderSynthetic`/`RenderLive` |
| `cmd/memwallet/cli.go`, `cli_test.go` | Modify | Subcomandos `version`, `doctor [--json]`, `bench [--from-db] [--json]` + tests |
| `.goreleaser.yaml` | Create | Config GoReleaser v2 (`CGO_ENABLED=0`, `formats`, `format_overrides`, `checksum` `sha256`) |
| `.github/workflows/ci.yml`, `release.yml` | Create | CI (`go test -count=1`, `go vet`, `golangci-lint`) y release por tags `v*` |
| `scripts/install.sh`, `scripts/install.ps1` | Create | Instaladores multi-SO con verificación SHA-256, `MEMWALLET_REPO` y modo archivo local |
| `LICENSE` | Create | Texto estándar Apache License 2.0 |
| `README.md` | Create | Guía pública: pitch, quickstart `< 2 min`, arquitectura, seguridad, benchmark y comandos |
| `docs/adr/0021-fase4-lanzamiento.md` | Create | ADR documentando decisiones de Fase 4 |
| `docs/estado-2026-12-18.md`, `AGENTS.md` | Modify | Estado actualizado tras implementar Fase 4 |

## Interfaces / Contracts

- **`internal/buildinfo`**:
  ```go
  var (
      Version = "0.1.0"
      Commit  = "dev"
      Date    = "unknown"
  )
  type Info struct { Version, Commit, Date, OS, Arch string }
  func Get() Info
  ```
- **`internal/doctor`**:
  ```go
  type Status string // "ok" | "warn" | "fail"
  type Check struct { Name string; Status Status; Detail string; Hint string }
  type Report struct { Checks []Check; OK int; Warn int; Fail int }
  type Deps struct {
      HealthCheck func(ctx context.Context) (string, error)
      Getenv      func(string) string
      DataDir     func() (string, error)
      DBPath      func() (string, error)
      OpenCodeDir func() (string, error)
      ClaudePath  func() (string, error)
      Stat        func(string) (os.FileInfo, error)
      ReadFile    func(string) ([]byte, error)
  }
  func Run(ctx context.Context, d Deps) Report
  ```
- **`internal/bench`**:
  ```go
  type LiveClient interface {
      Stats(ctx context.Context, q daemon.StatsQuery) (daemon.StatsResponse, error)
      ListMemories(ctx context.Context, q daemon.ListMemoriesQuery) (daemon.ListMemoriesResponse, error)
  }
  type SyntheticReport struct {
      BaselineCostUSD float64
      ManagedCostUSD  float64
      CostReductionPct float64
      ManagedIORatio  float64
      ManagedCacheHitRate float64
      SecretLeaks     int
      InjectionFlagged bool
      ContextP50MS    float64
      ContextP95MS    float64
      SearchP50MS     float64
      SearchP95MS     float64
      Passed          bool
  }
  type LiveReport struct {
      Requests     int64
      CostUSD      float64
      IORatio      float64
      CacheHitRate float64
      MemoriesAudited int
      SecretLeaks  int
  }
  ```
- **Installers (`scripts/install.ps1` / `scripts/install.sh`)**:
  - Env: `MEMWALLET_REPO` (default placeholder configurable `owner/memwallet`), `MEMWALLET_VERSION` (default `latest`), `MEMWALLET_INSTALL_DIR`.
  - Flags offline test mode: `-LocalArchive <path> -Checksums <path> -InstallDir <dir>` (PS1) y `--local-archive <path> --checksums <path> --install-dir <dir>` (sh).

## Testing Strategy

| Layer | What to Test | Approach |
|-------|--------------|----------|
| Unit | `buildinfo`, `doctor` (healthy, missing, no API key leak), `bench` (synthetic KPIs + live mock) | Table-driven + DI fakes |
| CLI | `version`, `doctor [--json]`, `bench [--json]`, `bench --from-db [--json]` (daemon sano y caído) | `cli_test.go` con daemon efímero real |
| Script | `scripts/install.ps1` con zip válido + zip adulterado | Ejecución real PowerShell sobre temp dir |
| Repo gates | Regresión global y lint | `go test -count=1 ./...`, `go vet ./...`, `GOOS=linux go vet ./...`, `golangci-lint run` |

## Migration / Rollout

No migration required. El esquema SQLite permanece en `0006_fase3b_episodes_team.sql` y los DTOs `/v1` existentes no cambian.

## Open Questions

None — las dos decisiones fueron aprobadas en Opción A por el founder.
