// Package hooks contiene los hooks HTTP de Claude Code (T-23, RF-14,
// ADR-0010): rutas /v1/hooks/claude/* con los payloads oficiales tipados y
// la integración real (SyncingHook) que delega el sync del transcript a
// internal/claude (Fase 2, ADR-0013). Las rutas se registran en el ServeMux
// del daemon solo con --hooks-claude / MEMWALLET_HOOKS_CLAUDE=1 desde
// cmd/memwallet (off por defecto).
//
// Contrato (design §8): SIEMPRE 204 — un hook de CC que falla rompe la
// sesión del agente (R4 aplica también acá). Único caso no-204: body
// no-JSON (400 bad_request con el mismo envelope de errores /v1 del daemon,
// espejo local de daemon.errorBody — el paquete es hoja y no importa daemon).
package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	"memwallet/internal/claude"
)

// --- payloads oficiales de Claude Code (design §8, verificado en docs
// oficiales vía Context7, ADR-0010; SessionEnd realineado en ADR-0013) -------

// SessionStartPayload es el body de POST /v1/hooks/claude/session-start
// (hook_event_name "SessionStart").
type SessionStartPayload struct {
	SessionID      string `json:"session_id"`
	Source         string `json:"source"`
	Action         string `json:"action"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	StopHookActive bool   `json:"stop_hook_active"`
}

// SessionEndPayload es el body de POST /v1/hooks/claude/session-end
// (hook_event_name "SessionEnd"): el ÚNICO evento con transcript_path, la
// fuente de tokens de la sesión (REQ-14.4, ADR-0013).
type SessionEndPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	Reason         string `json:"reason"`
}

// PreCompactPayload es el body de POST /v1/hooks/claude/pre-compact
// (hook_event_name "PreCompact"; transcript_path es la ruta al transcript
// que Fase 3 leerá para armar la nota RF-5).
type PreCompactPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Action         string `json:"action"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	StopHookActive bool   `json:"stop_hook_active"`
}

// --- interfaz de integración -------------------------------------------------

// ClaudeHook es el seam de la integración con Claude Code (ADR-0010): la
// implementación esqueleto (DefaultHook) no-opea; SyncingHook delega al
// syncer de internal/claude. Los handlers HTTP nunca cambian.
type ClaudeHook interface {
	SessionStart(ctx context.Context, p SessionStartPayload) error
	SessionEnd(ctx context.Context, p SessionEndPayload) error
	PreCompact(ctx context.Context, p PreCompactPayload) error
}

// DefaultHook es la implementación esqueleto v0.1: loguea la recepción y
// no-op. Un hook de CC que falla rompe la sesión, así que el esqueleto
// nunca falla (R4).
type DefaultHook struct {
	Logger *log.Logger
}

func (h DefaultHook) logf(format string, args ...any) {
	if h.Logger != nil {
		h.Logger.Printf("hooks/claude: "+format, args...)
	}
}

// SessionStart loguea y no-op (v0.1).
func (h DefaultHook) SessionStart(_ context.Context, p SessionStartPayload) error {
	h.logf("session-start recibido (session_id=%s, source=%s)", p.SessionID, p.Source)
	return nil
}

// SessionEnd loguea y no-op (v0.1; SyncingHook lo delega al syncer).
func (h DefaultHook) SessionEnd(_ context.Context, p SessionEndPayload) error {
	h.logf("session-end recibido (session_id=%s, transcript_path=%s)", p.SessionID, p.TranscriptPath)
	return nil
}

// PreCompact loguea y no-op (v0.1; Fase 3: leer transcript_path → nota RF-5).
func (h DefaultHook) PreCompact(_ context.Context, p PreCompactPayload) error {
	h.logf("pre-compact recibido (session_id=%s, transcript_path=%s)", p.SessionID, p.TranscriptPath)
	return nil
}

// claudeSyncer es la interfaz mínima que SyncingHook consume (AGENTS.md:
// interfaces chicas en el lado del consumidor). claude.Syncer la implementa
// estructuralmente; los tests usan un fake.
type claudeSyncer interface {
	SyncSession(ctx context.Context, p claude.SyncParams) error
}

// SyncingHook es la implementación real de Fase 2 (ADR-0013): delega el
// SessionEnd al syncer de internal/claude (parse del transcript + sync a
// repos). Sin syncer configurado (v0.1) se comporta como el esqueleto.
type SyncingHook struct {
	DefaultHook
	Syncer claudeSyncer
}

// SessionEnd delega el payload al syncer (best-effort R4: el error se
// devuelve para que el handler lo loguee, pero el hook SIEMPRE responde
// 204).
func (h SyncingHook) SessionEnd(ctx context.Context, p SessionEndPayload) error {
	if h.Syncer == nil {
		h.logf("session-end recibido sin syncer (esqueleto): session_id=%s", p.SessionID)
		return nil
	}
	h.logf("session-end: sincronizando sesión %s (transcript %s)", p.SessionID, p.TranscriptPath)
	return h.Syncer.SyncSession(ctx, claude.SyncParams{
		SessionID:      p.SessionID,
		TranscriptPath: p.TranscriptPath,
		Cwd:            p.Cwd,
	})
}

// --- handlers HTTP ------------------------------------------------------------

// SessionStartHandler construye el handler de POST /v1/hooks/claude/session-start.
func SessionStartHandler(h ClaudeHook) http.Handler {
	return hookHandler(h, func(ctx context.Context, hook ClaudeHook, raw json.RawMessage) error {
		var p SessionStartPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		return hook.SessionStart(ctx, p)
	})
}

// SessionEndHandler construye el handler de POST /v1/hooks/claude/session-end.
func SessionEndHandler(h ClaudeHook) http.Handler {
	return hookHandler(h, func(ctx context.Context, hook ClaudeHook, raw json.RawMessage) error {
		var p SessionEndPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		return hook.SessionEnd(ctx, p)
	})
}

// PreCompactHandler construye el handler de POST /v1/hooks/claude/pre-compact.
func PreCompactHandler(h ClaudeHook) http.Handler {
	return hookHandler(h, func(ctx context.Context, hook ClaudeHook, raw json.RawMessage) error {
		var p PreCompactPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		return hook.PreCompact(ctx, p)
	})
}

// hookHandler es el molde común de los tres handlers (design §8): decodifica
// el payload (tolerante a campos desconocidos, forward-compat), y responde
// SIEMPRE 204 — incluso si el hook falla (v0.1 loguea el error del hook; la
// sesión de CC nunca se rompe, R4). Único no-204: JSON inválido → 400
// bad_request con el envelope de error uniforme del contrato.
func hookHandler(h ClaudeHook, decode func(context.Context, ClaudeHook, json.RawMessage) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&raw); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
			return
		}
		// Rechazar trailing garbage (dos JSON en un body es un error).
		var extra any
		if err := dec.Decode(&extra); err == nil {
			writeError(w, http.StatusBadRequest, "bad_request", "body con contenido extra después del JSON")
			return
		}
		if err := decode(r.Context(), h, raw); err != nil {
			// Hook roto ≠ sesión rota (R4): loguear y responder 204 igual.
			// v0.1 no tiene logger global del paquete; el error del hook se
			// ignora deliberadamente (DefaultHook nunca falla).
			_ = err
		}
		w.WriteHeader(http.StatusNoContent) // SIEMPRE 204 en esqueleto
	})
}

// --- envelope de error (espejo del contrato /v1, design §3) ------------------

// errorBody es la forma de errores del contrato /v1 (mismo JSON que
// daemon.errorBody — duplicado mínimo a propósito: hooks es un paquete
// hoja y no importa daemon; el wire format queda idéntico).
type errorBody struct {
	Error errorInfo `json:"error"`
}

type errorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, format string, args ...any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{Error: errorInfo{Code: code, Message: fmt.Sprintf(format, args...)}})
}
