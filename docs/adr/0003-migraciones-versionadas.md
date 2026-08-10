# ADR-0003 — Migraciones versionadas e idempotentes

**Fecha:** 2026-08-05 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

La base global `~/.memwallet/memwallet.db` evoluciona con las fases del
roadmap (fricción → `episodes`, SCRUM → lógica sobre `sprints`, embeddings
→ migración 0002+). RNF-3 exige migraciones versionadas e idempotentes
desde la migración 0: re-aplicar N veces no debe dar error ni duplicar, y
nunca se recrea el esquema. La regla de mínimas dependencias (§7.7 maestro)
descarta golang-migrate y goose (agregan deps y CLI externa).

## Decisión

Runner PROPIO en `internal/store/migrate.go`, sin dependencias:

- Archivos numerados `internal/store/migrations/NNNN_nombre.sql` embebidos
  con `go:embed` (compilación falla si el patrón no existe).
- Tabla `schema_migrations(version INTEGER PRIMARY KEY, name TEXT NOT NULL,
  applied_at TEXT NOT NULL)`.
- CADA migración se ejecuta en UNA transacción que incluye el INSERT de su
  versión: si falla el DDL, rollback completo y la versión NO queda
  registrada → reintento limpio, sin dirty-flag.
- Versión ya aplicada = skip (idempotente). Orden = versión numérica.
- El PRAGMA `foreign_keys=ON` NO vive en las migraciones (dentro de una
  transacción no surte efecto): lo reafirma la conexión en `store.Open()`
  (ADR-0002). Queda como comentario en `0001_init.sql`.
- Evolución = agregar un archivo nuevo. Prohibido editar migraciones ya
  aplicadas.

## Consecuencias

- `Migrate()` es invocable en cada arranque del daemon y en tests sin miedo.
- Tests reales sobre archivos embebidos (no DDL duplicado): migración desde
  0, re-aplicación ×5 + reapertura, datos intactos (ES-9, RNF-3).
- El runner es ~120 líneas y se entiende sin contexto externo; cero deps.
- Restricción operativa: una migración publicada no se toca; se corrige con
  una migración nueva.
