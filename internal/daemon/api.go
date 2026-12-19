package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"memwallet/internal/buildinfo"
	"memwallet/internal/claude"
	"memwallet/internal/codex"
	"memwallet/internal/daemon/webui"
	"memwallet/internal/extractor"
	"memwallet/internal/friction"
	"memwallet/internal/llm"
	"memwallet/internal/memory"
	"memwallet/internal/opencode"
	"memwallet/internal/store"
	"memwallet/internal/syncgit"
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
	m.HandleFunc("POST /v1/sync/codex", s.handleSyncCodex)       // ADR-0023
	m.HandleFunc("POST /v1/sprints", s.handleStartSprint)
	m.HandleFunc("GET /v1/sprints/active", s.handleActiveSprint)
	m.HandleFunc("POST /v1/sprints/{id}/close", s.handleCloseSprint)
	m.HandleFunc("GET /v1/sprints/{id}/report", s.handleSprintReport)
	m.HandleFunc("GET /v1/memories/search", s.handleSearchMemories)
	m.HandleFunc("POST /v1/episodes/analyze", s.handleAnalyzeEpisodes)
	m.HandleFunc("GET /v1/episodes", s.handleListEpisodes)
	m.HandleFunc("POST /v1/memories/{id}/invalidate", s.handleInvalidateMemory)
	m.HandleFunc("GET /v1/memories/{id}/history", s.handleMemoryHistory)
	m.HandleFunc("POST /v1/memories/export", s.handleExportMemories)
	m.HandleFunc("POST /v1/memories/import", s.handleImportMemories)
	m.HandleFunc("GET /v1/stats/daily", s.handleDailyStats)
	m.HandleFunc("GET /v1/projects", s.handleListProjects)
	m.HandleFunc("GET /{$}", s.handleWebUI)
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

// --- DTOs de Fase 3A: Sprints SCRUM y Búsqueda FTS5 (ADR-0019) -------------

// StartSprintRequest es el body de POST /v1/sprints (REQ-S1).
type StartSprintRequest struct {
	ProjectName string `json:"project_name"`
	RootPath    string `json:"root_path"`
	Goal        string `json:"goal"`
}

// SprintResponse es la proyección HTTP de un sprint.
type SprintResponse struct {
	ID        int64      `json:"id"`
	ProjectID int64      `json:"project_id"`
	Goal      string     `json:"goal"`
	Status    string     `json:"status"`
	StartedAt *time.Time `json:"started_at"`
	ClosedAt  *time.Time `json:"closed_at"`
}

// SprintSessionStatView es el desglose por sesión dentro de SprintReportResponse.
type SprintSessionStatView struct {
	SessionID int64   `json:"session_id"`
	Model     string  `json:"model"`
	CostUSD   float64 `json:"cost_usd"`
	Requests  int64   `json:"requests"`
}

// SprintReportResponse es la response 200 de GET /v1/sprints/{id}/report (REQ-S3).
type SprintReportResponse struct {
	Sprint                   SprintResponse          `json:"sprint"`
	ProjectName              string                  `json:"project_name"`
	Requests                 int64                   `json:"requests"`
	InputTokens              int64                   `json:"input_tokens"`
	OutputTokens             int64                   `json:"output_tokens"`
	CachedTokens             int64                   `json:"cached_tokens"`
	CacheWriteTokens         int64                   `json:"cache_write_tokens"`
	CostUSD                  float64                 `json:"cost_usd"`
	CacheHitRate             float64                 `json:"cache_hit_rate"`
	InputOutputRatio         float64                 `json:"input_output_ratio"`
	EstimatedCacheSavingsUSD float64                 `json:"estimated_cache_savings_usd"`
	BySession                []SprintSessionStatView `json:"by_session"`
	PromotedCount            int                     `json:"promoted_count"`
	ArchivedCount            int                     `json:"archived_count"`
	ActiveMemoriesCount      int                     `json:"active_memories_count"`
}

// CloseSprintResponse es la response 200 de POST /v1/sprints/{id}/close (REQ-S1/M2).
type CloseSprintResponse struct {
	Sprint      SprintResponse       `json:"sprint"`
	PromotedIDs []int64              `json:"promoted_ids"`
	ArchivedIDs []int64              `json:"archived_ids"`
	KeptCount   int                  `json:"kept_count"`
	Report      SprintReportResponse `json:"report"`
}

// SearchMemoryHitView es un resultado rankeado por BM25 × vitality (REQ-M3).
type SearchMemoryHitView struct {
	Memory   MemoryView `json:"memory"`
	Score    float64    `json:"score"`
	BM25     float64    `json:"bm25"`
	Vitality float64    `json:"vitality"`
}

// SearchMemoriesResponse es la response 200 de GET /v1/memories/search (REQ-M3).
type SearchMemoriesResponse struct {
	Query string                `json:"query"`
	Hits  []SearchMemoryHitView `json:"hits"`
	Total int                   `json:"total"`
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

// envelopeFromBundle arma el envelope cache-aware (Stable = project,
// Dynamic = última nota de sesión) respetando el presupuesto ≤10k chars y
// marcando en Reasons cualquier memoria sospechosa de prompt injection.
func envelopeFromBundle(b memory.ContextBundle) ContextEnvelope {
	const truncSuffix = "\n…(truncado: presupuesto de inyección ≤10k chars, addendum Q1)"
	stableBudget := 4500
	dynamicBudget := maxEnvelopeContent
	if len(b.Stable) > 0 {
		dynamicBudget = 3500
	}

	notes := make([]EnvelopeManifestNote, 0, len(b.Stable)+len(b.Dynamic))
	reasons := []string{"contexto de la sesión anterior (RF-6)"}
	if len(b.Stable) > 0 {
		reasons = append(reasons, "memorias estables de proyecto (cache-aware, REQ-SEC1)")
	}

	appendItems := func(mems []store.Memory, budget int) []EnvelopeItem {
		out := make([]EnvelopeItem, 0, len(mems))
		if len(mems) == 0 {
			return out
		}
		perItem := budget / len(mems)
		if perItem < 200 {
			perItem = 200
		}
		for _, m := range mems {
			content := truncateRunes(m.Content, perItem, truncSuffix)
			notes = append(notes, EnvelopeManifestNote{
				ID:        m.ID,
				SessionID: m.SessionID,
				Type:      m.Type,
				Scope:     m.Scope,
				Source:    m.Source,
				CreatedAt: m.CreatedAt,
			})
			if memory.HasTag(m.Tags, memory.TagInjectionSuspect) || memory.InspectContent(m.Content).Suspect {
				reasons = append(reasons, fmt.Sprintf("memory#%d:%s", m.ID, memory.TagInjectionSuspect))
			}
			out = append(out, EnvelopeItem{
				ID:        m.ID,
				SessionID: m.SessionID,
				Content:   content,
				CreatedAt: m.CreatedAt,
			})
		}
		return out
	}

	stableItems := appendItems(b.Stable, stableBudget)
	dynamicItems := appendItems(b.Dynamic, dynamicBudget)

	return ContextEnvelope{
		Manifest: EnvelopeManifest{
			Count:   len(notes),
			Notes:   notes,
			Reasons: reasons,
		},
		Stable:  stableItems,
		Dynamic: dynamicItems,
		Format:  "markdown",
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
	writeJSON(w, http.StatusOK, HealthResponse{Status: "ok", Version: buildinfo.Version, DB: "ok"})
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
	bundle, err := s.deps.Memory.Context(r.Context(), project.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, envelopeFromBundle(bundle))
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
	res, err := s.deps.Memory.SaveMemoryAndResolve(r.Context(), store.SaveMemoryParams{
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
		MemoryID:        res.Memory.ID,
		ContentRedacted: res.Memory.Content,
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

// --- handlers de Fase 3A: Sprints SCRUM y Búsqueda FTS5 (ADR-0019) --------

func (s *Server) requireSprints(w http.ResponseWriter) bool {
	if s.deps.Sprints == nil {
		writeErrorf(w, http.StatusServiceUnavailable, "unavailable", "servicio de sprints no configurado")
		return false
	}
	return true
}

func (s *Server) handleStartSprint(w http.ResponseWriter, r *http.Request) {
	if !s.requireSprints(w) {
		return
	}
	var req StartSprintRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}
	sp, err := s.deps.Sprints.Start(r.Context(), req.ProjectName, req.RootPath, req.Goal)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sprintResponse(sp))
}

func (s *Server) handleActiveSprint(w http.ResponseWriter, r *http.Request) {
	if !s.requireSprints(w) {
		return
	}
	rootPath := r.URL.Query().Get("root_path")
	sp, err := s.deps.Sprints.Active(r.Context(), rootPath)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sprintResponse(sp))
}

func (s *Server) handleCloseSprint(w http.ResponseWriter, r *http.Request) {
	if !s.requireSprints(w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "%v", err)
		return
	}
	res, err := s.deps.Sprints.Close(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, CloseSprintResponse{
		Sprint:      sprintResponse(res.Sprint),
		PromotedIDs: res.PromotedIDs,
		ArchivedIDs: res.ArchivedIDs,
		KeptCount:   res.KeptCount,
		Report:      sprintReportResponse(res.Report),
	})
}

func (s *Server) handleSprintReport(w http.ResponseWriter, r *http.Request) {
	if !s.requireSprints(w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "%v", err)
		return
	}
	rep, err := s.deps.Sprints.Report(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sprintReportResponse(rep))
}

func (s *Server) handleSearchMemories(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	queryText := q.Get("q")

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

	limit := 0
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "limit inválido: %q", raw)
			return
		}
		limit = n
	}

	results, err := s.deps.Memory.Search(r.Context(), store.MemorySearchQuery{
		Query:     queryText,
		ProjectID: projectID,
		Limit:     limit,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	hits := make([]SearchMemoryHitView, 0, len(results))
	for _, rItem := range results {
		tags := rItem.Memory.Tags
		if tags == nil {
			tags = []string{}
		}
		hits = append(hits, SearchMemoryHitView{
			Memory: MemoryView{
				ID:            rItem.Memory.ID,
				ProjectID:     rItem.Memory.ProjectID,
				SessionID:     rItem.Memory.SessionID,
				Type:          rItem.Memory.Type,
				Scope:         rItem.Memory.Scope,
				Source:        rItem.Memory.Source,
				Content:       rItem.Memory.Content,
				Tags:          tags,
				CreatedAt:     rItem.Memory.CreatedAt,
				InvalidatedAt: rItem.Memory.InvalidatedAt,
			},
			Score:    round6(rItem.Score),
			BM25:     round6(rItem.BM25),
			Vitality: round6(rItem.Vitality),
		})
	}
	writeJSON(w, http.StatusOK, SearchMemoriesResponse{
		Query: queryText,
		Hits:  hits,
		Total: len(hits),
	})
}

func sprintResponse(sp store.Sprint) SprintResponse {
	return SprintResponse{
		ID:        sp.ID,
		ProjectID: sp.ProjectID,
		Goal:      sp.Goal,
		Status:    sp.Status,
		StartedAt: sp.StartedAt,
		ClosedAt:  sp.ClosedAt,
	}
}

func sprintReportResponse(rep store.SprintReport) SprintReportResponse {
	bySession := make([]SprintSessionStatView, 0, len(rep.BySession))
	for _, ss := range rep.BySession {
		bySession = append(bySession, SprintSessionStatView{
			SessionID: ss.SessionID,
			Model:     ss.Model,
			CostUSD:   round6(ss.CostUSD),
			Requests:  ss.Requests,
		})
	}
	return SprintReportResponse{
		Sprint:                   sprintResponse(rep.Sprint),
		ProjectName:              rep.ProjectName,
		Requests:                 rep.Requests,
		InputTokens:              rep.InputTokens,
		OutputTokens:             rep.OutputTokens,
		CachedTokens:             rep.CachedTokens,
		CacheWriteTokens:         rep.CacheWriteTokens,
		CostUSD:                  round6(rep.CostUSD),
		CacheHitRate:             rep.CacheHitRate,
		InputOutputRatio:         round6(rep.InputOutputRatio),
		EstimatedCacheSavingsUSD: round6(rep.EstimatedCacheSavingsUSD),
		BySession:                bySession,
		PromotedCount:            rep.PromotedCount,
		ArchivedCount:            rep.ArchivedCount,
		ActiveMemoriesCount:      rep.ActiveMemoriesCount,
	}
}

// --- DTOs y handlers de Fase 3B: Fricción, Contradicciones y Team Sync (ADR-0020) ---

// AnalyzeEpisodesRequest parametriza POST /v1/episodes/analyze.
type AnalyzeEpisodesRequest struct {
	ProjectName    string               `json:"project_name"`
	RootPath       string               `json:"root_path"`
	TranscriptPath string               `json:"transcript_path,omitempty"`
	Events         []friction.ToolEvent `json:"events,omitempty"`
	AutoExtract    bool                 `json:"auto_extract,omitempty"`
	SessionID      *int64               `json:"session_id,omitempty"`
	TranscriptTail string               `json:"transcript_tail,omitempty"`
}

// EpisodeView proyecta un store.Episode en la API /v1.
type EpisodeView struct {
	ID          int64             `json:"id"`
	ProjectID   int64             `json:"project_id"`
	SessionID   *int64            `json:"session_id,omitempty"`
	SprintID    *int64            `json:"sprint_id,omitempty"`
	Kind        string            `json:"kind"`
	Severity    string            `json:"severity"`
	Summary     string            `json:"summary"`
	SignalCount int               `json:"signal_count"`
	Signals     []friction.Signal `json:"signals"`
	Resolved    bool              `json:"resolved"`
	CreatedAt   time.Time         `json:"created_at"`
}

// AnalyzeEpisodesResponse es la respuesta de POST /v1/episodes/analyze.
type AnalyzeEpisodesResponse struct {
	Detected       bool         `json:"detected"`
	Episode        *EpisodeView `json:"episode,omitempty"`
	Extracted      []MemoryView `json:"extracted,omitempty"`
	UsedLLM        bool         `json:"used_llm"`
	RedactionHits  int          `json:"redaction_hits"`
	FallbackReason string       `json:"fallback_reason,omitempty"`
}

// ListEpisodesResponse es la respuesta de GET /v1/episodes.
type ListEpisodesResponse struct {
	Episodes []EpisodeView `json:"episodes"`
	Total    int           `json:"total"`
}

// InvalidateMemoryRequest parametriza POST /v1/memories/{id}/invalidate.
type InvalidateMemoryRequest struct {
	SupersededByID int64  `json:"superseded_by_id"`
	Reason         string `json:"reason,omitempty"`
}

// InvalidateMemoryResponse es la respuesta de POST /v1/memories/{id}/invalidate.
type InvalidateMemoryResponse struct {
	InvalidatedID  int64  `json:"invalidated_id"`
	SupersededByID int64  `json:"superseded_by_id"`
	Status         string `json:"status"`
}

// MemoryHistoryItem proyecta cada entrada de la cadena evolutiva de memorias.
type MemoryHistoryItem struct {
	ID            int64      `json:"id"`
	ProjectID     int64      `json:"project_id"`
	SessionID     *int64     `json:"session_id,omitempty"`
	Type          string     `json:"type"`
	Scope         string     `json:"scope"`
	Source        string     `json:"source"`
	Content       string     `json:"content"`
	Tags          []string   `json:"tags"`
	CreatedAt     time.Time  `json:"created_at"`
	InvalidatedAt *time.Time `json:"invalidated_at,omitempty"`
	InvalidatedBy *int64     `json:"invalidated_by,omitempty"`
}

// MemoryHistoryResponse es la respuesta de GET /v1/memories/{id}/history.
type MemoryHistoryResponse struct {
	MemoryID int64               `json:"memory_id"`
	History  []MemoryHistoryItem `json:"history"`
	Total    int                 `json:"total"`
}

// TeamSyncRequest parametriza POST /v1/memories/export y POST /v1/memories/import.
type TeamSyncRequest struct {
	ProjectName string `json:"project_name"`
	RootPath    string `json:"root_path"`
	FilePath    string `json:"file_path,omitempty"`
}

// ExportMemoriesResponse es la respuesta de POST /v1/memories/export.
type ExportMemoriesResponse struct {
	Path          string `json:"path"`
	Exported      int    `json:"exported"`
	Skipped       int    `json:"skipped"`
	RedactionHits int    `json:"redaction_hits"`
}

// ImportMemoriesResponse es la respuesta de POST /v1/memories/import.
type ImportMemoriesResponse struct {
	Path          string `json:"path"`
	Imported      int    `json:"imported"`
	Skipped       int    `json:"skipped"`
	Invalid       int    `json:"invalid"`
	RedactionHits int    `json:"redaction_hits"`
}

func (s *Server) requireEpisodes(w http.ResponseWriter) bool {
	if s.deps.Episodes == nil {
		writeErrorf(w, http.StatusServiceUnavailable, "unavailable", "servicio de episodios no configurado")
		return false
	}
	return true
}

func (s *Server) resolveProjectForSync(ctx context.Context, projectName, rootPath string, allowUpsert bool) (store.Project, error) {
	rootPath = strings.TrimSpace(rootPath)
	projectName = strings.TrimSpace(projectName)
	switch {
	case rootPath != "":
		if allowUpsert {
			if projectName == "" {
				projectName = filepath.Base(rootPath)
			}
			return s.deps.Projects.UpsertProject(ctx, projectName, rootPath)
		}
		return s.deps.Projects.ProjectByRootPath(ctx, rootPath)
	case projectName != "":
		return s.deps.Projects.ProjectByName(ctx, projectName)
	default:
		return store.Project{}, fmt.Errorf("%w: project_name o root_path son requeridos", store.ErrInvalid)
	}
}

func (s *Server) handleAnalyzeEpisodes(w http.ResponseWriter, r *http.Request) {
	if !s.requireEpisodes(w) {
		return
	}
	var req AnalyzeEpisodesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}
	project, err := s.resolveProjectForSync(r.Context(), req.ProjectName, req.RootPath, true)
	if err != nil {
		writeError(w, err)
		return
	}

	events := req.Events
	if len(events) == 0 && strings.TrimSpace(req.TranscriptPath) != "" {
		f, err := os.Open(req.TranscriptPath)
		if err != nil {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "no se pudo abrir transcript %q: %v", req.TranscriptPath, err)
			return
		}
		defer func() { _ = f.Close() }()
		parsed, err := claude.ParseToolEvents(f)
		if err != nil {
			writeErrorf(w, http.StatusUnprocessableEntity, "unprocessable", "error parseando transcript: %v", err)
			return
		}
		events = parsed
	}

	ep := friction.New(friction.DefaultConfig()).Analyze(events)
	if !ep.Detected {
		writeJSON(w, http.StatusOK, AnalyzeEpisodesResponse{Detected: false})
		return
	}

	sigBytes, err := json.Marshal(ep.Signals)
	if err != nil {
		writeErrorf(w, http.StatusInternalServerError, "internal", "marshal signals: %v", err)
		return
	}
	savedEp, err := s.deps.Episodes.SaveEpisode(r.Context(), store.SaveEpisodeParams{
		ProjectID:   project.ID,
		SessionID:   req.SessionID,
		Kind:        ep.Kind,
		Severity:    ep.Severity,
		Summary:     ep.Summary,
		SignalCount: ep.SignalCount,
		SignalsJSON: string(sigBytes),
		Resolved:    ep.Resolved,
	})
	if err != nil {
		writeError(w, err)
		return
	}

	view := episodeToView(savedEp, ep.Signals)
	out := AnalyzeEpisodesResponse{
		Detected: true,
		Episode:  &view,
	}

	if req.AutoExtract {
		extSvc := s.deps.Extractor
		if extSvc == nil {
			extSvc = extractor.New(llm.NoopClient{})
		}
		extRes, err := extSvc.Extract(r.Context(), extractor.Input{
			ProjectID:      project.ID,
			Episode:        ep,
			TranscriptTail: req.TranscriptTail,
		})
		if err != nil {
			writeError(w, err)
			return
		}
		out.UsedLLM = extRes.UsedLLM
		out.RedactionHits = extRes.RedactionHits
		out.FallbackReason = extRes.FallbackReason
		for _, cand := range extRes.Memories {
			res, sErr := s.deps.Memory.SaveMemoryAndResolve(r.Context(), store.SaveMemoryParams{
				ProjectID:  project.ID,
				SessionID:  req.SessionID,
				EpisodeID:  &savedEp.ID,
				Type:       cand.Type,
				Scope:      cand.Scope,
				Source:     "manual",
				Content:    cand.Content,
				Tags:       cand.Tags,
				Confidence: cand.Confidence,
			})
			if sErr != nil {
				writeError(w, sErr)
				return
			}
			out.Extracted = append(out.Extracted, memoryToView(res.Memory))
		}
	}

	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListEpisodes(w http.ResponseWriter, r *http.Request) {
	if !s.requireEpisodes(w) {
		return
	}
	q := r.URL.Query()
	rawPID := q.Get("project_id")
	if rawPID == "" {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "project_id es requerido")
		return
	}
	pid, err := strconv.ParseInt(rawPID, 10, 64)
	if err != nil || pid <= 0 {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "project_id inválido: %q", rawPID)
		return
	}
	if _, err := s.deps.Projects.ProjectByID(r.Context(), pid); err != nil {
		writeError(w, err)
		return
	}
	limit := 20
	if rawLimit := q.Get("limit"); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n <= 0 {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "limit inválido: %q", rawLimit)
			return
		}
		limit = n
	}

	rows, err := s.deps.Episodes.ListEpisodes(r.Context(), pid, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	views := make([]EpisodeView, 0, len(rows))
	for _, ep := range rows {
		var sigs []friction.Signal
		if ep.SignalsJSON != "" {
			_ = json.Unmarshal([]byte(ep.SignalsJSON), &sigs)
		}
		views = append(views, episodeToView(ep, sigs))
	}
	writeJSON(w, http.StatusOK, ListEpisodesResponse{
		Episodes: views,
		Total:    len(views),
	})
}

func (s *Server) handleInvalidateMemory(w http.ResponseWriter, r *http.Request) {
	oldID, err := pathID(r)
	if err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "%v", err)
		return
	}
	var req InvalidateMemoryRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}
	if err := s.deps.Memory.Supersede(r.Context(), oldID, req.SupersededByID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, InvalidateMemoryResponse{
		InvalidatedID:  oldID,
		SupersededByID: req.SupersededByID,
		Status:         "superseded",
	})
}

func (s *Server) handleMemoryHistory(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "%v", err)
		return
	}
	hist, err := s.deps.Memory.History(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	items := make([]MemoryHistoryItem, 0, len(hist))
	for _, m := range hist {
		tags := m.Tags
		if tags == nil {
			tags = []string{}
		}
		items = append(items, MemoryHistoryItem{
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
			InvalidatedBy: m.InvalidatedBy,
		})
	}
	writeJSON(w, http.StatusOK, MemoryHistoryResponse{
		MemoryID: id,
		History:  items,
		Total:    len(items),
	})
}

func resolveTeamSyncFilePath(project store.Project, requested string) string {
	p := strings.TrimSpace(requested)
	if p == "" {
		return filepath.Join(project.RootPath, syncgit.DefaultRelativePath)
	}
	if !filepath.IsAbs(p) && strings.TrimSpace(project.RootPath) != "" {
		return filepath.Join(project.RootPath, p)
	}
	return p
}

func (s *Server) handleExportMemories(w http.ResponseWriter, r *http.Request) {
	var req TeamSyncRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}
	project, err := s.resolveProjectForSync(r.Context(), req.ProjectName, req.RootPath, false)
	if err != nil {
		writeError(w, err)
		return
	}
	target := resolveTeamSyncFilePath(project, req.FilePath)
	res, err := syncgit.Export(r.Context(), s.deps.Memory, project.ID, target)
	if err != nil {
		writeErrorf(w, http.StatusInternalServerError, "internal", "export: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, ExportMemoriesResponse{
		Path:          res.Path,
		Exported:      res.Exported,
		Skipped:       res.Skipped,
		RedactionHits: res.RedactionHits,
	})
}

func (s *Server) handleImportMemories(w http.ResponseWriter, r *http.Request) {
	var req TeamSyncRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}
	project, err := s.resolveProjectForSync(r.Context(), req.ProjectName, req.RootPath, true)
	if err != nil {
		writeError(w, err)
		return
	}
	target := resolveTeamSyncFilePath(project, req.FilePath)
	res, err := syncgit.Import(r.Context(), s.deps.Memory, project.ID, target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErrorf(w, http.StatusNotFound, "not_found", "archivo %q no existe", target)
			return
		}
		writeErrorf(w, http.StatusUnprocessableEntity, "unprocessable", "import: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, ImportMemoriesResponse{
		Path:          res.Path,
		Imported:      res.Imported,
		Skipped:       res.Skipped,
		Invalid:       res.Invalid,
		RedactionHits: res.RedactionHits,
	})
}

func episodeToView(ep store.Episode, sigs []friction.Signal) EpisodeView {
	if sigs == nil {
		sigs = []friction.Signal{}
	}
	return EpisodeView{
		ID:          ep.ID,
		ProjectID:   ep.ProjectID,
		SessionID:   ep.SessionID,
		SprintID:    ep.SprintID,
		Kind:        ep.Kind,
		Severity:    ep.Severity,
		Summary:     ep.Summary,
		SignalCount: ep.SignalCount,
		Signals:     sigs,
		Resolved:    ep.Resolved,
		CreatedAt:   ep.CreatedAt,
	}
}

func memoryToView(m store.Memory) MemoryView {
	tags := m.Tags
	if tags == nil {
		tags = []string{}
	}
	return MemoryView{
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
	}
}

// --- DTOs y handlers de Fase 5 (v1.1): Daily Stats, Projects & Web UI (ADR-0022) ---

// DailyStatView proyecta un día UTC agregado en GET /v1/stats/daily.
type DailyStatView struct {
	Date             string  `json:"date"`
	Requests         int64   `json:"requests"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CachedTokens     int64   `json:"cached_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
	IORatio          float64 `json:"io_ratio"`
}

// DailyStatsResponse es la respuesta 200 de GET /v1/stats/daily.
type DailyStatsResponse struct {
	Days      []DailyStatView `json:"days"`
	TotalDays int             `json:"total_days"`
}

// ListProjectsResponse es la respuesta 200 de GET /v1/projects.
type ListProjectsResponse struct {
	Projects []ProjectResponse `json:"projects"`
	Total    int               `json:"total"`
}

func (s *Server) handleDailyStats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var dq store.DailyStatsQuery
	if rawPID := q.Get("project_id"); rawPID != "" {
		id, err := strconv.ParseInt(rawPID, 10, 64)
		if err != nil || id <= 0 {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "project_id inválido: %q", rawPID)
			return
		}
		if _, err := s.deps.Projects.ProjectByID(r.Context(), id); err != nil {
			writeError(w, err)
			return
		}
		dq.ProjectID = &id
	}
	if rawDays := q.Get("days"); rawDays != "" {
		n, err := strconv.Atoi(rawDays)
		if err != nil || n <= 0 {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "days inválido: %q", rawDays)
			return
		}
		dq.Days = n
	}
	from, to, err := ParseStatsRange(q.Get("from"), q.Get("to"))
	if err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "%v", err)
		return
	}
	dq.From, dq.To = from, to

	rows, err := s.deps.Stats.DailyStats(r.Context(), dq)
	if err != nil {
		writeError(w, err)
		return
	}
	days := make([]DailyStatView, 0, len(rows))
	for _, d := range rows {
		days = append(days, DailyStatView{
			Date:             d.Date,
			Requests:         d.Requests,
			InputTokens:      d.InputTokens,
			OutputTokens:     d.OutputTokens,
			CachedTokens:     d.CachedTokens,
			CacheWriteTokens: d.CacheWriteTokens,
			CostUSD:          round6(d.CostUSD),
			CacheHitRate:     d.CacheHitRate,
			IORatio:          round6(d.IORatio),
		})
	}
	writeJSON(w, http.StatusOK, DailyStatsResponse{
		Days:      days,
		TotalDays: len(days),
	})
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	rows, err := s.deps.Projects.ListProjects(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	projects := make([]ProjectResponse, 0, len(rows))
	for _, p := range rows {
		projects = append(projects, ProjectResponse{
			ID:        p.ID,
			Name:      p.Name,
			RootPath:  p.RootPath,
			CreatedAt: p.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, ListProjectsResponse{
		Projects: projects,
		Total:    len(projects),
	})
}

const dashboardCSP = "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'"

func (s *Server) handleWebUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", dashboardCSP)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(webui.IndexHTML)
}

// --- Fase 6 (ADR-0023): Codex CLI backfill ---------------------------------

// SyncCodexRequest parametriza POST /v1/sync/codex.
type SyncCodexRequest struct {
	DryRun         bool   `json:"dry_run"`
	Project        string `json:"project,omitempty"`
	Since          string `json:"since,omitempty"`
	Force          bool   `json:"force"`
	ThresholdHours int    `json:"threshold_hours,omitempty"`
}

// SyncCodexResponse resume el resultado de POST /v1/sync/codex.
type SyncCodexResponse struct {
	Scanned  int      `json:"scanned"`
	Synced   int      `json:"synced"`
	Skipped  int      `json:"skipped"`
	Errors   int      `json:"errors"`
	Sessions []string `json:"sessions"`
}

func (s *Server) handleSyncCodex(w http.ResponseWriter, r *http.Request) {
	if s.deps.CodexScanner == nil {
		writeErrorf(w, http.StatusServiceUnavailable, "unavailable", "codex scanner no configurado")
		return
	}
	var req SyncCodexRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "body inválido: %v", err)
		return
	}
	if req.ThresholdHours < 0 {
		writeErrorf(w, http.StatusBadRequest, "bad_request", "threshold_hours no puede ser negativo")
		return
	}
	var since time.Time
	if req.Since != "" {
		parsed, err := time.Parse(time.RFC3339, req.Since)
		if err != nil {
			writeErrorf(w, http.StatusBadRequest, "bad_request", "since inválido (esperado RFC3339): %v", err)
			return
		}
		since = parsed.UTC()
	}
	var threshold time.Duration
	if req.ThresholdHours > 0 {
		threshold = time.Duration(req.ThresholdHours) * time.Hour
	}

	ctx, cancel := context.WithTimeout(r.Context(), scanTimeout)
	defer cancel()
	res, err := s.deps.CodexScanner.Run(ctx, codex.ScanOptions{
		DryRun:    req.DryRun,
		Project:   req.Project,
		Since:     since,
		Force:     req.Force,
		Threshold: threshold,
	})
	if err != nil {
		writeErrorf(w, http.StatusInternalServerError, "internal", "sync codex: %v", err)
		return
	}
	if res.Sessions == nil {
		res.Sessions = []string{}
	}
	writeJSON(w, http.StatusOK, SyncCodexResponse(res))
}
