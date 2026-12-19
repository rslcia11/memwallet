package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// client.go — el Client oficial del contrato /v1 (T-16, RNF-4). Es el
// CONSUMIDOR del contrato: el shim (B5) y el CLI lo usan para hablar con
// el daemon. Los DTOs viven en api.go (una sola fuente de verdad); este
// archivo solo los transporta. La decodificación de responses es ESTRICTA
// (DisallowUnknownFields): si el daemon agrega un campo al wire, este
// Client y contract_test fallan A PROPÓSITO (RNF-4 — los cambios de
// contrato son deliberados y se versionan). El server, en cambio, es
// tolerante con campos desconocidos en los requests (forward-compat).

// DefaultURL resuelve la base URL del daemon (ADR-0001): env MEMWALLET_URL
// con default http://127.0.0.1:4141 (bind SOLO loopback, RNF-7). El slash
// final se normaliza.
func DefaultURL() string {
	base := os.Getenv("MEMWALLET_URL")
	if base == "" {
		base = "http://" + DefaultAddr
	}
	return strings.TrimSuffix(base, "/")
}

// APIError materializa el envelope de error del contrato
// {"error":{"code","message"}} como error Go (RNF-4). Un 4xx/5xx del daemon
// se devuelve como *APIError — recuperable con errors.As para manejo
// explícito de códigos.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("daemon: %s (HTTP %d): %s", e.Code, e.Status, e.Message)
}

// Client es el consumidor tipado del contrato /v1 (RNF-4). Seguro para uso
// concurrente (http.Client es thread-safe).
type Client struct {
	http *http.Client
	base string // base URL sin slash final
}

// NewClient construye el Client sobre una base URL (p.ej. DefaultURL()) con
// el timeout defensivo default de 10s (R4: la sesión del agente NUNCA se
// bloquea).
func NewClient(baseURL string) *Client {
	return newClient(baseURL, 10*time.Second)
}

// NewClientWithTimeout construye el Client con un presupuesto propio (T-11,
// D3): el CLI de `sync claude` lo usa con 11 min — el backstop default de
// 10s no alcanza para un scan que puede tardar minutos (scanTimeout del
// handler), y el headroom de 1 min deja margen sobre el deadline del daemon.
func NewClientWithTimeout(baseURL string, timeout time.Duration) *Client {
	return newClient(baseURL, timeout)
}

// newClient es el constructor privado compartido: los callers eligen el
// presupuesto del transporte (10s default; otro valor SOLO con intención
// explícita, p.ej. el sync manual).
func newClient(baseURL string, timeout time.Duration) *Client {
	return &Client{
		// Timeout defensivo (R4: la sesión del agente NUNCA se bloquea).
		// El plazo primario es el contexto del caller (el shim usa el
		// timeout de la tool del agente); este backstop cubre callers que
		// pasan context.Background().
		http: &http.Client{Timeout: timeout},
		base: strings.TrimSuffix(baseURL, "/"),
	}
}

// do ejecuta un request del contrato y decodifica la response 2xx en out
// con DisallowUnknownFields (consumidor estricto, RNF-4). Un 4xx/5xx
// materializa el envelope de error como *APIError. body nil → sin body.
func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("daemon: marshal request: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return fmt.Errorf("daemon: request %s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// R4/ES-8: daemon caído o timeout — el error del transporte se
		// propaga; la sesión del agente continúa (nunca panic ni bloqueo).
		return fmt.Errorf("daemon: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var env errorBody
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil || env.Error.Code == "" {
			// Body de error no-JSON (p.ej. 405 del mux): fallback robusto.
			return &APIError{Status: resp.StatusCode, Code: "unknown", Message: http.StatusText(resp.StatusCode)}
		}
		return &APIError{Status: resp.StatusCode, Code: env.Error.Code, Message: env.Error.Message}
	}
	if out == nil {
		return nil
	}
	dec := json.NewDecoder(resp.Body)
	dec.DisallowUnknownFields() // consumidor estricto (RNF-4)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("daemon: decodificar response %s: %w", path, err)
	}
	return nil
}

// --- los 8 endpoints del contrato (design §3) ------------------------------

// Health implementa GET /v1/health (endpoint 1).
func (c *Client) Health(ctx context.Context) (HealthResponse, error) {
	var out HealthResponse
	err := c.do(ctx, http.MethodGet, "/v1/health", nil, &out)
	return out, err
}

// CreateSession implementa POST /v1/sessions (endpoint 2, RF-4).
func (c *Client) CreateSession(ctx context.Context, req CreateSessionRequest) (SessionResponse, error) {
	var out SessionResponse
	err := c.do(ctx, http.MethodPost, "/v1/sessions", req, &out)
	return out, err
}

// ProjectByID implementa GET /v1/projects/{id} (adición Batch 5, T-22):
// proyección del proyecto para `context preview --project <id>` del CLI
// (ADR-0011). 404 → *APIError con code not_found.
func (c *Client) ProjectByID(ctx context.Context, id int64) (ProjectResponse, error) {
	var out ProjectResponse
	path := "/v1/projects/" + strconv.FormatInt(id, 10)
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// AddRequest implementa POST /v1/sessions/{id}/requests (endpoint 3, RF-1).
func (c *Client) AddRequest(ctx context.Context, sessionID int64, req AddRequestRequest) (RequestResponse, error) {
	var out RequestResponse
	path := "/v1/sessions/" + strconv.FormatInt(sessionID, 10) + "/requests"
	err := c.do(ctx, http.MethodPost, path, req, &out)
	return out, err
}

// CloseSession implementa POST /v1/sessions/{id}/close (endpoint 4, RF-5).
// note "" → cierre sin nota de contexto.
func (c *Client) CloseSession(ctx context.Context, sessionID int64, note string) (CloseResponse, error) {
	var out CloseResponse
	path := "/v1/sessions/" + strconv.FormatInt(sessionID, 10) + "/close"
	err := c.do(ctx, http.MethodPost, path, CloseSessionRequest{ContextNote: note}, &out)
	return out, err
}

// LatestContext implementa GET /v1/context?root_path= (endpoint 5, RF-6):
// la reinyección como envelope Q1.
func (c *Client) LatestContext(ctx context.Context, rootPath string) (ContextEnvelope, error) {
	var out ContextEnvelope
	path := "/v1/context?root_path=" + url.QueryEscape(rootPath)
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// SaveMemory implementa POST /v1/memories (endpoint 6, RF-12).
func (c *Client) SaveMemory(ctx context.Context, req SaveMemoryRequest) (SaveMemoryResponse, error) {
	var out SaveMemoryResponse
	err := c.do(ctx, http.MethodPost, "/v1/memories", req, &out)
	return out, err
}

// ListMemoriesQuery son los filtros de GET /v1/memories (endpoint 7, RF-12).
// Todos opcionales (nil/cero = sin filtro).
type ListMemoriesQuery struct {
	ProjectID *int64
	SessionID *int64
	Type      string
	Scope     string
	Limit     int
	Offset    int
}

// ListMemories implementa GET /v1/memories (endpoint 7, RF-12).
func (c *Client) ListMemories(ctx context.Context, q ListMemoriesQuery) (ListMemoriesResponse, error) {
	params := url.Values{}
	if q.ProjectID != nil {
		params.Set("project_id", strconv.FormatInt(*q.ProjectID, 10))
	}
	if q.SessionID != nil {
		params.Set("session_id", strconv.FormatInt(*q.SessionID, 10))
	}
	if q.Type != "" {
		params.Set("type", q.Type)
	}
	if q.Scope != "" {
		params.Set("scope", q.Scope)
	}
	if q.Limit > 0 {
		params.Set("limit", strconv.Itoa(q.Limit))
	}
	if q.Offset > 0 {
		params.Set("offset", strconv.Itoa(q.Offset))
	}
	var out ListMemoriesResponse
	path := "/v1/memories"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// StatsQuery son los filtros de GET /v1/stats (endpoint 8, RF-11). Todos
// opcionales.
type StatsQuery struct {
	ProjectID *int64
	From      *time.Time
	To        *time.Time
}

// Stats implementa GET /v1/stats (endpoint 8, RF-11).
func (c *Client) Stats(ctx context.Context, q StatsQuery) (StatsResponse, error) {
	params := url.Values{}
	if q.ProjectID != nil {
		params.Set("project_id", strconv.FormatInt(*q.ProjectID, 10))
	}
	if q.From != nil {
		params.Set("from", q.From.Format(time.RFC3339))
	}
	if q.To != nil {
		params.Set("to", q.To.Format(time.RFC3339))
	}
	var out StatsResponse
	path := "/v1/stats"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// SyncClaude implementa POST /v1/sync/claude (REQ-C, T-10/T-11): transporta
// los filtros del scan al daemon y decodifica los conteos + sessions en el
// DTO del contrato (decodificación estricta, RNF-4). Es el único camino del
// CLI `sync claude` hacia el scanner (SC-11: nunca SQL directo, ADR-0011).
func (c *Client) SyncClaude(ctx context.Context, req SyncClaudeRequest) (SyncClaudeResponse, error) {
	var out SyncClaudeResponse
	err := c.do(ctx, http.MethodPost, "/v1/sync/claude", req, &out)
	return out, err
}

// SyncOpencode implementa POST /v1/sync/opencode (ADR-0016): mismo criterio
// que SyncClaude — único camino del CLI `sync opencode` hacia el scanner
// (nunca SQL directo, ADR-0011).
func (c *Client) SyncOpencode(ctx context.Context, req SyncOpencodeRequest) (SyncOpencodeResponse, error) {
	var out SyncOpencodeResponse
	err := c.do(ctx, http.MethodPost, "/v1/sync/opencode", req, &out)
	return out, err
}

// StartSprint implementa POST /v1/sprints (REQ-S1).
func (c *Client) StartSprint(ctx context.Context, req StartSprintRequest) (SprintResponse, error) {
	var out SprintResponse
	err := c.do(ctx, http.MethodPost, "/v1/sprints", req, &out)
	return out, err
}

// ActiveSprint implementa GET /v1/sprints/active?root_path= (REQ-S1).
func (c *Client) ActiveSprint(ctx context.Context, rootPath string) (SprintResponse, error) {
	var out SprintResponse
	path := "/v1/sprints/active?root_path=" + url.QueryEscape(rootPath)
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// CloseSprint implementa POST /v1/sprints/{id}/close (REQ-S1, REQ-M2).
func (c *Client) CloseSprint(ctx context.Context, id int64) (CloseSprintResponse, error) {
	var out CloseSprintResponse
	path := "/v1/sprints/" + strconv.FormatInt(id, 10) + "/close"
	err := c.do(ctx, http.MethodPost, path, nil, &out)
	return out, err
}

// SprintReport implementa GET /v1/sprints/{id}/report (REQ-S3).
func (c *Client) SprintReport(ctx context.Context, id int64) (SprintReportResponse, error) {
	var out SprintReportResponse
	path := "/v1/sprints/" + strconv.FormatInt(id, 10) + "/report"
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// SearchMemories implementa GET /v1/memories/search (REQ-M3).
func (c *Client) SearchMemories(ctx context.Context, query string, projectID *int64, limit int) (SearchMemoriesResponse, error) {
	params := url.Values{}
	params.Set("q", query)
	if projectID != nil {
		params.Set("project_id", strconv.FormatInt(*projectID, 10))
	}
	if limit > 0 {
		params.Set("limit", strconv.Itoa(limit))
	}
	var out SearchMemoriesResponse
	err := c.do(ctx, http.MethodGet, "/v1/memories/search?"+params.Encode(), nil, &out)
	return out, err
}

// AnalyzeEpisodes implementa POST /v1/episodes/analyze (Fase 3B).
func (c *Client) AnalyzeEpisodes(ctx context.Context, req AnalyzeEpisodesRequest) (AnalyzeEpisodesResponse, error) {
	var out AnalyzeEpisodesResponse
	err := c.do(ctx, http.MethodPost, "/v1/episodes/analyze", req, &out)
	return out, err
}

// ListEpisodes implementa GET /v1/episodes (Fase 3B).
func (c *Client) ListEpisodes(ctx context.Context, projectID int64, limit int) (ListEpisodesResponse, error) {
	params := url.Values{}
	params.Set("project_id", strconv.FormatInt(projectID, 10))
	if limit > 0 {
		params.Set("limit", strconv.Itoa(limit))
	}
	var out ListEpisodesResponse
	err := c.do(ctx, http.MethodGet, "/v1/episodes?"+params.Encode(), nil, &out)
	return out, err
}

// InvalidateMemory implementa POST /v1/memories/{id}/invalidate (Fase 3B).
func (c *Client) InvalidateMemory(ctx context.Context, oldID, supersededByID int64, reason string) (InvalidateMemoryResponse, error) {
	var out InvalidateMemoryResponse
	err := c.do(ctx, http.MethodPost, fmt.Sprintf("/v1/memories/%d/invalidate", oldID), InvalidateMemoryRequest{
		SupersededByID: supersededByID,
		Reason:         reason,
	}, &out)
	return out, err
}

// MemoryHistory implementa GET /v1/memories/{id}/history (Fase 3B).
func (c *Client) MemoryHistory(ctx context.Context, id int64) (MemoryHistoryResponse, error) {
	var out MemoryHistoryResponse
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/memories/%d/history", id), nil, &out)
	return out, err
}

// ExportMemories implementa POST /v1/memories/export (Fase 3B).
func (c *Client) ExportMemories(ctx context.Context, req TeamSyncRequest) (ExportMemoriesResponse, error) {
	var out ExportMemoriesResponse
	err := c.do(ctx, http.MethodPost, "/v1/memories/export", req, &out)
	return out, err
}

// ImportMemories implementa POST /v1/memories/import (Fase 3B).
func (c *Client) ImportMemories(ctx context.Context, req TeamSyncRequest) (ImportMemoriesResponse, error) {
	var out ImportMemoriesResponse
	err := c.do(ctx, http.MethodPost, "/v1/memories/import", req, &out)
	return out, err
}

// DailyStats implementa GET /v1/stats/daily (Fase 5).
func (c *Client) DailyStats(ctx context.Context, projectID *int64, days int) (DailyStatsResponse, error) {
	params := url.Values{}
	if projectID != nil {
		params.Set("project_id", strconv.FormatInt(*projectID, 10))
	}
	if days > 0 {
		params.Set("days", strconv.Itoa(days))
	}
	path := "/v1/stats/daily"
	if enc := params.Encode(); enc != "" {
		path += "?" + enc
	}
	var out DailyStatsResponse
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// ListProjects implementa GET /v1/projects (Fase 5).
func (c *Client) ListProjects(ctx context.Context) (ListProjectsResponse, error) {
	var out ListProjectsResponse
	err := c.do(ctx, http.MethodGet, "/v1/projects", nil, &out)
	return out, err
}

// SyncCodex implementa POST /v1/sync/codex (Fase 6, ADR-0023).
func (c *Client) SyncCodex(ctx context.Context, req SyncCodexRequest) (SyncCodexResponse, error) {
	var out SyncCodexResponse
	err := c.do(ctx, http.MethodPost, "/v1/sync/codex", req, &out)
	return out, err
}
