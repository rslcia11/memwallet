# Contribuir a `memwallet`

Gracias por tu interés en mejorar **memwallet**. Este proyecto prioriza arquitectura limpia, cero dependencias innecesarias, pruebas automatizadas en cada cambio y seguridad local-first.

## Stack y requisitos

- **Go 1.26+** (`CGO_ENABLED=0`)
- **golangci-lint v2** (alineado con CI: `v2.12.2`)
- **Sin CGo**: toda persistencia usa `modernc.org/sqlite` (puro Go con FTS5).

## Comandos canónicos

```bash
go test -count=1 ./...    # suite completa de tests
go vet ./...              # análisis estático en SO local
GOOS=linux go vet ./...   # verificación cruzada Linux (o GOOS=windows en Linux)
golangci-lint run         # linter (debe finalizar con 0 issues)
go run ./cmd/memwallet    # ejecución local sin dejar binarios en el repo
```

## Reglas de arquitectura

1. **Clean / Screaming Architecture**: `cmd/memwallet` contiene únicamente el entrypoint y la composición root; la lógica vive en `internal/<dominio>`.
2. **Dependencias hacia adentro**: `internal/store` provee persistencia; los paquetes de dominio consumen interfaces pequeñas definidas en el lado consumidor. Sin singletons globales.
3. **Frontera `/v1`**: CLI y servidor MCP consumen `daemon.Client`, nunca SQLite directo (`ADR-0011`).
4. **Cero CGo y mínimas dependencias**: evitar librerías externas cuando Go stdlib resuelve el problema con claridad.
5. **TDD con tests table-driven**: todo cambio funcional o corrección de bug debe acompañarse de pruebas unitarias/integración.
6. **ADRs**: cualquier decisión arquitectónica relevante o integración nueva se documenta como ADR numerado corto en `docs/adr/`.

## Flujo de PR y commits

- Usar **Conventional Commits** (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`).
- Mantener los PRs enfocados y pequeños.
- Asegurarse de que `go test -count=1 ./...`, `go vet` multi-OS y `golangci-lint run` pasen en verde antes de abrir el PR.
- No commitear binarios (`memwallet.exe`), archivos `.db`, ni datos locales (`.memwallet/`).

## Licencia

Al contribuir aceptás que tu aporte quede licenciado bajo [Apache License 2.0](LICENSE).
