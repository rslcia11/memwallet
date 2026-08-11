# Design: sync-claude-backfill — backfill de transcripts de Claude Code

El hook `SessionEnd` de CC (extensión VS Code) se dispara con session IDs que NO
tienen transcript en disco (bug conocido de CC: #30217/#20612/#14760): el
transcript real existe con otro UUID, así que el hook subcuenta la contabilidad.
Este cambio agrega (A) `memwallet sync claude` — scanner de `~/.claude/projects/*/`
que sincroniza los transcripts no sincronizados con timestamps reales — y (D) el
escaneo periódico del daemon (`--scan-claude`, patrón ccusage). El hook queda como
disparador best-effort; el scanner es la red de seguridad.

## Architecture Decisions

### D1 — Scanner compone un `Syncer` (DRY) y glob solo main (G6)

| Opción | Tradeoff | Decisión |
|--------|----------|----------|
| (a) `Scanner` con `*claude.Syncer` interno | Reusa parse+normalización+pricing+G4 sin duplicar lógica; el scanner solo agrega el recorrido de directorios y los filtros | **ELEGIDA** |
| (b) Scanner con sus propias interfaces sesiones/requests/pricer | Duplica el wiring del Syncer; dos caminos que pueden derivar | Rechazada |
| (c) Scanner que duplica el algoritmo de SyncSession | Código duplicado, mantenimiento doble | Inválida |

El scanner es la capa de "qué sincronizar"; el syncer la de "cómo". Recorre
`<projectsDir>/*/*.jsonl` (SOLO main, maxdepth 1 — nunca `subagents/` ni
`tool-results/`, G6; los subagentes los resuelve el parser existente,
transcript.go:88).

### D2 — Probe de head/tail acotado (64KB) para cwd y último timestamp

| Opción | Tradeoff | Decisión |
|--------|----------|----------|
| (a) Probe acotado: leer head 64KB (primer cwd) + tail 64KB (última línea con timestamp) | ~130KB de IO por transcript; evita parsear 22MB solo para decidir un skip | **ELEGIDA** |
| (b) Parse completo (`ParseTranscriptWithLimit`) siempre | El ticker de 30 min parsearía la sesión activa completa (varios MB) solo para saltarla | Rechazada |
| (c) Solo `os.Stat` + filtra por fecha de modificación | `mtime` no distingue sesiones activas de ayer de backfills pendientes de hace un mes; pierde `--since` | Rechazada |

El transcript JSONL de CC es cronológico (append): la última línea con
`"timestamp"` ES la última actividad, y el primer cwd no-`memory/` ES la raíz
aproximada del proyecto (hallazgo 2). El probe lee:

- **head**: primeros 64KB, mínimo-unmarshal línea por línea
  (`struct{ Cwd string }`), primer `cwd` cuyo path no tiene un segmento `memory/`
  (el init de CC a veces registra el cwd de su carpeta interna de memoria).
- **tail**: últimos 64KB, última línea completa parseable con `"timestamp"`
  (RFC3339Nano; si la última línea está a medio escribir — sesión activa — se
  descarta y se toma la anterior). Línea con timestamp inválido → se prueba la
  previa; si ninguna parsea → `last` zero.

`probeTranscript(path) (cwd string, last time.Time, ok bool)`. **Fail-open**: si el
probe no puede leer `last`, NO se aplica el umbral (se procede al sync; el parse
completo del syncer tiene la verdad). Si no encuentra `cwd` no-`memory/`, se salta
el transcript con error (no se crea un proyecto bogus: `CreateSession` exige
`root_path`, y el path del directorio manglado de CC no es reversible, out of
scope).

El probe evita el parse completo SOLO en los skips de sesión activa/`--since` —
el único caso donde el parse completo es puro desperdicio (y el peor: la sesión
activa es el archivo más grande).

### D3 — Sync síncrono en el handler con budget; sin polling (YAGNI)

| Opción | Tradeoff | Decisión |
|--------|----------|----------|
| (a) Handler síncrono: `context.WithTimeout(r.Context(), scanTimeout)` (default 10 min) | Un solo endpoint, response directa con el resultado; el CLI bloquea lo que tarda el scan (que es lo que el usuario pidió) | **ELEGIDA** |
| (b) Async: handler → 202 + `scan_id` + endpoint de polling | Dos endpoints + registro en memoria + estados; over-engineering para v0.1 (el ticker NO pasa por HTTP) | Rechazada |
| (c) Síncrono sin budget | Un scan fuera de control cuelga el request para siempre | Inválida |

El único consumidor de `POST /v1/sync/claude` es el CLI manual (ADR-0011); el
ticker (lote 2) corre el scanner DIRECTAMENTE en `cmd/`, sin HTTP (SRP, G5). Como
el scan puede durar minutos y `daemon.Client` tiene un backstop de 10s
(NewClient), el CLI del comando `sync claude` usa un cliente con timeout acorde
(`daemon.NewClientWithTimeout`, default 11 min). El daemon cancela el scan si
excede `scanTimeout` (500 `internal` con mensaje claro).

### D4 — G4 guarda-races: UNIQUE detectado en el STORE + sentinel (no reanuda)

| Opción | Tradeoff | Decisión |
|--------|----------|----------|
| (a) `CreateSession` detecta el constraint (código 2067), re-consulta `SessionByExternalID` y devuelve `store.ErrAlreadySynced`; el syncer lo trata como ya-sincronizado (skip SIN agregar turnos) | El store detecta su propia condición de carrera (dueño del SQL); el syncer (que no importa modernc) solo ve el sentinel; EVITA el doble conteo | **ELEGIDA** |
| (b) `CreateSession` re-consulta y devuelve la sesión existente (éxito silencioso) | El syncer no distingue "recién creada" de "ya existía" → agrega los turnos DOS veces (doble conteo) | Rechazada |
| (c) El syncer detecta el error crudo de sqlite | `internal/claude` importaría modernc + lib, violando el layering (el SQL es del store) | Rechazada |

El check-then-insert actual (`SessionByExternalID` → `CreateSession`) es el dedupe
normal; el UNIQUE parcial `idx_sessions_external_id` (migración 0003) es el
guarda-races bajo concurrencia hook↔scanner. En `CreateSession`, ante un error del
INSERT de `sessions`:

```go
if isUniqueConstraint(err) && p.ExternalID != nil {
    if _, err2 := r.SessionByExternalID(ctx, *p.ExternalID); err2 == nil {
        return Session{}, fmt.Errorf("%w: external_id %q", ErrAlreadySynced, *p.ExternalID)
    }
}
return Session{}, fmt.Errorf("store: insert sesión: %w", err)

// patrón modernc.org/sqlite (v1.54.0): el driver devuelve *sqlite.Error con
// Code() = código extendido; UNIQUE constraint = lib.SQLITE_CONSTRAINT_UNIQUE (2067).
func isUniqueConstraint(err error) bool {
    var se *sqlite3.Error
    return errors.As(err, &se) && se.Code() == lib.SQLITE_CONSTRAINT_UNIQUE
}
```

La re-consulta verifica que el conflicto es NUESTRO índice (si la sesión no
existe, el constraint vino de otro lado → se devuelve el error original). El
syncer:

```go
sess, err := s.sessions.CreateSession(...)
if errors.Is(err, store.ErrAlreadySynced) {
    s.logf("sesión %s: ya sincronizada por proceso concurrente (skip)", p.SessionID)
    return nil // NO agrega turnos: el concurrente es dueño de la sesión
}
```

**Clave**: G4 NO reanuda el flujo normal tras el conflicto. El que perdió la
carrera se va; el que ganó persiste la sesión y sus turnos. Sin esto, doble
conteo.

### D5 — G1 timestamps reales por turno (aditivo, retrocompatible)

| Capa | Cambio | Compatibilidad |
|------|--------|----------------|
| Parser (`transcript.go`) | `transcriptLine` gana `Timestamp string` y `Cwd string`; `Turn.Timestamp time.Time` parseado con RFC3339Nano (error → zero) | Aditivo: fixtures sin timestamp → `Timestamp` zero |
| `AddRequestParams.TS` | YA lo soporta el repo (models.go:131-141; repos_requests.go:35-38: zero → `time.Now()`). El syncer solo deja de omitirlo: `TS: turn.Timestamp` | Sin cambios en el repo |
| `CreateSessionParams.StartedAt` | Nuevo campo (aditivo); el repo persiste `started_at = p.StartedAt` si no es zero, si no `time.Now().UTC()` | Retrocompatible: llamadores actuales (daemon, tests) dejan zero → Now |
| `CloseSession` | SIN cambios: `ended_at` = hora de sync | No afecta AC-1 (stats agrega por `r.ts`, repos_stats.go:104-123) |

Flujo de `SyncSession`: `startedAt := tr.Turns[0].Timestamp` (primer turno
assistant; len==0 → cero, imposible porque el `DominantModel` ya filtró) →
`CreateSession{..., StartedAt: startedAt}` → por turno `AddRequest{TS: turn.Timestamp}`.
Esto es lo que hace válida la comparación por día de AC-1: sin (a), TODO el costo
del backfill aterriza en el día del sync.

### D6 — Endpoint `POST /v1/sync/claude` + `Deps.Scanner` (seam ADR-0008)

| Opción | Tradeoff | Decisión |
|--------|----------|----------|
| (a) `daemon.Deps.Scanner` REQUERIDO, tipado como interfaz `ClaudeScanner` definida en `daemon/interfaces.go` con métodos que usan tipos de `claude` | Fail-fast de composición (patrón de los otros deps); daemon importa claude (precedente: `wallet.Pricer`); tests inyectan scanner real sobre dir temp | **ELEGIDA** |
| (b) Scanner opcional (nil → ruta no registrada) | La ruta del contrato dependería del wiring del momento; gap de composición silencioso | Rechazada |

El endpoint es del CONTRATO (como `/v1/stats`): se registra SIEMPRE en
`Server.routes()` — no hay flag para el endpoint, solo para el ticker. El `New`
panica si `Deps.Scanner` es nil (error de composición, ADR-0008). Los DTOs viven
en `api.go` (única fuente de verdad, ADR-0011); `Client.SyncClaude` los transporta.
`--project` filtra por prefijo del cwd derivado (D9); `--since` limita a
transcripts con actividad posterior; `--force` ignora el umbral (mantiene el
dedupe por `external_id`, duro incluso con `--force`, out of scope).

### D7 — Ticker 30 min en `cmd/` (SRP, G5): loop extraído e inyectable

| Opción | Tradeoff | Decisión |
|--------|----------|----------|
| (a) `runScanLoop(ctx, interval, scanner, logger)` en `cmd/memwallet`, con `interval` y un `scanRunner` (interfaz local) inyectables | El paquete daemon queda HTTP puro; los tests corren el loop con `interval=1ms` y un spy sin esperar 30 min reales | **ELEGIDA** |
| (b) Ticker dentro de `internal/daemon` | Daemon con lógica de scheduling (viola SRP, G5) | Rechazada |
| (c) `time.After` en loop infinito | Menos idioma; el `time.Ticker` con `Stop` en `ctx.Done()` es el patrón canónico | Rechazada |

```go
type scanRunner interface {
    Run(ctx context.Context, opts claude.ScanOptions) (claude.ScanResult, error)
}

func runScanLoop(ctx context.Context, interval time.Duration, scanner scanRunner, logger *log.Logger) {
    ticker := time.NewTicker(interval)
    defer ticker.Stop()
    for {
        select {
        case <-ctx.Done():
            return
        case <-ticker.C:
            res, err := scanner.Run(ctx, claude.ScanOptions{Threshold: defaultScanThreshold})
            if err != nil {
                logger.Printf("memwallet: scan-claude: %v", err)
            } else {
                logger.Printf("memwallet: scan-claude: %d escaneados, %d sincronizados, %d salteados, %d errores",
                    res.Scanned, res.Synced, res.Skipped, res.Errors)
            }
        }
    }
}
```

Flags en `runDaemon`: `--scan-claude` (bool, off default) y
`--scan-claude-interval` (duration, default 30m). Se lanza `go runScanLoop(...)`
solo si el flag está on; el `ctx` de `signal.NotifyContext` (SIGINT/SIGTERM) lo
detiene con el daemon. Reutiliza el MISMO scanner inyectado en `daemon.Deps`.
`scanRunner` se define en `cmd/` (lado consumidor): `*claude.Scanner` la
implementa; los tests del loop usan un spy.

### D8 — `paths.ClaudeProjectsPath()` patrón `dataDirFor` (ADR-0012)

```go
const envClaudeProjectsOverride = "MEMWALLET_CLAUDE_PROJECTS"

func ClaudeProjectsPath() (string, error)            { return claudeProjectsPathFor(runtime.GOOS, os.Getenv) }
func claudeProjectsPathFor(goos string, getenv func(string) string) (string, error) {
    if p := getenv(envClaudeProjectsOverride); p != "" {
        return p, nil
    }
    home, err := userHome(goos, getenv)
    if err != nil {
        return "", err
    }
    return filepath.Join(home, ".claude", "projects"), nil
}
```

`%USERPROFILE%\.claude\projects` en Windows, `$HOME/.claude/projects` en Unix/WSL
(mismo criterio que `ClaudeSettingsPath`). El override permite tests con
directorios temporales y el scanner inyecta su propio `ProjectsDir` ("" → este
path).

### D9 — cwd aproximado (primer no-`memory/`) vs root_path exacto

El cwd del transcript es el cwd REAL de CC (línea `subtype:"init"`), pero puede
apuntar a un subdirectorio del repo (CC se abrió desde una subcarpeta) o a la
carpeta `memory/` interna. La raíz del proyecto se aproxima como el PRIMER cwd
cuyo path no tiene un segmento `memory/`.

**Limitación documentada**: el `root_path` del proyecto es este cwd aproximado, no
necesariamente la raíz del repo. Consecuencias:

- El upsert de proyecto por `root_path` puede fragmentar proyectos si un repo se
  abrió desde varios subdirectorios (dos `root_path` → dos proyectos).
- `--project <path>` usa match por PREFIJO del cwd (`strings.HasPrefix`) para
  tolerar subdirectorios: `--project C:\repo` matchea `C:\repo`, `C:\repo\sub` y
  `C:\repo\.claude`. Un cwd NO relacionado con el filtro se salta.
- Se descarta revertir el mangling del nombre de directorio de CC (no reversible
  de forma confiable, out of scope).

## Data Flow

### Scan completo

```
Scanner.Run(ctx, opts)
  projectsDir := s.projectsDir            // "" → paths.ClaudeProjectsPath()
  dirs := glob(projectsDir + "/*")
  for each project dir:
    files := glob(dir + "/*.jsonl")       // SOLO main (maxdepth 1, G6)
    for each file:
      scanned++
      sessionID := stem(file)
      ── SessionByExternalID(sessionID) ── existe? → skipped++ (ya sincronizada)
      cwd, last := probeTranscript(file)  // head 64KB + tail 64KB (D2)
      │
      ├─ opts.Since != 0 && last < since  → skipped++ (backfill window)
      ├─ !Force && last != 0 && now-last < threshold → skipped++ (posible activa, G2)
      ├─ Project != "" && !HasPrefix(cwd, project)   → skipped++ (D9)
      └─ (pasa filtros)
           ├─ DryRun → synced++; Sessions+=sessionID; continue   // sin escrituras
           └─ syncer.SyncSession(ctx, {SessionID, TranscriptPath: file, Cwd: cwd})
                │
                ├─ ErrTranscriptTooLarge → skipped++ (best-effort, no crash)
                ├─ ErrAlreadySynced      → skipped++ (race hook↔scanner, G4)
                ├─ otro error            → errors++ + log (best-effort R4)
                └─ nil                   → synced++; Sessions+=sessionID
  return ScanResult{Scanned, Synced, Skipped, Errors, Sessions}
```

### Sync con timestamps (G1)

```
SyncSession(ctx, {SessionID, TranscriptPath, Cwd})
  tr, err := ParseTranscriptWithLimit(path, maxLines)   // Turn.Timestamp por línea (aditivo)
  model := tr.DominantModel();  model == "" → return     // cero turnos: no se crea sesión
  SessionByExternalID(sessionID) → existe → return       // dedupe normal (check-then-insert)
  startedAt := tr.Turns[0].Timestamp                     // zero → time.Now() en el repo
  CreateSession{..., StartedAt: startedAt}
  for turn in tr.Turns:
    AddRequest{SessionID, TS: turn.Timestamp, tokens..., CostUSD, CacheHit}  // zero → Now
  CloseSession(sess.ID, "")                              // ended_at = hora de sync (no afecta AC-1)
```

### Guarda-races UNIQUE (G4)

```
hook SessionEnd  ──┐
                   ├── SessionByExternalID → no existe (ambos)
scanner ticker  ───┘
  hook:   CreateSession → INSERT ok → turnos → close        (ganador)
  scan:   CreateSession → INSERT → SQLITE_CONSTRAINT_UNIQUE (2067)
                          │ re-query SessionByExternalID → existe
                          └─ return store.ErrAlreadySynced
          SyncSession: errors.Is → log "ya sincronizada" → return nil  (sin turnos: NO doble conteo)
```

## Interfaces / Contracts

```go
// internal/claude/scanner.go
type ScannerDeps struct {
    Syncer      *Syncer  // reutiliza parse + sync + pricing + G4 (D1)
    Logger      *log.Logger
    ProjectsDir string   // "" → paths.ClaudeProjectsPath() (testeable)
}

type ScanOptions struct {
    Project   string        // filtro por prefijo del cwd derivado (D9)
    Since     time.Time     // zero → sin filtro
    Force     bool          // ignora el umbral de actividad (mantiene dedupe)
    Threshold time.Duration // 0 → defaultScanThreshold (24h)
    DryRun    bool          // solo contabiliza, sin escrituras
}

type ScanResult struct {
    Scanned  int      // transcripts main evaluados
    Synced   int      // sesiones sincronizadas (o candidatas en DryRun)
    Skipped  int      // ya sincronizadas + umbral + since + project + too large + race
    Errors   int      // errores de scan/parse no recuperables
    Sessions []string // session_ids de las synced (o candidatas en DryRun)
}

type Scanner struct{ ... }
func NewScanner(deps ScannerDeps) *Scanner
func (s *Scanner) Run(ctx context.Context, opts ScanOptions) (ScanResult, error)
func probeTranscript(path string) (cwd string, last time.Time, ok bool)

// internal/claude/transcript.go (aditivo)
type Turn struct {
    RequestID, Model            string
    InputTokens, OutputTokens   int
    CacheReadInputTokens        int
    CacheCreationInputTokens    int
    Timestamp                   time.Time // RFC3339Nano del transcript; zero si no viene
}

// internal/claude/sync.go (aditivo)
type SyncParams struct { SessionID, TranscriptPath, Cwd string }
// CreateSession pasa StartedAt; addTurn pasa TS: turn.Timestamp.

// internal/store (aditivo)
var ErrAlreadySynced = errors.New("store: sesión ya sincronizada (external_id duplicado)")

type CreateSessionParams struct {
    ProjectName string
    RootPath    string
    Agent       string
    Model       string
    ExternalID  *string
    StartedAt   time.Time // zero → time.Now().UTC()
}

// internal/daemon/interfaces.go (seam ADR-0008)
type ClaudeScanner interface {
    Run(ctx context.Context, opts claude.ScanOptions) (claude.ScanResult, error)
}

// internal/daemon/api.go — DTOs del contrato (una sola fuente de verdad)
type SyncClaudeRequest struct {
    DryRun         bool   `json:"dry_run"`
    Project        string `json:"project"`
    Since          string `json:"since"`           // RFC3339, "" = sin filtro
    Force          bool   `json:"force"`
    ThresholdHours int    `json:"threshold_hours"` // 0 → default 24h
}
type SyncClaudeResponse struct {
    Scanned  int      `json:"scanned"`
    Synced   int      `json:"synced"`
    Skipped  int      `json:"skipped"`
    Errors   int      `json:"errors"`
    Sessions []string `json:"sessions"`
}

// internal/daemon/client.go
func NewClientWithTimeout(baseURL string, timeout time.Duration) *Client // NewClient = 10s
func (c *Client) SyncClaude(ctx context.Context, req SyncClaudeRequest) (SyncClaudeResponse, error)

// cmd/memwallet/cli.go
const defaultScanThreshold = 24 * time.Hour
const defaultScanInterval = 30 * time.Minute
const scanTimeout = 10 * time.Minute            // budget del handler
const syncClaudeClientTimeout = 11 * time.Minute // cliente del CLI sync (headroom)
func runScanLoop(ctx context.Context, interval time.Duration, scanner scanRunner, logger *log.Logger)
func cmdSyncClaude(ctx context.Context, args []string, newClient func() *daemon.Client, stdout io.Writer) error
```

## Config / habilitación

1. **Comando manual** (`sync claude`): siempre disponible contra un daemon
   corriendo. Flags: `--dry-run`, `--project <path>`, `--since RFC3339`,
   `--force`, `--threshold <horas>`.
2. **Ticker** (`--scan-claude`, off default): registra el escaneo periódico en el
   daemon. `--scan-claude-interval` (default 30m). Flag SEPARADO de
   `--hooks-claude` (SRP: poder escanear sin hooks y viceversa, G5).

## Errores

| Caso | Comportamiento |
|------|----------------|
| Transcript > 200k líneas (22MB típico) | `ErrTranscriptTooLarge` → `skipped++` + log (no-crash, best-effort R4) |
| Probe sin `cwd` no-`memory/` | `errors++` + log + skip (no crea proyecto bogus) |
| Probe sin `last` legible | Fail-open: NO aplica umbral ni `--since`, procede al sync (el parse completo tiene la verdad) |
| `since` no-RFC3339 / `threshold_hours` < 0 | 400 `bad_request` |
| Scan excede `scanTimeout` (10 min) | 500 `internal` "scan: excedió el presupuesto" |
| DB caída / error de repo | `errors++` + log, seguir (best-effort R4) |
| UNIQUE race hook↔scanner | `ErrAlreadySynced` → skip, sin doble conteo (G4) |
| `projectsDir` inexistente | 0 resultados, sin error (mismo criterio que el glob de subagentes) |
| `--force` robó un `external_id` activo | Riesgo aceptado (G2): borrar la sesión backfilleada con DELETE manual por `external_id` y dejar que el `SessionEnd` real la cree |

## Testing Strategy

| Archivo | Casos table-driven |
|---------|--------------------|
| `internal/claude/scanner_test.go` (nuevo) | Glob SOLO main (subagents/tool-results excluidos); dedupe por external_id; umbral 24h salta sesión con actividad reciente y `--force` la sincroniza; `--since` filtra; `--project` filtra por prefijo de cwd; dry-run no escribe (fakes sin llamadas); `ErrTranscriptTooLarge` → skip sin crash (MaxLines chico inyectado); cwd = primer no-`memory/`; probe head/tail con fixture (última línea con timestamp); cwd ausente → skip+error; projectsDir inexistente → 0 sin error |
| `internal/claude/transcript_test.go` | `Turn.Timestamp` parseado (RFC3339Nano con ms); fixture sin timestamp → zero; timestamp inválido → zero |
| `internal/claude/sync_test.go` | addTurn registra `TS` real (fake registra params); `StartedAt` = primer turno; `CreateSession → ErrAlreadySynced` → skip sin turnos (G4) |
| `internal/store/repos_sessions_test.go` | `CreateSession` con `StartedAt` explícito persiste ese valor; zero → Now; segundo `CreateSession` con el MISMO external_id → `ErrAlreadySynced` (re-query verifica) |
| `internal/paths/paths_test.go` | `ClaudeProjectsPath` Windows/Unix/override `MEMWALLET_CLAUDE_PROJECTS` |
| `internal/daemon/contract_test.go` | Shape de `POST /v1/sync/claude` con `strictDecode` (request/response exactos, `sessions` incluido); 400 `since` inválido; 400 `threshold_hours` negativo; scan real sobre dir temp → 200 con conteos |
| `cmd/memwallet/cli_test.go` | `sync claude --dry-run` lista sesiones (exit 0); re-run real idempotente (0 synced); flags parse; `--scan-claude` off default; `TestRunScanLoop` con interval 1ms + spy + ctx cancelado |

Fixtures: strings inline (helpers existentes `assistantLine`/`writeTranscript` +
líneas `system/init` con `cwd`/`timestamp`) + dirs temporales para el glob.

## File Changes

| File | Acción | Descripción |
|------|--------|-------------|
| `internal/claude/scanner.go` | Crear | `Scanner`, `ScanOptions/Result`, `Run`, `probeTranscript` |
| `internal/claude/scanner_test.go` | Crear | Tests table-driven del scanner |
| `internal/claude/transcript.go` | Modificar | `Turn.Timestamp` + `Timestamp/Cwd` en `transcriptLine` (aditivo) |
| `internal/claude/transcript_test.go` | Modificar | Casos de timestamp |
| `internal/claude/sync.go` | Modificar | `StartedAt`/`TS` reales; manejo de `ErrAlreadySynced` (G4) |
| `internal/claude/sync_test.go` | Modificar | Fakes registran TS/StartedAt; test G4 |
| `internal/store/store.go` | Modificar | sentinel `ErrAlreadySynced` |
| `internal/store/models.go` | Modificar | `CreateSessionParams.StartedAt` |
| `internal/store/repos_sessions.go` | Modificar | INSERT con `StartedAt`; `isUniqueConstraint` + re-query (G4) |
| `internal/store/repos_sessions_test.go` | Modificar | Tests de StartedAt y G4 |
| `internal/paths/paths.go` | Modificar | `ClaudeProjectsPath()` |
| `internal/paths/paths_test.go` | Modificar | Tests del path |
| `internal/daemon/api.go` | Modificar | DTOs `SyncClaudeRequest/Response` + `handleSyncClaude` |
| `internal/daemon/client.go` | Modificar | `SyncClaude` + `NewClientWithTimeout` |
| `internal/daemon/server.go` | Modificar | `Deps.Scanner` (seam ADR-0008) + ruta |
| `internal/daemon/interfaces.go` | Modificar | `ClaudeScanner` |
| `internal/daemon/helpers_test.go` | Modificar | `setupDaemon` con scanner real sobre dir temp |
| `internal/daemon/contract_test.go` | Modificar | Contrato del endpoint |
| `cmd/memwallet/cli.go` | Modificar | `sync claude` + flags `--scan-claude`/`--scan-claude-interval` + `runScanLoop` |
| `cmd/memwallet/cli_test.go` | Modificar | Tests del CLI y del loop |
| `docs/adr/0014-sync-claude-backfill.md` | Crear | ADR del cambio |
| `openspec/changes/sync-claude-backfill/state.yaml` | Modificar | design: done |

## Migration / Rollout

- **Sin migraciones**: timestamps aditivos (`StarteAt` zero → Now, `Turn.Timestamp`
  zero → Now); no cambia el esquema.
- **Aditivo y retrocompatible**: `--scan-claude` off default; `sync claude` es
  manual → cero cambio de comportamiento en v0.1 sin activarlo. El syncer del hook
  no cambia de contrato.
- **Idempotente**: re-ejecutar el escaneo no duplica (dedupe por `external_id` +
  G4). Sesiones backfilleadas erróneas se eliminan con DELETE manual por
  `external_id` (script, sin tocar esquema).
- **Rollback**: el endpoint se quita sin tocar handlers del contrato
  (`Server.Register` solo agrega, ADR-0008); si un `--force` robó un `external_id`
  activo, borrar la sesión backfilleada y dejar que el `SessionEnd` real la cree.

## ADR-0014 — esbozo

`docs/adr/0014-sync-claude-backfill.md`: contexto (bug CC #30217/#20612/#14760:
transcript con otro UUID; hook subcuenta) · decisiones: scanner glob main jsonl
maxdepth 1; dedupe `external_id` + guarda-races UNIQUE (código 2067, sentinel
`ErrAlreadySynced`); umbral de actividad 24h (G2); timestamps reales por turno
(`r.ts`) y `started_at` real (G1); cwd aproximado primer no-`memory/` (limitación
`--project`); endpoint `POST /v1/sync/claude` + `Client.SyncClaude` (ADR-0011);
ticker 30 min `--scan-claude` en `cmd/` (SRP/G5); `paths.ClaudeProjectsPath()`
(ADR-0012); riesgo `sonnet-5` con `date_expires: 2026-08-31` (ADR-0005): el
backfill de julio puede quedar con `cost_usd NULL` al expirar — verificar/editar
la tarifa al expirar.

## Open Questions

- Líneas `isCompactSummary` (post-compactación) con usage cuentan como turno
  normal (heredado del design de hooks): vigilar en dogfooding si inflan el
  backfill.
- El umbral de 24h asume que el transcript es cronológico (append): validado en
  la exploración, pero si CC algún día reordena/escribe no-linealmente, `last`
  del probe quedaría mal — el fail-open (D2) degrada a "siempre sincronizar".
