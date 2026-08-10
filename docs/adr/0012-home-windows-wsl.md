# ADR-0012 — Resolución de home Windows/WSL

**Fecha:** 2026-08-05 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

El founder desarrolla en Windows con WSL como entorno secundario (RNF-12:
ambos de primera clase). El home del usuario se resuelve distinto por
plataforma: `%USERPROFILE%` en Windows vs `$HOME` en Unix/WSL. Los datos
deben vivir en `~/.memwallet/` en ambos entornos, y el código debe ser
testeable sin depender del SO de la máquina que corre los tests.

## Decisión

`internal/paths` resuelve el home explícitamente por plataforma:

- `dataDirFor(goos, getenv)`: `windows` → `%USERPROFILE%`; resto (Unix/WSL)
  → `$HOME`; fallback a `os.UserHomeDir()` si la variable no existe.
- `MEMWALLET_HOME` tiene prioridad sobre ambas: override para tests y
  para instalaciones custom (sin tocar el entorno real del founder).
- La resolución es INYECTABLE (`goos` + `getenv` como parámetros): los
  tests table-driven ejercitan Windows y Unix en cualquier host.
- Derivados: `DBPath()` → `memwallet.db`, `ShimLogPath()` → `shim.log`,
  `PricingPath()` → `pricing.yaml`; `EnsureDataDir()` crea `~/.memwallet/`
  (MkdirAll idempotente).
- Referencia: `os.UserHomeDir()` ya usa `%USERPROFILE%` en Windows, pero
  mantener el switch explícito hace la decisión visible y testeable.

## Consecuencias

- Tests de resolución portátiles (el switch por `goos` no depende del SO
  real); `TestDataDirReal` sanity-checkea la plataforma actual.
- `MEMWALLET_HOME` queda como mecanismo de override documentado para tests
  e instalaciones no estándar (p.ej. WSL montando el home de Windows).
- Costo: una función con dos ramas de entorno — aceptable y explícito.
