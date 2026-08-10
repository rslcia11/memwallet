// Package hooks contiene el esqueleto de los hooks HTTP de Claude Code
// (T-23, RF-14, ADR-0010): rutas /v1/hooks/claude/* con los payloads
// oficiales tipados, integración DIFERIDA (off por defecto; se registran
// en el ServeMux del daemon solo con --hooks-claude / MEMWALLET_HOOKS_CLAUDE=1
// desde cmd/memwallet).
//
// Contrato (design §8): SIEMPRE 204 en el esqueleto — un hook de CC que
// falla rompe la sesión del agente (R4 aplica también acá). Único caso no
// 204: body no-JSON (400 bad_request con el mismo envelope de errores /v1
// del daemon, espejo local de daemon.errorBody — el paquete es hoja y no
// importa daemon para no acoplar el esqueleto al servidor). La interfaz
// ClaudeHook queda lista para Fase 2 (session-start → sesión, session-stop
// → close con nota, pre-compact → leer transcript_path y armar la nota RF-5).
package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
)

// --- payloads oficiales de Claude Code (design §8, verificado en docs
// oficiales vía Context7, ADR-0010) -----------------------------------------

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

// SessionStopPayload es el body de POST /v1/hooks/claude/session-stop
// (hook_event_name "SessionStop").
type SessionStopPayload struct {
	SessionID      string `json:"session_id"`
	Source         string `json:"source"`
	Action         string `json:"action"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	StopHookActive bool   `json:"stop_hook_active"`
}

// PreCompactPayload es el body de POST /v1/hooks/claude/pre-compact
// (hook_event_name "PreCompact"; transcript_path es la ruta al transcript
// que Fase 2 leerá para armar la nota RF-5).
type PreCompactPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Action         string `json:"action"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	StopHookActive bool   `json:"stop_hook_active"`
}

// --- interfaz de integración (Fase 2) ---------------------------------------

// ClaudeHook es el seam de la integración con Claude Code (ADR-0010): la
// implementación esqueleto (DefaultHook) no-opea; Fase 2 la implementa
// conectando a store/memory sin tocar los handlers HTTP.
type ClaudeHook interface {
	SessionStart(ctx context.Context, p SessionStartPayload) error
	SessionStop(ctx context.Context, p SessionStopPayload) error
	PreCompact(ctx context.Context, p PreCompactPayload) error
}

// DefaultHook es la implementación esqueleto v0.1: loguea la recepción y
// no-op (la integración real es diferida). Un hook de CC que falla rompe
// la sesión, así que el esqueleto nunca falla (R4).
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

// SessionStop loguea y no-op (v0.1; Fase 2: close con nota).
func (h DefaultHook) SessionStop(_ context.Context, p SessionStopPayload) error {
	h.logf("session-stop recibido (session_id=%s, source=%s)", p.SessionID, p.Source)
	return nil
}

// PreCompact loguea y no-op (v0.1; Fase 2: leer transcript_path → nota RF-5).
func (h DefaultHook) PreCompact(_ context.Context, p PreCompactPayload) error {
	h.logf("pre-compact recibido (session_id=%s, transcript_path=%s)", p.SessionID, p.TranscriptPath)
	return nil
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

// SessionStopHandler construye el handler de POST /v1/hooks/claude/session-stop.
func SessionStopHandler(h ClaudeHook) http.Handler {
	return hookHandler(h, func(ctx context.Context, hook ClaudeHook, raw json.RawMessage) error {
		var p SessionStopPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		return hook.SessionStop(ctx, p)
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
