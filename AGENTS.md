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

- Fase de validación completada (requisitos MoSCoW + stack validado con evidencia)
- Roadmap: Fase 0 fundación → Fase 1 v0.1 (daemon + wallet + memoria mínima) → Fase 2 experimento dogfooding
- SDD: cambio activo `sprint-1-wallet` (ver sección 12 del DOCUMENTO_MAESTRO para el protocolo de auditoría)
