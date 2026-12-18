# Proposal: fase4-lanzamiento (Fase 4 — Lanzamiento v1.0)

## Intent
Convertir `memwallet` (Fases 0–3B ya archivadas) en un producto instalable, diagnosticable, medible y publicable: hoy no tiene `README.md`, `LICENSE`, `doctor`, `version`, benchmark reproducible ni pipeline de release/instaladores.

## Scope

### In Scope
- `internal/buildinfo/` (`Version`, `Commit`, `Date` vía `-ldflags`, default `"0.1.0"`) + `memwallet version` sin alterar `HealthResponse`.
- `memwallet doctor` para diagnosticar DB, daemon loopback, shim OpenCode, hooks Claude Code, MCP y estado de env vars LLM (sin imprimir secretos).
- `internal/bench/` + `memwallet bench` (harness reproducible antes vs después con KPIs: ratio `input:output`, `cache_hit_rate`, costo y 0 fugas de secretos).
- `.goreleaser.yaml` (v2: `CGO_ENABLED=0`, `tar.gz`, `zip` en Windows, `checksum` `sha256`), `.github/workflows/{ci,release}.yml`, `scripts/install.{sh,ps1}` con verificación SHA-256 obligatoria y modo archivo local.
- `LICENSE` (Apache 2.0), `README.md` (quickstart `< 2 min`, arquitectura, seguridad) y `docs/adr/0021-fase4-lanzamiento.md`.

### Out of Scope
- Proxy HTTP/SSE passthrough (v2).
- Embeddings vectoriales (`sqlite-vec`).
- Publicación real en Homebrew / winget / Scoop / Docker Hub (requiere remote público primero).
- Features cloud/open-core de pago.

## Approach
Seguir **Opción A** de `exploration.md`: 100% Go stdlib y configs declarativas testeables localmente antes de crear el remote de GitHub. Parametrizar `MEMWALLET_REPO` en instaladores y mantener `HealthResponse` congelado.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/buildinfo/` | New | Metadata inyectable por `-ldflags` |
| `internal/bench/` | New | Benchmark reproducible antes/después |
| `internal/daemon/server.go` | Modified | Usa `buildinfo.Version` sin cambiar contrato |
| `cmd/memwallet/cli.go` | Modified | Subcomandos `version`, `doctor`, `bench` |
| `.goreleaser.yaml`, `.github/workflows/*` | New | CI y release v2 multi-SO con SHA-256 |
| `scripts/install.{sh,ps1}` | New | Instaladores con checksum obligatorio |
| `LICENSE`, `README.md`, `docs/adr/0021-*.md` | New | Licencia, guía de producto y ADR |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| Supply-chain en `curl\|sh` / `irm\|iex` | Med | Checksum SHA-256 obligatorio + modo local |
| Deriva de `TestContractHealthShape` | Low | Preservar 3 campos exactos y default `"0.1.0"` |
| Falta de remote GitHub | High | `MEMWALLET_REPO` parametrizable y test local |
| Sintaxis GoReleaser obsoleta | Low | Usar `formats:` v2 verificado |

## Rollback Plan
Revertir el commit de `fase4-lanzamiento` con `git revert`; no hay migraciones SQL ni cambios breaking en `/v1`.

## Dependencies
- Fases 0–3B archivadas (`950a2b9`).

## Success Criteria
- [ ] `memwallet version`, `doctor` y `bench` cubiertos por tests (`go test -count=1 ./...`).
- [ ] `go vet` (Windows + Linux) y `golangci-lint run` en `0 issues`.
- [ ] Instaladores validan SHA-256 y rechazan artefactos adulterados.
- [ ] `README.md`, `LICENSE`, `.goreleaser.yaml`, CI y ADR-0021 listos para tag `v1.0.0`.

## Open Questions
1. **Marca / slug de repo**: ¿mantenemos `memwallet` con `MEMWALLET_REPO` configurable o ya fijamos `github.com/<owner>/<repo>`?
2. **Modo de `memwallet bench`**: ¿**Opción A (recomendada)** dual (fixture sintética determinista + `--from-db` real local) o **Opción B** solo fixture sintética?
