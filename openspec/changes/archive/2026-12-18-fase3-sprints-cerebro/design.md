# Design: fase3-sprints-cerebro (Fase 3A)

## Technical Approach

Implementación pura en Go (cero dependencias externas, cero CGo) dividida en:
1. **Persistencia aditiva (`0005_fase3_sprints_fts5.sql`)**: completa el ciclo SCRUM sobre la tabla `sprints` ya existente, agrega `memories.sprint_id` e indexa `memories(content, tags)` con FTS5 external-content + triggers.
2. **Dominio desacoplado (`internal/sprint`, `internal/memory`)**: matemática determinística de decay (`ComputeVitality`), guard anti-poisoning (`Inspect`), y servicio SCRUM consumiendo interfaces chicas en el lado consumidor.
3. **Superficies aditivas**: nuevas rutas `/v1/sprints/*` y `/v1/memories/search`, 5º tool MCP `memory_search`, y render XML cache-aware en `RenderContextEnvelope` + `shim.mjs`, manteniendo intactos los response DTOs congelados en `contract_test.go`.

## Architecture Decisions

| Decision | Choice | Alternatives | Tradeoff / Rationale |
|----------|--------|--------------|----------------------|
| Modelo de decay | Ebbinghaus + ACT-R en Go puro (`S = S0(scope) + 2*hits`, `R = exp(-t/S)`, `V = clamp(conf * R * (1 + 0.15*ln(1+hits)))`) | `exp()` directo en SQL | Portátil en todas las builds SQLite, determinístico con `now` inyectado y testeable sin DB |
| Búsqueda full-text | SQLite FTS5 (`unicode61 remove_diacritics 2`) + re-rank Go `BM25 × vitality` | Embeddings + `sqlite-vec` | Cero CGo/ONNX/API en Slice 3A; match exacto en paths, errores y español; RRF vectorial entra limpio en 3B |
| Unicidad de sprint activo | `CREATE UNIQUE INDEX idx_sprints_active_project ON sprints(project_id) WHERE status = 'active'` | Chequeo solo en Go | Invariante atómico ante concurrencia (mismo idioma SQLite que `idx_sessions_external_id`) |
| Defensa anti-poisoning | Defensa en profundidad: `guard.go` (escribe tag `injection_suspect`) + XML declarativo con escape de `</` | Solo XML o rechazo 422 duro | XML solo es vulnerable a delimiter breakout (OWASP LLM01); flag+neutralización preserva fail-soft R4 |
| Compatibilidad `/v1` | Endpoints nuevos + poblar `ContextEnvelope.Stable` / `Dynamic` existentes | Modificar `RequestResponse` / `StatsResponse` | `contract_test.go` (`DisallowUnknownFields`) sigue 100% verde sin tocarlo |

## Data Flow

```
  CLI (`sprint`, `memory search`) / MCP (`memory_search`) / Shim (`shim.mjs`)
                                  │  HTTP /v1 (loopback)
                                  ▼
                     internal/daemon (api.go + render.go)
                       ├── POST /v1/sprints, /close, /report ──► sprint.Service
                       ├── GET /v1/memories/search           ──► memory.Service.Search
                       ├── POST /v1/memories                 ──► redact ─► guard ─► store
                       └── GET /v1/context                   ──► Stable(project) + Dynamic(session) + RecordHits
                                                                      │
                                                                      ▼
                                                       internal/store (SQLite + FTS5)
```

## File Changes

| File | Action | Description |
|------|--------|-------------|
| `internal/store/migrations/0005_fase3_sprints_fts5.sql` | Create | `memories.sprint_id`, `idx_sprints_active_project`, `memories_fts` + triggers + rebuild |
| `internal/store/models.go` | Modify | Structs `Sprint`, `SprintReport`, `SprintSessionStat`, `MemorySearchHit`, `SprintID` en `Memory` |
| `internal/store/repos_sprints.go` | Create | `StartSprint`, `ActiveSprint`, `CloseSprint`, `SprintReport`, `AutoSprintID` |
| `internal/store/repos_sessions.go` | Modify | Auto-asociación a sprint activo en `CreateSession` |
| `internal/store/repos_memories.go` | Modify | `RecordHits`, `SearchMemories` (FTS5 sanitizado), `StableMemories`, `PromoteMemory`, `ArchiveMemory`, `SprintMemories` |
| `internal/memory/decay.go` | Create | `ComputeVitality`, `DecayConfig`, `EvaluateRetrospective` |
| `internal/memory/guard.go` | Create | `Inspect` (patrones de prompt injection), tag `injection_suspect`, `EscapeXMLText` |
| `internal/memory/service.go` | Modify | Integrar `Guard` en `SaveMemory`, `Search`, `Context` (`Stable`+`Dynamic`+`RecordHits`) |
| `internal/sprint/service.go` | Create | `Start`, `Active`, `Close` (ejecuta retrospectiva + decay), `Report` (burndown + ahorro caché) |
| `internal/daemon/api.go`, `client.go`, `render.go` | Modify | Endpoints `/v1/sprints/*`, `/v1/memories/search`, render XML declarativo cache-aware |
| `internal/mcpserver/server.go`, `tools.go` | Modify | 5º tool `memory_search` |
| `internal/opencode/shim/shim.mjs` | Modify | Espejo XML `renderEnvelope` leyendo `stable` + `dynamic` |
| `cmd/memwallet/cli.go` | Modify | `sprint start|status|close|report` + `memory search` |
| `docs/adr/0019-fase3-cerebro-deterministico.md` | Create | ADR consolidando decisiones de Slice 3A |

## Interfaces / Contracts

- **`memory.DecayConfig`**: `BaseStability(project=30d, sprint=7d, session=2d)`, `PromoteMinHits=2`, `PromoteMinVitality=0.60`, `ArchiveMaxVitality=0.25`.
- **`memory.Guard`**: `Inspect(content string) GuardResult` (`Suspect bool`, `Reasons []string`). Si `Suspect`, agrega tag `"injection_suspect"` y marca `trust="untrusted"` en render.
- **`sprint.Service`**: interfaces chicas (`SprintRepo`, `MemoryLifecycleRepo`, `ProjectResolver`) con reloj `now func() time.Time` inyectable.
- **Endpoints HTTP nuevos**:
  - `POST /v1/sprints` (`{root_path, project_name?, goal}`) → `201` / `409`
  - `GET /v1/sprints/active?root_path=` → `200` / `404`
  - `POST /v1/sprints/{id}/close` → `200` (sprint cerrado + `promoted_count` + `archived_count`)
  - `GET /v1/sprints/{id}/report` → `200` (`SprintReport` con burndown y métricas)
  - `GET /v1/memories/search?q=&project_id=&limit=` → `200`

## Testing Strategy

| Layer | What to Test | Approach |
|-------|--------------|----------|
| Unit | `decay.go`, `guard.go`, `sprint/service.go`, sanitizador FTS5 | Table-driven con reloj inyectado |
| Store | Migración `0005` sobre DB con datos previos, FTS5 diacríticos, `UNIQUE` sprint activo | SQLite temp file + `TestMigrateUpgradeKeepsData` |
| API / Contract | Nuevos endpoints `/v1/sprints/*`, `/v1/memories/search`, `Stable+Dynamic` XML, breakout test | `httptest`/daemon real; `contract_test.go` sin tocar |
| MCP & Shim | `memory_search` en `tools_test.go`; `shim_test.go` + `node --check` | Table-driven + verificación espejo XML |

## Migration / Rollout

Migración `0005_fase3_sprints_fts5.sql` ejecuta `ALTER TABLE`, crea índice parcial + `memories_fts` + triggers, y corre `INSERT INTO memories_fts(memories_fts) VALUES('rebuild')` para indexar memorias existentes en la misma transacción.

## Open Questions

1. **Umbrales de retrospectiva (`PromoteMinHits=2`, `PromoteMinVitality=0.60`, `ArchiveMaxVitality=0.25`)**: ¿los dejamos fijos como defaults en Slice 3A (y configurables en YAML después) o querés flags ya en `sprint close`?
2. **Política ante `injection_suspect` en `guard.go`**: ¿preferís **flag + neutralización** (persiste con tag `injection_suspect` + `trust="untrusted"` y escape XML, fail-soft R4) o **rechazo duro `422`** en `POST /v1/memories`?
