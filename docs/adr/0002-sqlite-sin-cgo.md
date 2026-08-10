# ADR-0002 — SQLite sin CGo con modernc.org/sqlite

**Fecha:** 2026-08-05 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

memwallet es local-first y debe correr en Windows + WSL del founder sin
fricción de toolchains. La regla dura del proyecto exige CERO CGo
(RNF-8): `CGO_ENABLED=0` debe compilar. Alternativas evaluadas:
mattn/go-sqlite3 (CGo, descartada), zapateador/zapatec… (wrappers sobre
sqlite3 C), modernc.org/sqlite (puro Go). Además se necesita FTS5 (Fase 2)
y un driver con semántica `database/sql` estándar.

## Decisión

Se adopta `modernc.org/sqlite` v1.54.0 (2026-07-15), que embebe SQLite
3.53.3 transpilado a Go. Verificado en documentación oficial vía Context7
antes de integrar (regla AGENTS.md):

- DSN con parámetros `_pragma`: `file:///ruta?_pragma=journal_mode(WAL)
  &_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)` — aplicados por el
  driver en CADA conexión nueva del pool (foreign_keys y busy_timeout son
  estado por conexión; journal_mode es persistente por base). Es la forma
  documentada y evita ejecutar PRAGMAs a mano.
- `Exec` multi-statement documentado (migraciones en un solo string).
- `RETURNING` soportado (SQLite ≥ 3.35).
- Pin exacto: `modernc.org/libc v1.74.1` (lo exige el changelog del módulo).
- Se usa el DSN `file:` URI para que paths absolutos de Windows (`C:/...`)
  y Unix (`/tmp/...`) sean indistinguibles para el driver; `url.URL` maneja
  el escape de espacios/unicode del path.

## Consecuencias

- Build y tests corren con `CGO_ENABLED=0` (verificado en T-25; el store
  ya se testea así en este batch).
- Los PRAGMAs canónicos (RNF-11) quedan verificados por test
  (`PRAGMA journal_mode` → `wal`, `foreign_keys` → 1, `busy_timeout` → 5000).
- `modernc.org/libc` debe mantenerse en el pin exacto que fija el go.mod
  de modernc (upgrades coordinados).
- Dependencia pesada en transitivas (~10 módulos modernc) — aceptada: sin
  CGo no hay alternativa liviana equivalente.
