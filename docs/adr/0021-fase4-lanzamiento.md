# ADR-0021: Fase 4 — Empaquetado v1.0, Diagnóstico Local, Harness de Benchmark e Instaladores Verificados

- **Estado**: Aceptado (2026-12-18)
- **Contexto**: Cerradas y archivadas las Fases 0–3B (`ADR-0019`, `ADR-0020`), `memwallet` necesitaba las piezas de lanzamiento de `DOCUMENTO_MAESTRO.md` §9: metadata de versión inyectable, diagnóstico local de onboarding, harness reproducible de evaluación antes/después, pipeline de release multi-SO con checksums, instaladores verificados, `LICENSE` y `README.md`.

## Decisiones

1. **Metadata de versión unificada (`internal/buildinfo`)**:
   - `Version` (default `"0.1.0"`), `Commit` y `Date` se inyectan vía `-ldflags`.
   - `GET /v1/health` devuelve `buildinfo.Version` preservando exactamente los 3 campos congelados de `HealthResponse` (`status`, `version`, `db`).

2. **Diagnóstico local sin fugas (`internal/doctor`, `memwallet doctor [--json]`)**:
   - Usa `Deps` inyectables para probar estado sano, ausencia de integraciones y configuración LLM parcial sin depender del host.
   - Jamás expone `MEMWALLET_LLM_API_KEY`: solo reporta `api_key_set=true|false`.

3. **Harness reproducible dual (`internal/bench`, `memwallet bench [--from-db] [--json]`)**:
   - **Opción A (aprobada)**: modo sintético determinista sobre SQLite temporal aislada (ejercitando `store`, `memory`, `wallet`, `redact`, `guard` y `sprint` con KPIs `cost_reduction >= 30%`, `input:output < 40:1`, `cache_hit_rate > 80%`, `secret_leaks == 0`, `injection_flagged == true` y latencias P50/P95) + modo vivo `--from-db` vía `daemon.Client` (respetando ADR-0011: cero SQL directo desde el CLI).

4. **GoReleaser v2 e instaladores SHA-256 obligatorios**:
   - `.goreleaser.yaml` usa sintaxis v2 verificada (`CGO_ENABLED=0`, `formats: [tar.gz]`, `format_overrides` `zip` en Windows, `checksum` `sha256` en `checksums.txt`).
   - `.github/workflows/{ci,release}.yml` automatizan tests/vet/lint en Linux+Windows y releases por tags `v*`.
   - `scripts/install.{sh,ps1}` parametrizan `MEMWALLET_REPO` (repo aún local), exigen validación SHA-256 antes de instalar y soportan modo offline `--local-archive` / `-LocalArchive` para auditoría y pruebas sin red.

## Consecuencias

- Todo el paquete de lanzamiento es auditable y testeable hoy en local sin depender todavía de un remote público en GitHub.
- Cuando se cree el repositorio remoto y se empuje un tag `v1.0.0`, CI + GoReleaser generan los binarios multi-SO y `checksums.txt` listos para los instaladores.
