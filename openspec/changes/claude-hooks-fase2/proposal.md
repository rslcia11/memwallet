# Proposal: claude-hooks-fase2 — hooks de Claude Code para memwallet

## Intent

RF-14 (contabilidad de Claude Code) quedó diferida en v0.1 (ADR-0010, esqueleto off por defecto). Fase 2 (dogfooding) activa la captura real de costos/tokens de sesiones de Claude Code, del mismo modo que el shim ya captura las de opencode. Problema de fondo: los hooks de CC NO exponen tokens en sus payloads (feature requests #54673, #66564, #55506, #52089, #50883, todos cerrados; envs CLAUDE_TOKENS_* inexistentes). La única fuente completa es el transcript JSONL. Hoy el founder usa ambos agentes: sin esto, las sesiones de CC quedan fuera del wallet y la Fase 2 queda incompleta.

## Scope

### In Scope

- **Parser de transcripts** (`internal/claude/transcript.go`): scanline JSON de `~/.claude/projects/<proyecto>/<session-uuid>.jsonl` + subagents, acumula usage por turno assistant, filtros (type=="assistant" + usage presente, descartar `<synthetic>`), dedupe por message.id/requestId. Main + subagents (requestIds disjuntos — hallazgo ccusage).
- **Sync al daemon** (`internal/claude/sync.go`): registrar sesión daemon (agent="claude-code", key dedupe = sessionId del transcript) → POST `/v1/sessions/{id}/requests` 1 por turno (D1) → close. Reutiliza `internal/wallet/normalize.go` (normalizador anthropic).
- **Rrealineo de `internal/hooks/hooks.go`**: SessionStop → SessionEnd (payload real `{session_id, transcript_path, cwd, hook_event_name, reason}`; timeout 1.5s default, hasta 60s per-hook), handlers reales, DefaultHook → implementación que dispara el sync.
- **Instalador** (`memwallet hooks install`): merge en `~/.claude/settings.json` (D2) preservando hooks existentes (rtfm, session-stop) + `allowedHttpHookUrls` + per-hook timeout.
- **Migración** `internal/store/migrations/0002_*.sql`: ampliar CHECK de `memories.source` para `'claude-code'`.
- **Pricing (D3)**: agregar claude-opus-4-8 y claude-sonnet-4-6 al `pricing.default.yaml` (tarifas verificadas en paralelo; si no llegan, decisión abierta).
- **Tests table-driven del parser** con fixtures = transcripts reales anonimizados.
- **ADR** `docs/adr/0013-hooks-claude-fase2.md`.

### Out of Scope

- Proxy para Claude Code (v2, ADR-0009).
- Hooks `SessionStart` (solo `type: command|mcp_tool`, no HTTP — no aplica al sink HTTP) y `PreCompact`.
- Nota de contexto RF-5 desde CC (el transcript no la da; se registra la sesión, no la nota).
- Backfill de sesiones CC históricas previas al cambio.

## Approach

1. `SessionEnd` (único evento con `transcript_path`) llega al daemon por HTTP (allowedHttpHookUrls). Timeout per-hook 60s para dar margen al sync.
2. El daemon lee el transcript (main + subagents), normaliza con el normalizador anthropic (`input = input + cache_read + cache_creation`; `cached = cache_read + cache_creation`; `output = output`), y POSTea un request por turno assistant.
3. Registro de sesión con dedupe por sessionId del transcript (re-sync idempotente: SessionEnd puede dispararse más de una vez).
4. `memwallet hooks install` hace merge JSON en `~/.claude/settings.json`; `memwallet hooks uninstall` lo revierte. Mismo patrón instalador que `internal/opencode` (ADR-0007).
5. Migración 0002 amplía el CHECK de source; pricing crece con los modelos reales detectados.

## Affected Areas

| Area | Impact | Description |
|------|--------|-------------|
| `internal/claude/` | New | parser + sync de transcripts CC |
| `internal/hooks/hooks.go` | Modified | SessionStop → SessionEnd, payload real, handlers → sync |
| `cmd/memwallet/cli.go` | Modified | subcomando `hooks install/uninstall` |
| `internal/store/migrations/0002_*.sql` | New | CHECK memories.source + 'claude-code' |
| `internal/wallet/pricing.default.yaml` | Modified | modelos claude-opus-4-8, claude-sonnet-4-6 |
| `docs/adr/0013-hooks-claude-fase2.md` | New | ADR de la decisión |

## Risks

| Risk | Likelihood | Mitigation |
|------|------------|------------|
| Cambios de formato del transcript CC | Med | Parser tolerante (scanline, campos opcionales), tests con fixtures reales, degrade sin crash |
| RequestId duplicados main/subagents | Med | Dedupe por message.id + requestId al parsear |
| Sync lento (>1.5s) rompe sesión CC | Med | Per-hook timeout 60s + sync best-effort (R4: nunca falla el hook) |
| Merge de settings.json rompe hooks de terceros | Med | Merge preservando hooks existentes + `hooks uninstall` + backup |
| Re-sync duplicado por SessionEnd repetido | Low | Dedupe de sesión por sessionId del transcript |

## Rollback Plan

- `memwallet hooks uninstall` restaura el settings.json previo (backup `.bak`).
- Quitar la migración 0002 es destructivo → se revierte ampliando de nuevo el CHECK (o se deja, es aditivo).
- El parser/sync es additivo: sin `--hooks-claude` (off default), cero cambios de comportamiento en v0.1.

## Dependencies

- Docs oficiales de Claude Code hooks (SessionEnd, settings.json, allowedHttpHookUrls, timeouts) — ya verificadas en la exploración.
- Tarifas oficiales de claude-opus-4-8 / claude-sonnet-4-6 (D3) — en verificación paralela.

## Success Criteria

- [ ] Sesión CC real registrada en `stats` con modelo, tokens y costo correctos (sin subfacturación Anthropic).
- [ ] Requests por turno == turnos assistant del transcript (fixtures de test).
- [ ] Re-sync idempotente (SessionEnd repetido no duplica requests).
- [ ] `memwallet hooks install` preserva los hooks existentes del settings.json.
- [ ] CHECK de memories.source admite 'claude-code'.
- [ ] claude-opus-4-8 / claude-sonnet-4-6 con tarifas oficiales (o decisión abierta documentada).

## Resolved Decisions

- **D3 resuelta (tarifas verificadas 2026-08-10, fuente oficial platform.claude.com)**:
  - `claude-opus-4-8`: input $5.00 / output $25.00 / cache_read $0.50 / cache_write-5m $6.25 / cache_write-1h $10.00. Sin intro (no `date_expires`).
  - `claude-sonnet-4-6`: input $3.00 / output $15.00 / cache_read $0.30 / cache_write-5m $3.75 / cache_write-1h $6.00. Sin intro (no `date_expires`).
  - Ambos son modelos "legacy" (existen Opus 5 / Sonnet 5); siguen cotizándose.
- **SessionStart**: fuera de scope (no se instala). Solo `SessionEnd` alcanza para contabilidad (es el único evento con `transcript_path`).

## Open Decisions

- Límite de lectura del transcript (LÍNEAS máx por archivo) ante transcripts gigantes — se resuelve en design (límite generoso + error claro sin crash).
