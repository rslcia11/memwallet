package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"memwallet/internal/extractor"
	"memwallet/internal/memory"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// version es la versión del daemon que expone GET /v1/health (design §3,
// endpoint 1: {"status":"ok","version":"0.1.0","db":"ok"}).
const version = "0.1.0"

// DefaultAddr es el bind por defecto del daemon (ADR-0001, RNF-7): SOLO
// loopback, sin auth (monousuario local). El daemon nunca se bindea a una
// interfaz externa; si algún día se requiere bind externo, el ADR exige
// auth obligatoria primero.
const DefaultAddr = "127.0.0.1:4141"

// Deps es la inyección de dependencias explícita del daemon (AGENTS.md, sin
// singletons). Todos los campos son REQUERIDOS — New panica si falta uno
// (error de composición, no de runtime):
//
//   - Las interfaces chicas de store (seams Open/Closed, RNF-2, ADR-0008)
//     las implementan los repos concretos de internal/store.
//   - Pricer es el seam #1 (RNF-2): wallet.DefaultPricer en la composición
//     root; cualquier pricing futuro implementa la misma interfaz.
//   - Memory es el *memory.Service ya compuesto (seam #2: el redactor real
//     se inyecta con memory.RedactorFunc(redact.Redact) en cmd/main.go —
//     el daemon NO importa redact, solo consume el Service).
//   - Scanner es el seam #3 (T-9, D6): *claude.Scanner compuesto en la
//     root (cmd/), consumido solo por POST /v1/sync/claude (REQ-C).
//   - OpencodeScanner (ADR-0016) es el homólogo para opencode.db: *opencode.
//     Scanner compuesto en la root, consumido solo por POST /v1/sync/opencode.
type Deps struct {
	Store           Store              // Migrate al arrancar, Ping para health, Close
	Sessions        SessionRepo        // RF-4/RF-5: CreateSession, SessionByID, CloseSession
	Requests        RequestRepo        // RF-1: AddRequest
	Projects        ProjectRepo        // RF-4: resolución de proyecto sin sesión
	Stats           StatsRepo          // RF-11: Stats
	Pricer          wallet.Pricer      // RF-2: cálculo de costo + cache_hit
	Memory          *memory.Service    // RF-5/RF-6/RF-12: notas redactadas, reinyección
	Scanner         ClaudeScanner      // REQ-C (T-9): backfill manual de transcripts de CC
	OpencodeScanner OpencodeScanner    // ADR-0016: backfill manual/periódico de opencode.db
	Sprints         SprintService      // Fase 3A (ADR-0019): opcional, sprints SCRUM
	Episodes        EpisodeRepo        // Fase 3B (ADR-0020): opcional, episodios de fricción
	Extractor       *extractor.Service // Fase 3B (ADR-0020): opcional, extractor de lecciones
}

// Server es el daemon HTTP loopback /v1 (RF-7). El router es un
// http.ServeMux de Go 1.22+ con patterns de método ("POST /v1/sessions"):
// el ServeMux es el seam estructural de la API (RNF-4, ADR-0008) — agregar
// un endpoint = Server.Register, nunca tocar handlers existentes.
type Server struct {
	deps Deps
	mux  *http.ServeMux
	http *http.Server
	ln   net.Listener
}

// New construye el Server con DI explícita y registra los endpoints /v1
// (RF-8 + adiciones). Panica si alguna dependencia falta (error de
// composición, fail-fast).
func New(deps Deps) *Server {
	if deps.Store == nil || deps.Sessions == nil || deps.Requests == nil ||
		deps.Projects == nil || deps.Stats == nil || deps.Pricer == nil || deps.Memory == nil ||
		deps.Scanner == nil || deps.OpencodeScanner == nil {
		panic("daemon: Deps incompletas — Store/Sessions/Requests/Projects/Stats/Pricer/Memory/Scanner/OpencodeScanner son requeridos")
	}
	s := &Server{deps: deps, mux: http.NewServeMux()}
	s.routes()
	return s
}

// Register agrega un endpoint al router (seam estructural, ADR-0008,
// RNF-4): agregar una ruta NUNCA modifica los handlers existentes, así el
// contrato consumido por shim y CLI no se rompe. pattern usa la sintaxis
// de método de Go 1.22+, p.ej. "GET /v1/context".
func (s *Server) Register(pattern string, h http.Handler) {
	s.mux.Handle(pattern, h)
}

// readHeaderTimeout acota la lectura de headers HTTP para prevenir fugas de
// goroutines por slow-headers sin fijar ReadTimeout/WriteTimeout globales (que
// cortarían scans largos de /v1/sync/* de hasta 10 min).
const readHeaderTimeout = 10 * time.Second

// Start aplica las migraciones (fail-fast: si la DB no migra, el daemon no
// arranca) y bindea addr (por defecto DefaultAddr desde cmd/main.go; los
// tests pasan "127.0.0.1:0" para un puerto efímero). El serve queda en
// background; Shutdown lo detiene graceful.
func (s *Server) Start(addr string) error {
	if err := s.deps.Store.Migrate(); err != nil {
		return fmt.Errorf("daemon: migraciones: %w", err)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("daemon: bind %s: %w", addr, err)
	}
	s.ln = ln
	s.http = &http.Server{Handler: s.mux, ReadHeaderTimeout: readHeaderTimeout}
	go func() { _ = s.http.Serve(ln) }()
	return nil
}

// Addr devuelve la dirección efectiva en la que el Server quedó bindeado
// (vacío si no arrancó). Los tests la usan para armar la base URL del
// Client; los handlers del contrato la exponen como "Addr()".
func (s *Server) Addr() string {
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Shutdown detiene el servidor graceful (http.Server.Shutdown). Idempotente.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.http == nil {
		return nil
	}
	return s.http.Shutdown(ctx)
}

// --- errores uniformes (design §3) -----------------------------------------

// errorBody es la forma de TODOS los errores de la API /v1:
//
//	{ "error": { "code": "not_found", "message": "..." } }
//
// Codes: bad_request (400), not_found (404), conflict (409),
// unprocessable (422), no_context (404 — design §3 endpoint 5), internal (500).
type errorBody struct {
	Error errorInfo `json:"error"`
}

type errorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// httpStatus mapea los errores centinela del store (propagados por los
// repos y por memory.Service sin wrapping — notas apply B1/B3) a
// (status, code) del contrato.
func httpStatus(err error) (int, string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, store.ErrAlreadyClosed):
		return http.StatusConflict, "conflict"
	case errors.Is(err, store.ErrActiveSprintExists):
		return http.StatusConflict, "conflict"
	case errors.Is(err, store.ErrNoContext):
		return http.StatusNotFound, "no_context"
	case errors.Is(err, store.ErrInvalid):
		return http.StatusUnprocessableEntity, "unprocessable"
	default:
		return http.StatusInternalServerError, "internal"
	}
}

// writeError responde el error uniforme del contrato para un error del
// dominio (mapeado por httpStatus).
func writeError(w http.ResponseWriter, err error) {
	status, code := httpStatus(err)
	writeErrorf(w, status, code, "%s", err.Error())
}

// writeErrorf responde el error uniforme con status/code explícitos
// (validaciones del handler: bad_request, etc.). Acepta formato estilo
// fmt.Sprintf para el mensaje.
func writeErrorf(w http.ResponseWriter, status int, code, format string, args ...any) {
	writeJSON(w, status, errorBody{Error: errorInfo{Code: code, Message: fmt.Sprintf(format, args...)}})
}

// writeJSON serializa v con el Content-Type canónico del contrato
// (application/json; charset=utf-8, design §3).
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
