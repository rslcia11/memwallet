# AGENTS.md — memwallet

Herramienta local-first en Go: contabilidad de costos de tokens + memoria persistente con ciclo de vida para agentes de código. Visión y análisis completos: `DOCUMENTO_MAESTRO.md`. Proyecto del founder (dogfooding primero), Go 1.26, Windows + WSL.

## Comandos canónicos

```bash
go build ./cmd/memwallet   # build
go test ./...              # tests
golangci-lint run          # lint (golangci-lint v2)
go run ./cmd/memwallet     # run
```

Nunca ejecutar `go build` tras cambios sin pedido explícito del usuario (regla del usuario).

## Arquitectura (reglas duras)

- Clean/Screaming Architecture: `cmd/` = entrypoints, `internal/` = dominio
- Dependencias hacia adentro: `internal/{daemon,wallet,memory,store}` no dependen entre sí si no es necesario; `store` es la capa de datos, el resto consume interfaces
- SOLID: interfaces chicas en el lado del consumidor, inyección de dependencias explícita, sin singletons globales
- **Sin CGo**: usar `modernc.org/sqlite` (puro Go, trae FTS5 + sqlite-vec)
- Modo de entrada v0.1: daemon Go + shim plugin OpenCode + hooks HTTP Claude Code (NO proxy todavía; el proxy es v2)
- Local-first: sin telemetría, sin cloud. Los datos viven en la máquina del founder

## Convenciones

- TDD: los tests se escriben junto con el código; tests table-driven
- Conventional commits, SIN atribución de IA (`Co-Authored-By`)
- Antes de integrar APIs externas o librerías nuevas: verificar documentación oficial (Context7 / docs oficiales) y registrar la decisión como ADR en `docs/adr/`
- Las decisiones de arquitectura se documentan como ADRs cortos, numerados

## Estado del proyecto

- Fase 0 (fundación) y Fase 1 (`sprint-1-wallet`, v0.1) completas y archivadas
- Fase 2 (dogfooding + MCP server ADR-0017 + hardening SOTA ADR-0018) cerrada
- Fase 3A (`fase3-sprints-cerebro`, ADR-0019): completa y archivada (sprints SCRUM + burndown, decay Ebbinghaus/ACT-R, FTS5 `memory_search` y framing XML anti-poisoning)
- Fase 3B (`fase3b-friccion-contradicciones`, ADR-0020): completa y archivada (detector de fricción `episodes`, extractor redact-first con `NoopClient`/LLM opt-in, contradicciones `supersede`/`history` y sync Git `.memwallet/memory.jsonl`)
- Fase 4 (`fase4-lanzamiento`, ADR-0021): completa y archivada (`buildinfo`, `version`, `doctor`, `bench` dual, GoReleaser v2, workflows CI/release, instaladores SHA-256, `LICENSE` Apache 2.0 oficial, `README.md`)
- Fase 5 (`fase5-v11-autonoma`, ADR-0022): completa y archivada (auto-fricción `OnSynced`, `stats --daily` + `NormalizeRootPath` Windows, búsqueda híbrida RRF `float32` BLOB y dashboard Web UI `go:embed` en `http://127.0.0.1:4141/`)
- Fase 6 (`fase6-mcp-universal`, ADR-0023): implementada (`apply` listo para verify/archive) — MCP v2 universal (7 tools con `Instructions`/`ToolAnnotations`), conector multi-IA JSON/TOML (`antigravity`, `codex`, `cursor`, `windsurf`, `claude`, `opencode`, `all`, `print`) y backfill Codex CLI (`POST /v1/sync/codex`, `memwallet sync codex`)
- Snapshot más reciente: `docs/estado-2026-12-18.md` (ver sección 12 del `DOCUMENTO_MAESTRO.md` para el protocolo de auditoría)
