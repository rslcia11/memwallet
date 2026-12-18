package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"memwallet/internal/claude"
	"memwallet/internal/opencode"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// api.go — los endpoints /v1 del contrato (RF-8 + adiciones) y los DTOs
// del contrato (RNF-4). Los tipos de request/response son EL contrato: el
// server los decodifica y el Client (client.go) los codifica/decodifica —
// una sola fuente de verdad para shim y CLI (ADR-0011).

// routes registra los endpoints del design §3 + adiciones. El ServeMux con
// patterns de método es el seam estructural de la API (RNF-4, ADR-0008):
// agregar un endpoint = Server.Register, nunca tocar estos handlers.
func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /v1/health", s.handleHealth)
	m.HandleFunc("POST /v1/sessions", s.handleCreateSession)
	m.HandleFunc("POST /v1/sessions/{id}/requests", s.handleAddRequest)
	m.HandleFunc("POST /v1/sessions/{id}/close", s.handleCloseSession)
	m.HandleFunc("GET /v1/context", s.handleContext)
	m.HandleFunc("POST /v1/memories", s.handleSaveMemory)
	m.HandleFunc("GET /v1/memories", s.handleListMemories)
	m.HandleFunc("GET /v1/stats", s.handleStats)
	m.HandleFunc("GET /v1/projects/{id}", s.handleProjectByID)   // adición B5 (T-22)
	m.HandleFunc("POST /v1/sync/claude", s.handleSyncClaude)     // REQ-C (T-10)
	m.HandleFunc("POST /v1/sync/opencode", s.handleSyncOpencode) // ADR-0016
}

// --- DTOs del contrato (design §3, addendum Q1) ----------------------------

// HealthResponse es GET /v1/health: {"status","version","db"}.
type HealthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	DB      string `json:"db"`
}

// CreateSessionRequest es el body de POST /v1/sessions (RF-4).
type CreateSessionRequest struct {
	ProjectName string `json:"project_name"`
	RootPath    string `json:"root_path"`
	Agent       string `json:"agent"`
	Model       string `json:"model"`
}

// ProjectResponse es la response 200 de GET /v1/projects/{id} (adición
// Batch 5, T-22): la proyección del proyecto para `context preview
// --project <id>` del CLI (ADR-0011).
type ProjectResponse struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	RootPath  string    `json:"root_path"`
	CreatedAt time.Time `json:"created_at"`
}

// SessionResponse es la response 201 de POST /v1/sessions.
type SessionResponse struct {
	SessionID int64     `json:"session_id"`
	ProjectID int64     `json:"project_id"`
	StartedAt time.Time `json:"started_at"`
}

// AddRequestRequest es el body de POST /v1/sessions/{id}/requests (RF-1).
// Tokens NORMALIZADOS (Usage del wallet): input = total de entrada
// (uncached + cached + cache_write). CacheWriteTokens es opcional (omitempty,
// alineado con OTel GenAI gen_ai.usage.cache_creation.input_tokens y ADR-0015).
type AddRequestRequest struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CachedTokens     int64 `json:"cached_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens,omitempty"`
}

// RequestResponse es la response 201 de POST /v1/sessions/{id}/requests.
// CostUSD nil = modelo sin tarifa (fail-soft R4: cost_usd NULL, cache_hit
// computado igual — design §5).
type RequestResponse struct {
	RequestID int64    `json:"request_id"`
	CostUSD   *float64 `json:"cost_usd"`
	CacheHit  bool     `json:"cache_hit"`
	ModelUsed string   `json:"model_used"`
}

// CloseSessionRequest es el body de POST /v1/sessions/{id}/close (RF-5).
// ContextNote es opcional; si viene, el daemon la redacta en el punto
// ÚNICO (memory.Service) antes de persistir.
type CloseSessionRequest struct {
	ContextNote string `json:"context_note"`
}

// CloseResponse es la response 200 de POST /v1/sessions/{id}/close.
// ContextNoteID nil = la sesión cerró sin nota.
type CloseResponse struct {
	SessionID     int64     `json:"session_id"`
	EndedAt       time.Time `json:"ended_at"`
	ContextNoteID *int64    `json:"context_note_id"`
}

// SaveMemoryRequest es el body de POST /v1/memories (RF-12). RootPath
// (upsert) tiene prioridad sobre ProjectName (fallback no ambiguo, nota
// apply B1 #3: projects.name no es UNIQUE en v0.1). Type/Scope/Tags son
// opcionales (defaults fact/session).
type SaveMemoryRequest struct {
	ProjectName string   `json:"project_name"`
	RootPath    string   `json:"root_path"`
	Content     string   `json:"content"`
	Type        string   `json:"type"`
	Scope       string   `json:"scope"`
	Tags        []string `json:"tags"`
}

// SaveMemoryResponse es la response 201 de POST /v1/memories:
// content_redacted es el texto que quedó persistido (después de la
// redacción obligatoria, ES-6).
type SaveMemoryResponse struct {
	MemoryID        int64  `json:"memory_id"`
	ContentRedacted string `json:"content_redacted"`
}

// MemoryView es la proyección del design §3 endpoint 7: id, project_id,
// session_id, type, scope, source, content, tags, created_at,
// invalidated_at.
type MemoryView struct {
	ID            int64      `json:"id"`
	ProjectID     int64      `json:"project_id"`
	SessionID     *int64     `json:"session_id"`
	Type          string     `json:"type"`
	Scope         string     `json:"scope"`
	Source        string     `json:"source"`
	Content       string     `json:"content"`
	Tags          []string   `json:"tags"`
	CreatedAt     time.Time  `json:"created_at"`
	InvalidatedAt *time.Time `json:"invalidated_at"`
}

// ListMemoriesResponse es la response 200 de GET /v1/memories (la página
// + el total de filas que matchean — nota apply B1: el store devuelve
// MemoryList{Memories, Total}).
type ListMemoriesResponse struct {
	Memories []MemoryView `json:"memories"`
	Total    int          `json:"total"`
}

// StatsTotals/SessionStat/ProjectStat/StatsResponse son la response 200 de
// GET /v1/stats (RF-11, ES-4): totals + cache_hit_rate + by_session +
// by_project.
type StatsTotals struct {
	Requests     int64   `json:"requests"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CachedTokens int64   `json:"cached_tokens"`
	CostUSD      float64 `json:"cost_usd"`
}

type SessionStat struct {
	SessionID int64   `json:"session_id"`
	Model     string  `json:"model"`
	CostUSD   float64 `json:"cost_usd"`
	Requests  int64   `json:"requests"`
}

type ProjectStat struct {
	ProjectID int64   `json:"project_id"`
	Name      string  `json:"name"`
	CostUSD   float64 `json:"cost_usd"`
}

type StatsResponse struct {
	Totals       StatsTotals   `json:"totals"`
	CacheHitRate float64       `json:"cache_hit_rate"`
	BySession    []SessionStat `json:"by_session"`
	ByProject    []ProjectStat `json:"by_project"`
}

// --- DTOs de POST /v1/sync/claude (REQ-C, T-10) ----------------------------

// scanTimeout es el presupuesto del handler de sync (D3): un scan puede
// tardar minutos; pasado el budget el daemon responde 500 (el CLI del
// comando sync usa un cliente con 11 min de headroom, syncClaudeClientTimeout
// en cmd/). Desvío del design (que lista scanTimeout en cmd/): el handler
// vive en el daemon y cmd/ no puede exportarle constantes (dirección de
// imports), así que el budget vive acá, con el mismo valor 10 min.
const scanTimeout = 10 * time.Minute

// SyncClaudeRequest es el body de POST /v1/sync/claude (REQ-C): filtros
// del scan de transcripts. Since RFC3339 ("" = sin filtro, SC-7);
// ThresholdHours 0 → default 24h del scanner (SC-3); Force ignora el
// umbral manteniendo el dedupe (SC-4); DryRun solo contabiliza (SC-1);
// Project filtra por prefijo del cwd derivado (SC-6, D9).
type SyncClaudeRequest struct {
	DryRun         bool   `json:"dry_run"`
	Project        string `json:"project"`
	Since          string `json:"since"`
	Force          bool   `json:"force"`
	ThresholdHours int    `json:"threshold_hours"`
}

// SyncClaudeResponse es la response 200 de POST /v1/sync/claude (SC-10):
// conteos del scan + session_ids de las sincronizadas (o candidatas en
// dry-run). Sessions se normaliza a [] (nunca null, proyección estable).
type SyncClaudeResponse struct {
	Scanned  int      `json:"scanned"`
	Synced   int      `json:"synced"`
	Skipped  int      `json:"skipped"`
	Errors   int      `json:"errors"`
	Sessions []string `json:"sessions"`
}

// --- DTOs de POST /v1/sync/opencode (ADR-0016) ------------------------------

// SyncOpencodeRequest es el body de POST /v1/sync/opencode: mismos filtros
// que SyncClaudeRequest (Project filtra por prefijo del directory de la
// sesión de opencode, Since limita el backfill window, Force ignora el
// umbral de actividad, DryRun solo contabiliza).
type SyncOpencodeRequest struct {
	DryRun         bool   `json:"dry_run"`
	Project        string `json:"project"`
	Since          string `json:"since"`
	Force          bool   `json:"force"`
	ThresholdHours int    `json:"threshold_hours"`
}

// SyncOpencodeResponse es la response 200 de POST /v1/sync/opencode: mismo
// shape que SyncClaudeResponse. Sessions se normaliza a [] (nunca null).
type SyncOpencodeResponse struct {
	Scanned  int      `json:"scanned"`
	Synced   int      `json:"synced"`
	Skipped  int      `json:"skipped"`
	Errors   int      `json:"errors"`
	Sessions []string `json:"sessions"`
}

// --- envelope de GET /v1/context (addendum Q1, RF-6) -----------------------

// ContextEnvelope es la reinyección de contexto (design §3 endpoint 5,
// CORREGIDO por el addendum Q1): {manifest, stable, dynamic, format} con
// ≤10k chars (límite vinculante de inyección). El manifest es el "recibo"
// de la inyección: SOLO ids/tipos/conteos/razones, NUNCA texto crudo
// (recomendación agentmemory#633). El content redactado va en dynamic.
type ContextEnvelope struct {
	Manifest EnvelopeManifest `json:"manifest"`
	Stable   []EnvelopeItem   `json:"stable"`
	Dynamic  []EnvelopeItem   `json:"dynamic"`
	Format   string           `json:"format"`
}

// EnvelopeManifest describe lo inyectado sin exponer el texto.
type EnvelopeManifest struct {
	Count   int                    `json:"count"`
	Notes   []EnvelopeManifestNote `json:"notes"`
	Reasons []string               `json:"reasons"`
}

// EnvelopeManifestNote es la entrada del manifest por memoria inyectada.
type EnvelopeManifestNote struct {
	ID        int64     `json:"id"`
	SessionID *int64    `json:"session_id"`
	Type      string    `json:"type"`
	Scope     string    `json:"scope"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
}

// EnvelopeItem es una memoria inyectada (stable o dynamic): el contenido
// ya redactado + metadatos mínimos para render.
type EnvelopeItem struct {
	ID        int64     `json:"id"`
	SessionID *int64    `json:"session_id"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

// maxEnvelopeContent es el presupuesto del content por item del envelope:
// el total del envelope debe caber en ≤10k chars (Q1). v0.1 inyecta UNA
// nota; 8000 chars dejan margen para el JSON del resto del envelope.
const maxEnvelopeContent = 8000

// envelopeFromMemory arma el envelope de reinyección desde la última nota
// fact/session del proyecto (v0.1: 1 nota en dynamic, sin memorias
// estables). El content llega ya redactado (se persiste redactado, RF-13)
// y se trunca por rune (no por byte) para no partir caracteres UTF-8.
func envelopeFromMemory(m store.Memory) ContextEnvelope {
	content := truncateRunes(m.Content, maxEnvelopeContent,
		"\n…(truncado: presupuesto de inyección ≤10k chars, addendum Q1)")
	return ContextEnvelope{
		Manifest: EnvelopeManifest{
			Count: 1,
			Notes: []EnvelopeManifestNote{{
				ID:        m.ID,
				SessionID: m.SessionID,
				Type:      m.Type,
				Scope:     m.Scope,
				Source:    m.Source,
				CreatedAt: m.CreatedAt,
			}},
			Reasons: []string{"contexto de la sesión anterior (RF-6)"},
		},
		Stable: []EnvelopeItem{},
		Dynamic: []EnvelopeItem{{
			ID:        m.ID,
			SessionID: m.SessionID,
			Content:   content,
			CreatedAt: m.CreatedAt,
		}},
		Format: "markdown",
	}
}

// --- handlers ---------------------------------------------------------------

// handleHealth responde GET /v1/health (endpoint 1): 500 si la DB está
// caída (design §3).
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Store.Ping(); err != nil {
		writeErrorf(w, http.StatusInternalServerError, "internal", "db caída: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, HealthResponse{Status: "ok", Version: version, DB: "ok"})
}

// handleCreateSession responde POST /v1/sessions (endpoint 2, RF-4): upsert
// de proyecto por root_path (el store lo hace), 201 con session_id/
// project_id/started_at. 422 si faltan campos (store.ErrInvalid).
func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req CreateSessionRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}
	sess, err := s.deps.Sessions.CreateSession(r.Context(), store.CreateSessionParams{
		ProjectName: req.ProjectName,
		RootPath:    req.RootPath,
		Agent:       req.Agent,
		Model:       req.Model,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, SessionResponse{
		SessionID: sess.ID,
		ProjectID: sess.ProjectID,
		StartedAt: sess.StartedAt,
	})
}

// handleAddRequest responde POST /v1/sessions/{id}/requests (endpoint 3,
// RF-1/RF-2): lee el modelo de la sesión (el request no duplica model,
// design §2), calcula el costo con el Pricer (ES-10) y persiste. Modelo
// sin tarifa → cost_usd null (fail-soft R4, design §5). 404 sesión, 409
// cerrada, 422 tokens negativos / sin tarifa no priceable.
func (s *Server) handleAddRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "%v", err)
		return
	}
	var req AddRequestRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}

	sess, err := s.deps.Sessions.SessionByID(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	if sess.EndedAt != nil {
		writeErrorf(w, http.StatusConflict, "conflict", "sesión %d ya cerrada", id)
		return
	}

	// Defensa en profundidad (addendum 2026-08-10, ADR-0007): el shim viejo
	// reportaba input como remanente NO cacheado (opencode ≥ AI SDK v6:
	// inputTokens − cacheRead − cacheWrite). cached>input solo ocurre cuando
	// input NO es total inclusive → se reconstruye el total antes de
	// pricear y persistir (solo cuando no vienen cache_write_tokens explícitos).
	if req.CacheWriteTokens == 0 && req.CachedTokens > req.InputTokens {
		req.InputTokens += req.CachedTokens
	}

	usage := wallet.Usage{
		Input:      int(req.InputTokens),
		Output:     int(req.OutputTokens),
		Cached:     int(req.CachedTokens),
		CacheWrite: int(req.CacheWriteTokens),
	}
	cost, err := s.deps.Pricer.Price(sess.Model, usage)
	var costUSD *float64
	switch {
	case err == nil:
		c := round6(cost.USD)
		costUSD = &c
	case errors.Is(err, wallet.ErrNoRate):
		costUSD = nil // fail-soft R4: cost_usd NULL, cache_hit computado igual
	default:
		writeErrorf(w, http.StatusUnprocessableEntity, "unprocessable", "no se pudo calcular el costo: %v", err)
		return
	}

	row, err := s.deps.Requests.AddRequest(r.Context(), store.AddRequestParams{
		SessionID:        id,
		InputTokens:      req.InputTokens,
		OutputTokens:     req.OutputTokens,
		CachedTokens:     req.CachedTokens,
		CacheWriteTokens: req.CacheWriteTokens,
		CostUSD:          costUSD,
		CacheHit:         req.CachedTokens > 0,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, RequestResponse{
		RequestID: row.ID,
		CostUSD:   costUSD,
		CacheHit:  req.CachedTokens > 0,
		ModelUsed: sess.Model,
	})
}

// handleCloseSession responde POST /v1/sessions/{id}/close (endpoint 4,
// RF-5): la nota opcional pasa por memory.Service (punto ÚNICO de
// redacción, ES-2) antes de persistir. 404/409 desde los errores del store.
func (s *Server) handleCloseSession(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "%v", err)
		return
	}
	var req CloseSessionRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}

	note, err := s.deps.Memory.CloseSession(r.Context(), id, req.ContextNote)
	if err != nil {
		writeError(w, err)
		return
	}
	resp := CloseResponse{SessionID: id, EndedAt: note.CreatedAt}
	if note.ID != 0 {
		resp.ContextNoteID = &note.ID
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleContext responde GET /v1/context?root_path= (endpoint 5, RF-6):
// reinyección de la última nota fact/session del proyecto como envelope Q1.
// 404 not_found si el proyecto no existe; 404 no_context si existe pero no
// hay nota previa (design §3).
func (s *Server) handleContext(w http.ResponseWriter, r *http.Request) {
	rootPath := r.URL.Query().Get("root_path")
	project, err := s.deps.Projects.ProjectByRootPath(r.Context(), rootPath)
	if err != nil {
		writeError(w, err)
		return
	}
	m, err := s.deps.Memory.LatestContext(r.Context(), project.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, envelopeFromMemory(m))
}

// handleSaveMemory responde POST /v1/memories (endpoint 6, RF-12): resuelve
// el proyecto (root_path → upsert si no existe, B1 #3; fallback por
// project_name), redacta en el punto ÚNICO (memory.Service) y persiste.
// 201 con content_redacted (ES-5/ES-6).
func (s *Server) handleSaveMemory(w http.ResponseWriter, r *http.Request) {
	var req SaveMemoryRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}

	var (
		project store.Project
		err     error
	)
	switch {
	case req.RootPath != "":
		// Upsert: una nota manual puede existir ANTES de la primera sesión
		// del proyecto (adición Batch 4 — ProjectRepo.UpsertProject).
		project, err = s.deps.Projects.UpsertProject(r.Context(), req.ProjectName, req.RootPath)
	case req.ProjectName != "":
		project, err = s.deps.Projects.ProjectByName(r.Context(), req.ProjectName)
	default:
		writeErrorf(w, http.StatusUnprocessableEntity, "unprocessable",
			"project_name o root_path son requeridos")
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}

	mType, mScope := req.Type, req.Scope
	if mType == "" {
		mType = "fact"
	}
	if mScope == "" {
		mScope = "session"
	}
	m, err := s.deps.Memory.SaveMemory(r.Context(), store.SaveMemoryParams{
		ProjectID: project.ID,
		Type:      mType,
		Scope:     mScope,
		Source:    "manual",
		Content:   req.Content,
		Tags:      req.Tags,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, SaveMemoryResponse{
		MemoryID:        m.ID,
		ContentRedacted: m.Content,
	})
}

// handleListMemories responde GET /v1/memories (endpoint 7): filtros
// project_id/session_id/type/scope + paginación limit/offset. 404
// not_found si project_id apunta a un proyecto inexistente (design §3
// "404 proyecto"); 400 si un filtro numérico es inválido.
func (s *Server) handleListMemories(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	var projectID *int64
	if raw := q.Get("project_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "project_id inválido: %q", raw)
			return
		}
		if _, err := s.deps.Projects.ProjectByID(r.Context(), id); err != nil {
			writeError(w, err)
			return
		}
		projectID = &id
	}

	var sessionID *int64
	if raw := q.Get("session_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "session_id inválido: %q", raw)
			return
		}
		sessionID = &id
	}

	// limit/offset: filtros numéricos válidos solo si son enteros >= 0
	// (ausente o 0 → default del store, 20/0). No numérico o negativo →
	// 400 (design §3 "400 si un filtro numérico es inválido"; SUGGESTION 4
	// del verify: antes el error de Atoi se tragaba silenciosamente).
	limit := 0
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "limit inválido: %q", raw)
			return
		}
		limit = n
	}
	offset := 0
	if raw := q.Get("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "offset inválido: %q", raw)
			return
		}
		offset = n
	}

	list, err := s.deps.Memory.ListMemories(r.Context(), store.MemoryQuery{
		ProjectID: projectID,
		SessionID: sessionID,
		Type:      q.Get("type"),
		Scope:     q.Get("scope"),
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		writeError(w, err)
		return
	}

	views := make([]MemoryView, 0, len(list.Memories))
	for _, m := range list.Memories {
		tags := m.Tags
		if tags == nil {
			tags = []string{} // "tags": [] en vez de null (proyección estable)
		}
		views = append(views, MemoryView{
			ID:            m.ID,
			ProjectID:     m.ProjectID,
			SessionID:     m.SessionID,
			Type:          m.Type,
			Scope:         m.Scope,
			Source:        m.Source,
			Content:       m.Content,
			Tags:          tags,
			CreatedAt:     m.CreatedAt,
			InvalidatedAt: m.InvalidatedAt,
		})
	}
	writeJSON(w, http.StatusOK, ListMemoriesResponse{Memories: views, Total: list.Total})
}

// handleStats responde GET /v1/stats (endpoint 8, RF-11): filtros
// project_id/from/to (RFC3339). 400 si from > to o una fecha es inválida
// (design §3 "400 rango inválido").
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	var projectID *int64
	if raw := q.Get("project_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "project_id inválido: %q", raw)
			return
		}
		projectID = &id
	}

	var from, to *time.Time
	if raw := q.Get("from"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "from inválido (RFC3339): %q", raw)
			return
		}
		from = &t
	}
	if raw := q.Get("to"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "to inválido (RFC3339): %q", raw)
			return
		}
		to = &t
	}
	if from != nil && to != nil && from.After(*to) {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "from no puede ser posterior a to")
		return
	}

	st, err := s.deps.Stats.Stats(r.Context(), store.StatsQuery{ProjectID: projectID, From: from, To: to})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statsResponse(st))
}

// handleProjectByID responde GET /v1/projects/{id} (adición Batch 5,
// T-22): proyección del proyecto para el CLI (ADR-0011). 404 not_found si
// el id no existe (design §3 "404 proyecto", mismo patrón que
// handleListMemories).
func (s *Server) handleProjectByID(w http.ResponseWriter, r *http.Request) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "id de proyecto inválido: %q", raw)
		return
	}
	project, err := s.deps.Projects.ProjectByID(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ProjectResponse{
		ID:        project.ID,
		Name:      project.Name,
		RootPath:  project.RootPath,
		CreatedAt: project.CreatedAt,
	})
}

// handleSyncClaude responde POST /v1/sync/claude (REQ-C, T-10): traduce el
// request del contrato a claude.ScanOptions y corre el scanner inyectado
// (seam ADR-0008). El endpoint es del CONTRATO y se registra SIEMPRE (D6,
// sin flag — el flag es solo para el ticker del lote 2). 400 si since no
// es RFC3339 o threshold_hours es negativo (tabla de errores del design);
// 500 si el scan falla o excede el presupuesto scanTimeout (D3).
func (s *Server) handleSyncClaude(w http.ResponseWriter, r *http.Request) {
	var req SyncClaudeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}
	var since time.Time
	if req.Since != "" {
		t, err := time.Parse(time.RFC3339, req.Since)
		if err != nil {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "since inválido (RFC3339): %q", req.Since)
			return
		}
		since = t
	}
	if req.ThresholdHours < 0 {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "threshold_hours no puede ser negativo")
		return
	}

	// Budget del scan (D3): el handler bloquea lo que tarda el scan; el
	// WithTimeout cancela el contexto pasado al scanner (que a su vez lo
	// propaga al syncer) y corta el request si se excede.
	ctx, cancel := context.WithTimeout(r.Context(), scanTimeout)
	defer cancel()
	res, err := s.deps.Scanner.Run(ctx, claude.ScanOptions{
		Project:   req.Project,
		Since:     since,
		Force:     req.Force,
		Threshold: time.Duration(req.ThresholdHours) * time.Hour,
		DryRun:    req.DryRun,
	})
	if ctx.Err() != nil {
		// Presupuesto agotado (deadline del WithTimeout).
		writeErrorf(w, http.StatusInternalServerError, "internal", "scan: excedió el presupuesto (10 min)")
		return
	}
	if err != nil {
		writeErrorf(w, http.StatusInternalServerError, "internal", "scan: %v", err)
		return
	}
	sessions := res.Sessions
	if sessions == nil {
		sessions = []string{} // "sessions": [] en vez de null (proyección estable)
	}
	writeJSON(w, http.StatusOK, SyncClaudeResponse{
		Scanned:  res.Scanned,
		Synced:   res.Synced,
		Skipped:  res.Skipped,
		Errors:   res.Errors,
		Sessions: sessions,
	})
}

// handleSyncOpencode responde POST /v1/sync/opencode (ADR-0016): mismo
// contrato y mismo presupuesto (scanTimeout) que handleSyncClaude, traduce
// el request a opencode.ScanOptions y corre el scanner inyectado (seam
// ADR-0008).
func (s *Server) handleSyncOpencode(w http.ResponseWriter, r *http.Request) {
	var req SyncOpencodeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}
	var since time.Time
	if req.Since != "" {
		t, err := time.Parse(time.RFC3339, req.Since)
		if err != nil {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "since inválido (RFC3339): %q", req.Since)
			return
		}
		since = t
	}
	if req.ThresholdHours < 0 {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "threshold_hours no puede ser negativo")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), scanTimeout)
	defer cancel()
	res, err := s.deps.OpencodeScanner.Run(ctx, opencode.ScanOptions{
		Project:   req.Project,
		Since:     since,
		Force:     req.Force,
		Threshold: time.Duration(req.ThresholdHours) * time.Hour,
		DryRun:    req.DryRun,
	})
	if ctx.Err() != nil {
		writeErrorf(w, http.StatusInternalServerError, "internal", "scan: excedió el presupuesto (10 min)")
		return
	}
	if err != nil {
		writeErrorf(w, http.StatusInternalServerError, "internal", "scan: %v", err)
		return
	}
	sessions := res.Sessions
	if sessions == nil {
		sessions = []string{}
	}
	writeJSON(w, http.StatusOK, SyncOpencodeResponse{
		Scanned:  res.Scanned,
		Synced:   res.Synced,
		Skipped:  res.Skipped,
		Errors:   res.Errors,
		Sessions: sessions,
	})
}

// --- helpers de handlers -----------------------------------------------------

// decodeJSON decodifica el body del request. Es TOLERANTE con campos
// desconocidos (forward-compat: un cliente nuevo puede agregar campos sin
// romper a los viejos — la tolerancia del contrato va del lado del server;
// la estrictez (DisallowUnknownFields) va del lado del consumidor, en el
// Client y en los tests de contrato).
func decodeJSON(r *http.Request, out any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(out); err != nil {
		return err
	}
	// Rechazar trailing garbage (dos JSON en un body es un error).
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return errors.New("body con contenido extra después del JSON")
	}
	return nil
}

// pathID parsea el {id} de las rutas /v1/sessions/{id}/...
func pathID(r *http.Request) (int64, error) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("id de sesión inválido: %q", raw)
	}
	return id, nil
}

// round6 redondea el costo a 6 decimales (design §5: "cost_usd con hasta
// 6 decimales (%.6f → parseado a float)").
func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

// statsResponse convierte el agregado del store (RF-11) al DTO del contrato,
// normalizando slices nil a [] para que el JSON sea estable.
func statsResponse(st store.Stats) StatsResponse {
	bySession := st.BySession
	if bySession == nil {
		bySession = []store.SessionStat{}
	}
	byProject := st.ByProject
	if byProject == nil {
		byProject = []store.ProjectStat{}
	}
	out := StatsResponse{
		Totals: StatsTotals{
			Requests:     st.Totals.Requests,
			InputTokens:  st.Totals.InputTokens,
			OutputTokens: st.Totals.OutputTokens,
			CachedTokens: st.Totals.CachedTokens,
			CostUSD:      round6(st.Totals.CostUSD),
		},
		CacheHitRate: st.CacheHitRate,
		BySession:    make([]SessionStat, 0, len(bySession)),
		ByProject:    make([]ProjectStat, 0, len(byProject)),
	}
	for _, s := range bySession {
		out.BySession = append(out.BySession, SessionStat{
			SessionID: s.SessionID,
			Model:     s.Model,
			CostUSD:   round6(s.CostUSD),
			Requests:  s.Requests,
		})
	}
	for _, p := range byProject {
		out.ByProject = append(out.ByProject, ProjectStat{
			ProjectID: p.ProjectID,
			Name:      p.Name,
			CostUSD:   round6(p.CostUSD),
		})
	}
	return out
}
