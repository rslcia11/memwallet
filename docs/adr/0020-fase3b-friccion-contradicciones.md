# ADR-0020: Fase 3B — Detector de Fricción, Extractor LLM Opcional, Contradicciones y Git Team Sync

- **Estado**: Aceptado (2026-12-18)
- **Contexto**: Cerrada Fase 3A (`ADR-0019`, sprints SCRUM, decay Ebbinghaus/ACT-R, FTS5 y framing XML anti-poisoning), el paso siguiente del `DOCUMENTO_MAESTRO.md` es convertir fricción repetida de sesiones en conocimiento reutilizable sin comprometer la premisa local-first ni filtrar secretos al configurar un LLM opcional.

## Decisiones

1. **LLM apagado por defecto, opt-in agnóstico vía OpenAI-compatible (`internal/llm`)**:
   - `llm.FromEnv(os.Getenv)` retorna `llm.NoopClient{}` salvo que existan `MEMWALLET_LLM_URL` y `MEMWALLET_LLM_MODEL` (y opcional `MEMWALLET_LLM_API_KEY`).
   - El cliente usa exclusivamente `net/http` de la librería estándar (cero SDKs pesados, cero CGo), limita respuestas con `io.LimitReader(..., 1 MiB)`, reintenta una vez ante errores transitorios (`429`/`5xx`/red) y expone `StripCodeFence` para normalizar JSON envuelto en markdown.

2. **Detector estructural de fricción + extractor con redacción obligatoria (`internal/friction`, `internal/claude/events.go`, `internal/extractor`)**:
   - `claude.ParseToolEvents` extrae llamadas `tool_use`/`tool_result` de JSONL de Claude Code en modo fail-soft reutilizando `DefaultMaxLines` / `maxScanLineBytes` / `ErrTranscriptTooLarge`.
   - `friction.Detector` evalúa 4 señales estructurales: `repeated_error` (normalizando rutas, `:línea:col` y hex), `edit_rollback`, `search_thrashing` y `consecutive_failures`, persistiendo episodios en la tabla `episodes` (`0006_fase3b_episodes_team.sql`).
   - `extractor.Service` ejecuta `redact.Redact` obligatoriamente sobre `Summary`, `Signals` y `TranscriptTail` ANTES de armar cualquier prompt LLM; si el LLM está deshabilitado o falla, degrada de forma determinista a una lección local sin error.

3. **Resolución de contradicciones y linaje (`internal/memory/contradiction.go`, `internal/store/repos_memories.go`)**:
   - `ResolveContradictions` consulta hasta 5 candidatos activos en el proyecto vía FTS5 BM25 (`MatchAny: true` con `SanitizeFTSQueryAny` para evitar `AND` rígido sobre frases largas) e invalida con `SupersedeMemory` solo cuando el juez dictamina `contradicts` o `refines` con `confidence >= 0.75`. Nunca borra filas (`invalidated_at`, `invalidated_by`).
   - Se exponen comandos manuales `memory supersede` y `memory history` (`MemoryHistory` recorre predecesoras y sucesoras con guard de ciclos y tope de profundidad 50).

4. **Git Team Sync determinista e idempotente (`internal/syncgit`)**:
   - `.memwallet/memory.jsonl` exporta memorias activas duraderas (excluyendo `scope='session'`) de forma atómica (`CreateTemp` + `Sync` + `Rename`) y determinista por `(created_at, content_hash)` tras volver a redactar.
   - El índice `idx_memories_project_hash` en SQLite es parcial **no-unique** (proyectos locales admiten memorias manuales repetidas según `TestListMemories`); la idempotencia al importar se garantiza con `ExistsByHash`, re-redacción vía `redact.Redact` y re-etiquetado anti-poisoning vía `memory.Service.SaveMemory`.

5. **Contratos HTTP `/v1` aditivos**:
   - Los DTOs existentes verificados por `contract_test.go` (`DisallowUnknownFields`) no se alteran; todas las capacidades de Fase 3B viven en nuevas rutas (`/v1/episodes/analyze`, `/v1/episodes`, `/v1/memories/{id}/invalidate`, `/v1/memories/{id}/history`, `/v1/memories/export`, `/v1/memories/import`).

## Consecuencias

- En modo 100% offline/local-first, `memwallet` detecta fricción, extrae lecciones redactadas, mantiene historial/supersede de memorias y sincroniza por Git sin configurar ningún proveedor externo.
- Al activar `MEMWALLET_LLM_URL` + `MEMWALLET_LLM_MODEL`, la extracción de lecciones y el arbitraje de contradicciones ganan criterio semántico manteniendo la redacción de secretos garantizada en frontera.
