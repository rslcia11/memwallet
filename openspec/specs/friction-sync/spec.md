# Specification: fase3b-friccion-contradicciones (Fase 3B)

## Purpose

Especifica los requisitos para detección estructural de fricción, extracción de lecciones con redacción previa, resolución temporal de contradicciones sin $O(n^2)$, y sincronización git de memorias de equipo.

## ADDED Requirements

### Domain 1 — Structural Friction & Episodes (`friction`)

#### Requirement: REQ-F1 Detección estructural de fricción
The system MUST detect friction episodes from normalized tool events using structural signals (`consecutive_tool_errors`, `repeated_error_signature`, `file_churn`, `identical_tool_repeat`), open an episode when friction score reaches `>= 2.0`, and close it as `resolved=true` once clean non-error execution resumes.

##### Scenario: Error loop resolved by edit and passing check
- GIVEN a sequence of 2+ tool errors on the same command/file followed by an edit and a clean pass
- WHEN `friction.Detector` processes the stream
- THEN one closed episode with `resolved=true`, `friction_score >= 2.0`, and populated `signals_json` MUST be returned.

##### Scenario: Clean session produces no episodes
- GIVEN a sequence of tool calls without errors or churn
- WHEN `friction.Detector` processes the stream
- THEN zero episodes MUST be opened.

#### Requirement: REQ-F2 Minería de eventos de Claude Code
`internal/claude/events.go` MUST extract `tool_use` and `tool_result` blocks from Claude JSONL transcripts into `ToolEvent` records without altering `ParseTranscript` token billing, skipping malformed lines fail-soft.

##### Scenario: Mixed valid and corrupted JSONL lines
- GIVEN a Claude transcript containing `tool_use`, `tool_result` (`is_error: true/false`), and a corrupted JSON line
- WHEN parsed by the event extractor
- THEN valid tool events are returned in chronological order and corrupted lines are skipped without error.

---

### Domain 2 — Lesson Extraction & LLM Boundary (`extractor`)

#### Requirement: REQ-E1 Redacción previa y extracción fail-soft
Before calling any `llm.Client`, the extractor MUST pass all episode text through `redact.Redact` so raw secrets NEVER leave the host. If no LLM is configured or the LLM fails/returns invalid JSON, the extractor MUST fall back to deterministic structured lesson extraction.

##### Scenario: Secret redacted before LLM prompt
- GIVEN a resolved friction episode containing `sk-ant-...` or a Postgres URI
- WHEN extraction runs
- THEN the prompt passed to `llm.Client` MUST contain placeholders (`{{ANTHROPIC_KEY}}`, `{{DB_URI}}`) and NEVER raw secrets.

##### Scenario: LLM failure degrades to deterministic fallback
- GIVEN an `llm.Client` returning HTTP 500 or malformed JSON
- WHEN extracting a lesson from a resolved episode
- THEN a valid structured lesson (`type='lesson'`, summary, tags) MUST still be returned without error.

---

### Domain 3 — Temporal Contradiction Resolution (`contradictions`)

#### Requirement: REQ-C1 Top-K FTS5 y linaje temporal auditable
On resolving contradictions for a new memory `M_new`, the system MUST fetch at most `K=5` active candidates from the same `project_id` via FTS5. When `M_new` supersedes `M_old` (via LLM judge with `confidence >= 0.75` or manual `supersede`), the system MUST set `M_old.invalidated_at = now` and `M_old.invalidated_by = M_new.ID`, NEVER deleting rows physically. `history` MUST traverse the supersession chain.

##### Scenario: Contradiction invalidates old memory with lineage
- GIVEN active memory #10 `"usar SQLite con CGO_ENABLED=1"` and new memory #11 `"nunca usar CGo, usar modernc.org/sqlite"`
- WHEN contradiction resolution marks `contradicts` (`confidence=0.92`)
- THEN memory #10 has `invalidated_at != nil` and `invalidated_by = 11`, and `history(10)` returns `[10 -> 11]`.

##### Scenario: Independent memory leaves candidate active
- GIVEN a candidate memory that is `independent` or `complements`
- WHEN contradiction resolution runs
- THEN the existing memory MUST remain active (`invalidated_at IS NULL`).

---

### Domain 4 — Git-Backed Team Memory Sync (`team`)

#### Requirement: REQ-T1 Export determinístico e Import idempotente y sanitizado
`memory export` MUST write active `scope='project'` memories as deterministic JSONL (sorted by `created_at, content_hash`) with `content_hash = sha256(type|scope|content)`. `memory import` MUST deduplicate by `content_hash` per project and MUST pass imported content through `redact.Redact` and `memory.InspectContent`.

##### Scenario: Idempotent re-import and untrusted input sanitization
- GIVEN an exported `.memwallet/memory.jsonl` plus a manually added entry containing a secret and prompt-injection text
- WHEN `memory import` runs twice
- THEN the second run imports 0 duplicates, and the untrusted entry is persisted redacted and tagged `injection_suspect`.
