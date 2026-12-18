## Exploration: fase4-lanzamiento (Fase 4 — Lanzamiento y Dogfooding Reproducible)

### Current State
- `memwallet` es un binario Go 1.26.1 puro (`CGO_ENABLED=0`, `modernc.org/sqlite`), con 16/16 paquetes pasando `go test -count=1 ./...`, `go vet` (Windows + Linux) y `golangci-lint run` (`0 issues`).
- Fases 0–3B completas y archivadas (`0481d3d`, `1835b45`, `950a2b9`): wallet multi-agente, sprints SCRUM + burndown, decay Ebbinghaus/ACT-R, FTS5, XML anti-poisoning, detector de fricción (`episodes`), extractor redact-first + fallback determinista, contradicciones (`supersede`/`history`), y sync Git (`.memwallet/memory.jsonl`).
- Faltantes de lanzamiento verificados en el repo: no existen `README.md`, `LICENSE`, `.goreleaser.yaml`, `.github/workflows/`, `scripts/install.{sh,ps1}`, `internal/bench/`, ni subcomandos `version`/`doctor`/`bench`.
- `internal/daemon/server.go:19` hardcodea `const version = "0.1.0"`.
- `git remote -v` está vacío (repositorio solo local por ahora, sin remote de GitHub configurado).
- Instaladores de integración existentes: `internal/opencode/install.go` (`~/.config/opencode/plugins/memwallet-shim.js`) e `internal/claude/install.go` (`~/.claude/settings.json`).

### Affected Areas
- `internal/buildinfo/` (new) — metadata inyectable vía `-ldflags` (`Version`, `Commit`, `Date`) con default `"0.1.0"`.
- `internal/daemon/server.go` — exponer `buildinfo.Version` sin alterar el shape congelado de `HealthResponse` (`status`, `version`, `db`).
- `internal/bench/` (new) — harness reproducible en modo dual: fixture sintética determinista (antes vs después) y lectura de métricas reales locales (`--from-db` / stats del daemon).
- `cmd/memwallet/cli.go` — nuevos subcomandos `version`, `doctor` (checks de DB, daemon, OpenCode shim, Claude hooks, env LLM sin exponer secretos) y `bench`.
- `scripts/install.sh` y `scripts/install.ps1` (new) — instaladores multi-SO con verificación SHA-256 obligatoria contra `checksums.txt`, variable `MEMWALLET_REPO` parametrizada y modo de prueba con archivo local.
- `.goreleaser.yaml` (new) — sintaxis GoReleaser v2 (`CGO_ENABLED=0`, `formats: [tar.gz]`, `format_overrides` `zip` en Windows, `checksum` `sha256`).
- `.github/workflows/ci.yml` y `release.yml` (new) — tests/vet/lint en CI y release automatizado al pushear tags `v*`.
- `LICENSE` (Apache 2.0), `README.md`, `docs/adr/0021-fase4-lanzamiento.md` (new).

### Approaches
1. **Option A — Paquete completo testeable en local (Recomendada)** — `buildinfo`/`version` + `doctor` + `bench` dual (fixture determinista + métricas reales) + GoReleaser v2 / GitHub Actions + instaladores SHA-256 con modo local + `LICENSE` Apache 2.0 + `README.md`.
   - Pros: cumple `DOCUMENTO_MAESTRO.md` §9, se puede probar end-to-end hoy mismo sin depender de GitHub ni publicar nada todavía, y mejora el dogfooding inmediato con `doctor` y `bench`.
   - Cons: un poco más de superficie que solo empaquetado (pero todo Go stdlib, cero deps nuevas).
   - Effort: Medium.

2. **Option B — Solo empaquetado y docs** — `.goreleaser.yaml`, workflows, `install.{sh,ps1}`, `LICENSE` y `README.md`, dejando `bench` y `doctor` afuera.
   - Pros: más rápido de implementar.
   - Cons: incumple el entregable clave de §9 (harness de evaluación reproducible del antes/después) y deja el onboarding sin diagnóstico automático.
   - Effort: Low.

### Recommendation
**Option A**, manteniendo cero dependencias nuevas y respetando las reglas del repo: no romper `TestContractHealthShape`, verificar SHA-256 en instaladores desde día uno y parametrizar `MEMWALLET_REPO` para poder testear todo en local antes de crear el remote público.

### Risks
- Riesgo supply-chain en `curl|sh` / `irm|iex` → mitigar exigiendo validación SHA-256 contra `checksums.txt` y modo de instalación desde artefacto local para pruebas.
- Regresión de `TestContractHealthShape` si cambia `HealthResponse` → mantener exactos los 3 campos (`status`, `version`, `db`) y default `"0.1.0"`.
- Remote de GitHub aún inexistente → parametrizar `MEMWALLET_REPO` y evitar URLs rígidas.
- Sintaxis obsoleta de GoReleaser v1 (`format:`) → usar GoReleaser v2 verificado (`formats:` + `format_overrides`).

### Ready for Proposal
Yes — listo para proponer `fase4-lanzamiento` con dos decisiones explícitas del founder antes de avanzar a `sdd-spec` / `sdd-design`.
