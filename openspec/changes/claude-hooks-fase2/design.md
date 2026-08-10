# Design: claude-hooks-fase2

Contabilidad de sesiones de Claude Code (RF-14, Fase 2): el daemon recibe el
hook `SessionEnd` (único evento HTTP con `transcript_path`), parsea el
transcript JSONL (main + subagentes), normaliza con el normalizador anthropic
de `internal/wallet` y sincroniza un request por turno contra los repos del
store. Best-effort R4: el sync NUNCA rompe la sesión de CC (siempre 204).

## Architecture Decisions

### D1 — Dedupe por sessionId: columna `external_id` en `sessions`

| Opción | Tradeoff | Decisión |
|--------|----------|----------|
| (a) `external_id TEXT` nullable + índice UNIQUE parcial | Migración mínima (ADD COLUMN, sin rebuild); reutilizable para opencode en el futuro; NULLs no colisionan | **ELEGIDA** |
| (b) Tabla de mapeo aparte | JOIN extra, otra entidad para UNA columna; sin beneficio | Rechazada |
| (c) No persistir dedupe | SessionEnd puede repetirse → requests duplicados | Inválida (spec REQ-14.3 exige idempotencia) |

Detalles:
- `ALTER TABLE sessions ADD COLUMN external_id TEXT;` (nullable: las sesiones
  del shim de opencode no tienen external_id).
- `CREATE UNIQUE INDEX idx_sessions_external_id ON sessions(external_id)
  WHERE external_id IS NOT NULL;` (idioma SQLite: UNIQUE parcial; NULLs
  quedan fuera del índice).
- Dedupe: lookup `SessionByExternalID(sessionID)` → si existe, skip (log).
  El índice UNIQUE es el guarda-races (dos SessionEnd concurrentes): si el
  INSERT choca, se re-consulta y se trata como ya-sincronizado.
- El shim de opencode NO se toca (fuera de scope); la columna queda
  disponible para él en una fase futura.

### D2 — Modelo de la sesión: el MÁS FRECUENTE no-synthetic del transcript

| Opción | Tradeoff | Decisión |
|--------|----------|----------|
| (b) Modelo más frecuente | Robusto a subagent overrides (turnos minoritarios); estimador estable | **ELEGIDA** |
| (a) Primer modelo | Un turno inicial atípico (subagente/synthetic) fija el modelo mal | Rechazada |
| (c) Último turno | El último turno suele ser cierre/compact, poco representativo | Rechazada |

- Los requests NO guardan modelo (verificado en `repos_requests.go` /
  `AddRequestParams`): la sesión es la unidad de pricing (`handleAddRequest`
  lee `sess.Model`). Se mantiene el schema de requests sin cambios.
- **Limitación documentada**: un transcript que mezcla modelos (main +
  subagente con override) precio los turnos minoritarios a la tarifa del
  modelo dominante. Aceptable en v0.1 (el mix es raro; el error es acotado).
  Si se vuelve común: columna `model` en `requests` + cambio de contrato
  (`AddRequestRequest`) como trabajo futuro, NO en este cambio.

### D3 — Sync directo a repos (sin HTTP loopback ni handler compartido)

| Opción | Tradeoff | Decisión |
|--------|----------|----------|
| (a) Repos directos vía interfaces chicas | Sin overhead HTTP; el syncer define sus propias interfaces consumidor | **ELEGIDA** |
| (b) Client HTTP contra sí mismo | Serialización + acople a server vivo; raro | Rechazada |
| (c) Llamar a `handleAddRequest` | Requiere fabricar `http.Request`/`ResponseWriter` (hack); solo aporta pricing + defensa cached>input | Rechazada |

Racional: el valor añadido del handler `/v1` sobre los repos directos es
(i) pricing y (ii) la defensa `cached>input` (ADR-0007). El syncer reusa los
MISMOS seams del daemon: `wallet.Pricer` + normalizador anthropic. La
defensa `cached>input` es IRRELEVANTE para CC: el normalizador anthropic
produce `input = total inclusive` (cached ⊆ input, garantizado). El único
duplicado es el switch `ErrNoRate → cost_usd nil` + redondeo a 6 decimales
(~4 líneas, helper local); extraer una capa de servicio para esto es
over-engineering con un solo segundo consumidor (YAGNI). El syncer define
interfaces chicas en `internal/claude` (lado consumidor, AGENTS.md),
implementadas por los repos concretos en la composición root (`cmd/`).

### D4 — Migraciones 0002 y 0003 + runner con FK-off

SQLite no permite ampliar un CHECK: exige table-rebuild (CREATE nuevo →
COPY → DROP → RENAME). La tabla `memories` tiene FK self-referencial
(`invalidated_by REFERENCES memories(id)`), así que el rebuild exige
`PRAGMA foreign_keys=OFF` — que es **no-op dentro de una transacción** y el
runner actual (`applyMigration`) envuelve cada migración en UNA transacción
(ADR-0003). Se separan dos migraciones (single-concern):

| Archivo | Contenido | Runner |
|---------|-----------|--------|
| `0002_memories_source_claude.sql` | Rebuild de `memories` con `CHECK (source IN ('shim','manual','claude-code'))` | Requiere FK-off (nuevo marker) |
| `0003_sessions_external_id.sql` | `ADD COLUMN external_id` + índice UNIQUE parcial (D1) | Actual (sin cambios) |

**0002** (`-- requires_fk_off` como primera línea, marker nuevo):

```sql
CREATE TABLE memories_new (
    ... misma definición que 0001, con source CHECK ('shim','manual','claude-code'),
    invalidated_by INTEGER REFERENCES memories(id)  -- apunta al nombre VIEJO
);
INSERT INTO memories_new (id,...,invalidated_by)
    SELECT id,...,invalidated_by FROM memories;
DROP TABLE memories;
ALTER TABLE memories_new RENAME TO memories;
CREATE INDEX idx_memories_project ON memories(project_id, created_at DESC);
CREATE INDEX idx_memories_session ON memories(session_id);
CREATE INDEX idx_memories_invalid ON memories(invalidated_at);
```

Notas SQLite (verificadas: modernc v1.54.0 = SQLite 3.53.3):
- La FK self-ref se define apuntando al nombre **viejo** (`memories`) antes
  del DROP; tras el RENAME queda `REFERENCES memories(id)`, la definición
  original. (El rewrite self-ref en RENAME existe desde 3.26, pero apuntar al
  nombre viejo evita depender de ese edge case.)
- Los índices se caen con el DROP; se recrean con los mismos nombres.

**Cambio en `internal/store/migrate.go`** (`applyMigration`): si el archivo
empieza con `-- requires_fk_off`, usar una conexión dedicada:
`conn := s.db.Conn(ctx)` → `PRAGMA foreign_keys=OFF` **fuera** de la tx →
`conn.BeginTx` (misma transacción: DDL + INSERT de versión, atomicidad
ADR-0003 intacta) → commit → **restaurar** `PRAGMA foreign_keys=ON` (defer).
GOTCHA: `foreign_keys` es estado por conexión y el DSN lo aplica al crear la
conexión, NO al reutilizarla del pool — si no se restaura, el pool entrega
conexiones con FK off.

### D5 — Estructura de paquetes (Screaming Architecture)

- **`internal/claude/`** (nuevo): dominio "Claude Code" — `transcript.go`
  (parser puro, solo stdlib), `sync.go` (sync a repos vía interfaces chicas,
  importa `store` y `wallet`), `install.go` (instalador de settings.json).
  Es el homólogo de `internal/opencode/` (shim + installer), y un concepto de
  dominio distinto al hook HTTP.
- **`internal/hooks/`** queda como capa de wire protocol HTTP: payloads
  oficiales, handlers 204, interfaz `ClaudeHook`. `SessionStop` se reemplaza
  por `SessionEnd`. La implementación real `SyncingHook` hace `hooks → claude`
  (sin importar `daemon`, conserva su propiedad de hoja).
- **`internal/daemon/`** sin cambios funcionales: las rutas se registran
  desde `cmd/` con el seam `Server.Register` (ADR-0008); `interfaces.go` no
  gana métodos (el syncer define las suyas).
- **`internal/paths/`** gana `ClaudeSettingsPath()` (patrón ADR-0012).

## Data Flow — SessionEnd completo

```
CC (SessionEnd) ──POST──► POST /v1/hooks/claude/session-end
  hooks.SessionEndHandler(hook)            [internal/hooks]
   └─ hookHandler: decode JSON → 204 SIEMPRE (400 solo JSON inválido)
       └─ SyncingHook.SessionEnd(ctx, SessionEndPayload)
           └─ claude.Syncer.SyncSession(ctx, SyncParams)
              1. Stat transcript_path (retry 2×250ms si no existe)
              2. ParseTranscriptWithLimit(main + <dir>/subagents/agent-*.jsonl)
              3. DominantModel() (frecuencia no-synthetic)
              4. SessionByExternalID(sessionID) → existe? SKIP (idempotente)
              5. CreateSession{agent:"claude-code", model, ExternalID, cwd}
              6. por turno: NormalizerFor("anthropic") → Usage
                 → Pricer.Price(model, usage) → costUSD (nil si ErrNoRate)
                 → RequestRepo.AddRequest (CacheHit = cached>0)
              7. CloseSession(sessionID, "")   (sin nota; RF-5 CC fuera de scope)
  204 (body vacío)
```

Firmas clave:

```go
// internal/claude/transcript.go
const DefaultMaxLines = 200_000
var ErrTranscriptTooLarge = errors.New("claude: transcript supera el límite de líneas")
type Turn struct {
    RequestID, Model            string
    InputTokens, OutputTokens   int
    CacheReadInputTokens        int
    CacheCreationInputTokens    int
}
type Transcript struct {
    SessionID string
    Turns     []Turn
    ModelFreq map[string]int
    Skipped   int // corruptas + duplicadas + synthetic
}
func ParseTranscript(path string) (Transcript, error)                    // DefaultMaxLines
func ParseTranscriptWithLimit(path string, maxLines int) (Transcript, error) // tests

// internal/claude/sync.go
type SessionRepo interface {
    CreateSession(ctx context.Context, p store.CreateSessionParams) (store.Session, error)
    SessionByExternalID(ctx context.Context, externalID string) (store.Session, error)
    CloseSession(ctx context.Context, id int64, note string) (store.ContextNote, error)
}
type RequestRepo interface {
    AddRequest(ctx context.Context, p store.AddRequestParams) (store.Request, error)
}
type Pricer interface { Price(model string, usage wallet.Usage) (wallet.Cost, error) }
type SyncDeps struct { Sessions SessionRepo; Requests RequestRepo; Pricer Pricer; Logger *log.Logger; MaxLines int }
type SyncParams struct { SessionID, TranscriptPath, Cwd string }
type Syncer struct{ ... }
func NewSyncer(deps SyncDeps) *Syncer
func (s *Syncer) SyncSession(ctx context.Context, p SyncParams) error

// internal/hooks/hooks.go (realineo)
type SessionEndPayload struct {
    SessionID      string `json:"session_id"`
    TranscriptPath string `json:"transcript_path"`
    Cwd            string `json:"cwd"`
    HookEventName  string `json:"hook_event_name"`
    Reason         string `json:"reason"`
}
type ClaudeHook interface {
    SessionStart(ctx context.Context, p SessionStartPayload) error
    SessionEnd(ctx context.Context, p SessionEndPayload) error   // reemplaza SessionStop
    PreCompact(ctx context.Context, p PreCompactPayload) error
}
type SyncingHook struct { DefaultHook; Syncer *claude.Syncer }   // SessionEnd → syncer

// cmd/memwallet/cli.go (composición root)
syncer := claude.NewSyncer(claude.SyncDeps{Sessions: store.NewSessionRepo(st.DB()),
    Requests: store.NewRequestRepo(st.DB()), Pricer: wallet.NewPricer(pricing), Logger: logger})
registerClaudeHooks(srv, hooksClaudeEnabled(*hooksClaude), logger, syncer)
// rutas: session-start, session-end (reemplaza session-stop), pre-compact
```

## Instalador `memwallet hooks install/uninstall`

- **Ubicación**: `internal/claude/install.go` (simetría con
  `internal/opencode/install.go`; el path de settings se resuelve en
  `internal/paths`).
- **Path**: `paths.ClaudeSettingsPath()` = `~/.claude/settings.json`
  (Windows `%USERPROFILE%`, Unix `$HOME`, override `MEMWALLET_CLAUDE_SETTINGS`
  para tests — patrón `dataDirFor`, ADR-0012).
- **Merge JSON** (preserva hooks existentes `rtfm`, `session-stop`, etc.):

```go
type InstallOptions struct { BaseURL string; SettingsPath string /* "" → default */ }
type InstallResult struct { Path string; HookURL string; Added, BackedUp bool }
func InstallHooks(opts InstallOptions) (InstallResult, error)
func UninstallHooks(opts InstallOptions) (UninstallResult, error)
```

```json
{
  "hooks": {
    "SessionEnd": [
      { "matcher": "", "hooks": [{ "type": "http",
          "url": "<BaseURL>/v1/hooks/claude/session-end", "timeout": 60 }] }
    ]
  },
  "allowedHttpHookUrls": ["<BaseURL>"]
}
```

- `InstallHooks`: lee settings.json (ausente → `{}`; JSON inválido → error,
  nunca clobber). Backup `.bak` del estado pre-instalación SOLO si el settings
  actual no contiene ya nuestro URL (instalación idempotente no pisa el
  backup original). Merge: agrega el entry `SessionEnd` si no existe uno con
  nuestro URL (dedupe); preserva TODOS los demás events/entries; agrega
  `BaseURL` a `allowedHttpHookUrls` si falta. Escribe JSON indentado.
- `UninstallHooks`: si existe `.bak` → restaura y borra el `.bak` (rollback
  limpio). Sin `.bak` → remueve solo nuestro entry de `SessionEnd` y nuestro
  URL del allowlist (best-effort).
- `BaseURL` lo resuelve `cmd/` con `daemon.DefaultURL()` (env
  `MEMWALLET_URL`, default `http://127.0.0.1:4141`) y se pasa inyectado
  (claude no importa daemon).

## Config / habilitación

Dos llaves independientes:
1. **Daemon** (rutas registradas): `--hooks-claude` / `MEMWALLET_HOOKS_CLAUDE=1`
   (sin cambios, off por defecto).
2. **CC** (hacia dónde CC hace POST): `memwallet hooks install`. `hooks
   install` NO enciende el daemon (proceso separado); imprime la
   activación: "corré el daemon con --hooks-claude / MEMWALLET_HOOKS_CLAUDE=1".

## Errores y R4

| Caso | Comportamiento |
|------|----------------|
| Límite de líneas (200k) | `ErrTranscriptTooLarge` → log + 204 (sin panic) |
| Línea corrupta / no-JSON | skip + contador `Skipped` + log al final |
| `<synthetic>` o sin `message.usage` | no genera turno |
| requestId/message.id duplicado | dedupe por requestId (fallback message.id) |
| `transcript_path` inexistente | retry 2×250ms (`os.IsNotExist`); luego log + return nil. Sin backoff exponencial (SessionEnd no re-dispara; el budget de 60s es para NUESTRO sync, no para esperar a CC) |
| DB caída / error de repo | log + seguir (requests individuales); close fallido → log (sesión queda abierta; dedupe evita re-sync) |
| Cero turnos parseados | no se crea sesión (evita `model=""` que viola la validación del repo) |
| Sync entero | corre dentro de `context.WithTimeout(ctx, 55s)` (budget CC 60s, headroom) |
| Modelo sin tarifa | `cost_usd NULL` (fail-soft REQ-14.7, mismo criterio que el daemon) |

## Testing Strategy

| Archivo | Casos table-driven (escenarios del spec) |
|---------|------------------------------------------|
| `internal/claude/transcript_test.go` | N turnos acumulados con cache; línea malformada salteada; `<synthetic>` descartado; requestIds duplicados deduplicados; >maxLines → `ErrTranscriptTooLarge` (con `maxLines` chico inyectado); subagentes sumados (fixture main + `subagents/agent-*.jsonl`); línea no-JSON al medio |
| `internal/claude/sync_test.go` | Sesión real → 1 sesión + T requests normalizados (cache_read+cache_creation en input); subagentes en la misma sesión; re-sync idempotente (fake repos + `SessionByExternalID` hit); modelo más frecuente; model sin tarifa → `cost_usd` nil; transcript inexistente → no-op |
| `internal/hooks/hooks_test.go` (actualizar) | `spyHook` + payload SessionEnd real; 204 siempre; tolerancia campos extra; 400 JSON inválido; `SyncingHook` delega al syncer |
| `internal/store/migrations_test.go` | `TestMigrateFromScratch`: 3 versiones, `idx_sessions_external_id` en `wantIndexes`; upgrade real: aplicar 0001 + version manual, insertar memoria `shim`, `Migrate()` (0002+0003), verificar datos intactos + INSERT `source='claude-code'` OK + `source='bogus'` rechazado; `PRAGMA foreign_keys` = 1 tras la migración FK-off (pool restaurado); `TestMigrateIdempotent` actualizado |
| `internal/paths/paths_test.go` | `ClaudeSettingsPath` Windows/Unix/override |
| `internal/claude/install_test.go` | Merge preserva hooks `rtfm`+`session-stop` y agrega SessionEnd + allowlist + timeout 60; instalación idempotente (sin dup); backup creado; uninstall restaura backup; settings JSON inválido → error sin clobber |
| `cmd/memwallet/cli_test.go` | `TestHooksClaudeRegistro` actualizado (session-end reemplaza session-stop, payload real); `cmdHooks` install/uninstall + usage; env `MEMWALLET_HOOKS_CLAUDE` sin cambios |

Fixtures de transcript: strings inline en los tests (JSONL corto), no archivos
grandes en testdata.

## File Changes

| File | Acción | Descripción |
|------|--------|-------------|
| `internal/claude/transcript.go` | Crear | Parser JSONL (main + subagentes), límite de líneas, dedupe |
| `internal/claude/transcript_test.go` | Crear | Tests table-driven del parser |
| `internal/claude/sync.go` | Crear | Sync a repos, interfaces chicas, normalización, pricing |
| `internal/claude/sync_test.go` | Crear | Tests con fake repos |
| `internal/claude/install.go` | Crear | Instalador settings.json (merge + backup) |
| `internal/claude/install_test.go` | Crear | Tests del merge/uninstall |
| `internal/store/migrations/0002_memories_source_claude.sql` | Crear | Rebuild CHECK (marker `-- requires_fk_off`) |
| `internal/store/migrations/0003_sessions_external_id.sql` | Crear | `external_id` + índice UNIQUE parcial |
| `internal/store/migrate.go` | Modificar | `applyMigration`: branch FK-off (conn dedicada + restore) |
| `internal/store/migrations_test.go` | Modificar | Versiones 1-3, rebuild con datos, FK restaurado |
| `internal/store/models.go` | Modificar | `Session.ExternalID *string`; `CreateSessionParams.ExternalID *string` |
| `internal/store/repos_sessions.go` | Modificar | `SessionByExternalID`; INSERT con `external_id` |
| `internal/hooks/hooks.go` | Modificar | `SessionStop`→`SessionEnd`, `SyncingHook` |
| `internal/hooks/hooks_test.go` | Modificar | Contrato SessionEnd |
| `internal/paths/paths.go` | Modificar | `ClaudeSettingsPath()` |
| `internal/paths/paths_test.go` | Modificar | Tests del path |
| `internal/wallet/pricing.default.yaml` | Modificar | `claude-opus-4-8`, `claude-sonnet-4-6` (D3 resuelto) |
| `cmd/memwallet/cli.go` | Modificar | `hooks` subcomando; realineo ruta session-end; wiring syncer |
| `cmd/memwallet/cli_test.go` | Modificar | Tests del CLI |
| `docs/adr/0013-hooks-claude-fase2.md` | Crear | ADR del cambio |
| `openspec/changes/claude-hooks-fase2/state.yaml` | Modificar | design: done |

## Migration / Rollout

- Migraciones aditivas (CHECK ampliado + columna nullable): sin pérdida de
  datos; idempotentes (runner). Rollback: `hooks uninstall` restaura el
  settings.json; la migración 0002 no se "quita" (aditiva).
- Hooks CC siguen OFF por defecto: sin `--hooks-claude` + sin `hooks install`,
  cero cambios de comportamiento.

## ADR-0013 — esbozo

`docs/adr/0013-hooks-claude-fase2.md`: contexto (hooks no exponen tokens;
transcript = única fuente; feature requests CC cerradas) · decisiones:
SessionEnd como evento único, transcript main+subagentes como fuente, dedupe
por sessionId (`external_id` + índice UNIQUE parcial), normalización input
total inclusive (normalizador anthropic, input = input+cache_read+cache_creation),
modelo = más frecuente (limitación documentada), sync directo a repos con
interfaces chicas (sin HTTP loopback), migraciones 0002/0003 (table-rebuild
con FK-off y runner), instalador con merge + backup, tarifas
opus-4-8 ($5/$25/$0.50/$6.25/$10) y sonnet-4-6 ($3/$15/$0.30/$3.75/$6.00)
verificadas 2026-08-10.

## Open Questions

- Líneas `isCompactSummary` (post-compactación) tienen usage y se contarían
  como turno normal: vigilar en dogfooding si inflan; filtrar si hace ruido.
- Timestamps de requests: se usa `time.Now()` del sync (no el `timestamp` del
  transcript); sesiones que cruzan medianoche se atribuyen al día del sync.
