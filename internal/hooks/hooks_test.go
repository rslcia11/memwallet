package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memwallet/internal/claude"
)

// spyHook captura los payloads que recibe el hook (verificación de que el
// handler decodifica y despacha correctamente).
type spyHook struct {
	start []SessionStartPayload
	end   []SessionEndPayload
	pre   []PreCompactPayload
}

func (s *spyHook) SessionStart(_ context.Context, p SessionStartPayload) error {
	s.start = append(s.start, p)
	return nil
}
func (s *spyHook) SessionEnd(_ context.Context, p SessionEndPayload) error {
	s.end = append(s.end, p)
	return nil
}
func (s *spyHook) PreCompact(_ context.Context, p PreCompactPayload) error {
	s.pre = append(s.pre, p)
	return nil
}

// TestHooksSiempre204 verifica el contrato (design §8, R4): payload válido
// → SIEMPRE 204, sin body, con el payload despachado al hook (tabla de las
// tres rutas).
func TestHooksSiempre204(t *testing.T) {
	spy := &spyHook{}
	cases := []struct {
		name    string
		handler http.Handler
		body    string
	}{
		{
			name:    "session-start",
			handler: SessionStartHandler(spy),
			body:    `{"session_id":"s1","source":"startup","action":"startup","cwd":"/repo","hook_event_name":"SessionStart","stop_hook_active":false}`,
		},
		{
			name:    "session-end",
			handler: SessionEndHandler(spy),
			body:    `{"session_id":"s1","transcript_path":"/repo/.claude/projects/abc/s1.jsonl","cwd":"/repo","hook_event_name":"SessionEnd","reason":"end_turn"}`,
		},
		{
			name:    "pre-compact",
			handler: PreCompactHandler(spy),
			body:    `{"session_id":"s1","transcript_path":"/repo/.claude/transcripts/s1.jsonl","action":"compact","cwd":"/repo","hook_event_name":"PreCompact","stop_hook_active":true}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/hooks/claude/"+tc.name, strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			tc.handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, esperaba 204; body: %s", rec.Code, rec.Body.String())
			}
			if rec.Body.Len() != 0 {
				t.Fatalf("body no vacío en 204: %q", rec.Body.String())
			}
		})
	}

	// Los payloads llegaron al hook con los campos oficiales (design §8,
	// SessionEnd realineado REQ-14.4).
	if len(spy.start) != 1 || spy.start[0].SessionID != "s1" || spy.start[0].HookEventName != "SessionStart" {
		t.Errorf("SessionStart no despachado correctamente: %+v", spy.start)
	}
	if len(spy.end) != 1 || spy.end[0].TranscriptPath == "" || spy.end[0].Reason != "end_turn" {
		t.Errorf("SessionEnd no despachado correctamente: %+v", spy.end)
	}
	if len(spy.pre) != 1 || spy.pre[0].TranscriptPath == "" || spy.pre[0].HookEventName != "PreCompact" {
		t.Errorf("PreCompact no despachado correctamente: %+v", spy.pre)
	}
}

// TestHooksToleranteCamposExtra verifica la tolerancia forward-compat del
// server (RNF-4: el server tolera campos desconocidos en requests; el
// consumidor es el estricto): un campo nuevo de CC no rompe el 204.
func TestHooksToleranteCamposExtra(t *testing.T) {
	spy := &spyHook{}
	body := `{"session_id":"s2","source":"startup","action":"startup","cwd":"/r","hook_event_name":"SessionStart","stop_hook_active":false,"future_field":123}`
	req := httptest.NewRequest(http.MethodPost, "/v1/hooks/claude/session-start", strings.NewReader(body))
	rec := httptest.NewRecorder()
	SessionStartHandler(spy).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, esperaba 204 (campos extra no rompen el hook)", rec.Code)
	}
}

// TestHooksJSONInvalido400 verifica el único no-204 del contrato: body
// no-JSON → 400 bad_request con el envelope de errores /v1 (design §8).
func TestHooksJSONInvalido400(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"no es JSON", "esto no es json"},
		{"trailing garbage", `{"session_id":"x"} {"session_id":"y"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/hooks/claude/session-start", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			SessionStartHandler(&spyHook{}).ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, esperaba 400", rec.Code)
			}
			var env errorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("response no es el envelope de error: %v", err)
			}
			if env.Error.Code != "bad_request" || env.Error.Message == "" {
				t.Errorf("envelope incorrecto: %+v", env)
			}
		})
	}
}

// TestDefaultHookNoFallar verifica que el esqueleto nunca falla (R4: un
// hook de CC que falla rompe la sesión) y que los handlers responden 204
// incluso con la implementación default.
func TestDefaultHookNoFallar(t *testing.T) {
	h := DefaultHook{} // Logger nil: no debe panicear
	req := httptest.NewRequest(http.MethodPost, "/v1/hooks/claude/session-start",
		strings.NewReader(`{"session_id":"s","source":"startup","action":"startup","cwd":"/r","hook_event_name":"SessionStart","stop_hook_active":false}`))
	rec := httptest.NewRecorder()
	SessionStartHandler(h).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, esperaba 204", rec.Code)
	}
}

// fakeSyncer implementa claudeSyncer (la interfaz mínima de SyncingHook):
// registra las SyncParams recibidas y devuelve el error configurado.
type fakeSyncer struct {
	calls []claude.SyncParams
	err   error
}

func (f *fakeSyncer) SyncSession(_ context.Context, p claude.SyncParams) error {
	f.calls = append(f.calls, p)
	return f.err
}

// TestSyncingHookDelegaAlSyncer verifica que SyncingHook traduce el payload
// SessionEnd a SyncParams y delega al syncer (design §6, ADR-0013).
func TestSyncingHookDelegaAlSyncer(t *testing.T) {
	sync := &fakeSyncer{}
	h := SyncingHook{DefaultHook: DefaultHook{}, Syncer: sync}

	if err := h.SessionEnd(context.Background(), SessionEndPayload{
		SessionID:      "s1",
		TranscriptPath: "/repo/.claude/projects/abc/s1.jsonl",
		Cwd:            "/repo",
		Reason:         "end_turn",
	}); err != nil {
		t.Fatalf("SessionEnd() error = %v", err)
	}

	if len(sync.calls) != 1 {
		t.Fatalf("SyncSession llamadas = %d, want 1", len(sync.calls))
	}
	p := sync.calls[0]
	if p.SessionID != "s1" || p.TranscriptPath != "/repo/.claude/projects/abc/s1.jsonl" || p.Cwd != "/repo" {
		t.Errorf("SyncParams = %+v, want s1 con transcript y cwd", p)
	}
}

// TestSyncingHookSinSyncerNoFallar: sin syncer configurado (v0.1) se
// comporta como el esqueleto (nunca falla, R4).
func TestSyncingHookSinSyncerNoFallar(t *testing.T) {
	h := SyncingHook{} // Syncer nil
	if err := h.SessionEnd(context.Background(), SessionEndPayload{SessionID: "s1"}); err != nil {
		t.Fatalf("SessionEnd() sin syncer = error %v, want nil", err)
	}
}

// TestSyncingHookErrorNoRompe204: aunque el syncer falle (transcript
// inexistente, DB caída), el handler responde 204 — la sesión de CC nunca
// se rompe (R4, REQ-14.4).
func TestSyncingHookErrorNoRompe204(t *testing.T) {
	h := SyncingHook{DefaultHook: DefaultHook{}, Syncer: &fakeSyncer{err: errors.New("boom")}}
	req := httptest.NewRequest(http.MethodPost, "/v1/hooks/claude/session-end",
		strings.NewReader(`{"session_id":"s1","transcript_path":"/nope.jsonl","cwd":"/r","hook_event_name":"SessionEnd","reason":"end_turn"}`))
	rec := httptest.NewRecorder()
	SessionEndHandler(h).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, esperaba 204 (best-effort R4)", rec.Code)
	}
}
