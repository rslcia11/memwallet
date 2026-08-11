package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"memwallet/internal/daemon"
)

// contract_test.go — Test de contrato del CONSUMIDOR (RNF-4, design §3):
// el contrato /v1 se materializa en daemon.Client (T-16). Este test
// ejecuta la secuencia completa ES-1..ES-5 contra un daemon REAL sobre DB
// temp y verifica los shapes de respuesta con decodificación ESTRICTA
// (DisallowUnknownFields): cualquier campo nuevo en el wire rompe el test
// — el contrato queda CONGELADO.
//
// REGLA de evolución (RNF-4): al agregar un endpoint /v1 NUEVO, este
// archivo NO se modifica. La prueba TestContractEvolution registra un
// endpoint nuevo en el ServeMux y re-ejecuta el MISMO contrato (runContract)
// sin tocar este archivo: sigue verde porque agregar endpoint = registrar
// ruta (Server.Register, ADR-0008), nunca tocar handlers existentes.

const (
	testRootPath = `C:\projects\contrato`
	testModel    = "kimi-k3"
)

// runContract es la secuencia ES-1..ES-5 vía daemon.Client. Es el MISMO
// cuerpo que ejecutan TestContractES1toES5 y TestContractEvolution.
func runContract(t *testing.T, c *daemon.Client) {
	t.Helper()
	ctx := context.Background()

	// Baseline de stats: runContract es re-ejecutable — TestContractES1toES5
	// corre sus shape checks (con un request propio) ANTES de runContract, y
	// TestContractEvolution corre runContract sobre daemon fresco. Las
	// assertions de ES-4 son relativas a este baseline.
	base, err := c.Stats(ctx, daemon.StatsQuery{})
	if err != nil {
		t.Fatalf("baseline Stats() error = %v", err)
	}

	// ES-1: la sesión se registra y cuenta requests (RF-4/RF-1).
	sess, err := c.CreateSession(ctx, daemon.CreateSessionRequest{
		ProjectName: "contrato", RootPath: testRootPath,
		Agent: "opencode", Model: testModel,
	})
	if err != nil {
		t.Fatalf("ES-1 CreateSession() error = %v", err)
	}
	if sess.SessionID == 0 || sess.ProjectID == 0 {
		t.Fatalf("ES-1 respuesta incompleta: %+v", sess)
	}

	req, err := c.AddRequest(ctx, sess.SessionID,
		daemon.AddRequestRequest{InputTokens: 120000, OutputTokens: 800, CachedTokens: 90000})
	if err != nil {
		t.Fatalf("ES-1 AddRequest() error = %v", err)
	}
	// ES-10 (via ES-1): cached>0 → cache_hit=true y costo con tarifa
	// cacheada (0.129 con kimi-k3 del pricing default).
	if req.RequestID == 0 || req.CostUSD == nil || !approx(*req.CostUSD, 0.129) || !req.CacheHit {
		t.Fatalf("ES-1/ES-10 AddRequest() = %+v, want cost 0.129 cache_hit", req)
	}

	// ES-2: al cerrar se persiste la nota de contexto redactada (RF-5).
	const apiKey = "sk-ant-abcdefghijklmnopqrstuvwxyz123456"
	cr, err := c.CloseSession(ctx, sess.SessionID, "resumen del contrato con API "+apiKey)
	if err != nil {
		t.Fatalf("ES-2 CloseSession() error = %v", err)
	}
	if cr.SessionID != sess.SessionID || cr.ContextNoteID == nil {
		t.Fatalf("ES-2 CloseSession() = %+v, want context_note_id", cr)
	}
	if cr.EndedAt.IsZero() {
		t.Fatal("ES-2 ended_at sin asignar")
	}

	// ES-3: la sesión N+1 del mismo proyecto reinyecta la nota (RF-6).
	sess2, err := c.CreateSession(ctx, daemon.CreateSessionRequest{
		ProjectName: "contrato", RootPath: testRootPath,
		Agent: "opencode", Model: testModel,
	})
	if err != nil {
		t.Fatalf("ES-3 CreateSession() error = %v", err)
	}
	if sess2.ProjectID != sess.ProjectID {
		t.Fatalf("ES-3 mismo proyecto: %d vs %d", sess2.ProjectID, sess.ProjectID)
	}
	env, err := c.LatestContext(ctx, testRootPath)
	if err != nil {
		t.Fatalf("ES-3 LatestContext() error = %v", err)
	}
	if env.Manifest.Count != 1 || len(env.Dynamic) != 1 {
		t.Fatalf("ES-3 envelope = %+v, want 1 nota", env)
	}
	// ES-6 en reinyección: solo placeholder, nunca el valor.
	if strings.Contains(env.Dynamic[0].Content, apiKey) {
		t.Fatalf("ES-3/ES-6 reinyección contiene el secreto: %q", env.Dynamic[0].Content)
	}
	if !strings.Contains(env.Dynamic[0].Content, "{{ANTHROPIC_KEY}}") {
		t.Fatalf("ES-3 reinyección = %q, want placeholder", env.Dynamic[0].Content)
	}

	// ES-5: remember manual persistida y listable (RF-12).
	m, err := c.SaveMemory(ctx, daemon.SaveMemoryRequest{
		ProjectName: "contrato", RootPath: testRootPath,
		Content: "nota manual del contrato", Tags: []string{"go"},
	})
	if err != nil {
		t.Fatalf("ES-5 SaveMemory() error = %v", err)
	}
	if m.MemoryID == 0 || m.ContentRedacted != "nota manual del contrato" {
		t.Fatalf("ES-5 SaveMemory() = %+v", m)
	}
	list, err := c.ListMemories(ctx, daemon.ListMemoriesQuery{
		ProjectID: &sess.ProjectID, Type: "fact", Scope: "session",
	})
	if err != nil {
		t.Fatalf("ES-5 ListMemories() error = %v", err)
	}
	if list.Total != 2 || len(list.Memories) != 2 || list.Memories[0].ID != m.MemoryID {
		t.Fatalf("ES-5 ListMemories() = %+v, want la nota manual en [0] (2 fact/session: close-note ES-2 + manual)", list)
	}

	// ES-4: stats refleja costo total y % cache hits (RF-11), relativo al
	// baseline capturado al inicio de runContract.
	st, err := c.Stats(ctx, daemon.StatsQuery{})
	if err != nil {
		t.Fatalf("ES-4 Stats() error = %v", err)
	}
	if st.Totals.Requests != base.Totals.Requests+1 {
		t.Fatalf("ES-4 requests = %d, want %d (baseline+1)",
			st.Totals.Requests, base.Totals.Requests+1)
	}
	if !approx(st.Totals.CostUSD, base.Totals.CostUSD+0.129) {
		t.Fatalf("ES-4 cost = %v, want %v (baseline + 0.129)",
			st.Totals.CostUSD, base.Totals.CostUSD+0.129)
	}
	// Todos los requests de la secuencia ES-1..ES-5 son cache hits (ES-10):
	// el rate queda en 1.0 sobre cualquier baseline.
	if !approx(st.CacheHitRate, 1.0) {
		t.Fatalf("ES-4 cache_hit_rate = %v, want 1.0", st.CacheHitRate)
	}
	// by_session: la secuencia agrega requests a UNA sesión nueva.
	if len(st.BySession) != len(base.BySession)+1 {
		t.Fatalf("ES-4 by_session = %d, want %d (baseline+1)",
			len(st.BySession), len(base.BySession)+1)
	}
	// by_project: crece solo si el proyecto de la secuencia no estaba ya en
	// el baseline (ES-1 y ES-3 comparten proyecto "contrato").
	expectedProjects := len(base.ByProject)
	if !hasProjectStat(base.ByProject, sess.ProjectID) {
		expectedProjects++
	}
	if len(st.ByProject) != expectedProjects {
		t.Fatalf("ES-4 by_project = %d, want %d", len(st.ByProject), expectedProjects)
	}
}

// TestContractES1toES5 ejecuta la secuencia completa contra un daemon
// fresco y verifica además los SHAPES de respuesta con decodificación
// estricta en los endpoints clave (JSON congelado del design §3).
func TestContractES1toES5(t *testing.T) {
	srv, c := setupDaemon(t)
	ctx := context.Background()

	sess, err := c.CreateSession(ctx, daemon.CreateSessionRequest{
		ProjectName: "contrato", RootPath: testRootPath,
		Agent: "opencode", Model: testModel,
	})
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}

	// Shape congelado de POST /v1/sessions (design §3 endpoint 2).
	status, raw := rawJSON(t, srv.Addr(), http.MethodPost, "/v1/sessions",
		daemon.CreateSessionRequest{
			ProjectName: "contrato", RootPath: testRootPath,
			Agent: "opencode", Model: testModel,
		})
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/sessions status = %d, want 201\nbody: %s", status, raw)
	}
	var goldenSession daemon.SessionResponse
	strictDecode(t, raw, &goldenSession)
	if goldenSession.SessionID == 0 || goldenSession.ProjectID != sess.ProjectID ||
		goldenSession.StartedAt.IsZero() {
		t.Errorf("shape sessions = %+v", goldenSession)
	}

	// Shape congelado de POST /v1/sessions/{id}/requests (endpoint 3).
	status, raw = rawJSON(t, srv.Addr(), http.MethodPost,
		"/v1/sessions/"+itoa(goldenSession.SessionID)+"/requests",
		daemon.AddRequestRequest{InputTokens: 120000, OutputTokens: 800, CachedTokens: 90000})
	if status != http.StatusCreated {
		t.Fatalf("POST requests status = %d, want 201\nbody: %s", status, raw)
	}
	var goldenReq daemon.RequestResponse
	strictDecode(t, raw, &goldenReq)
	if goldenReq.RequestID == 0 || goldenReq.CostUSD == nil || !goldenReq.CacheHit ||
		goldenReq.ModelUsed != testModel {
		t.Errorf("shape requests = %+v", goldenReq)
	}

	// Shape congelado de GET /v1/stats (endpoint 8).
	status, raw = rawJSON(t, srv.Addr(), http.MethodGet, "/v1/stats", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/stats status = %d, want 200\nbody: %s", status, raw)
	}
	var goldenStats daemon.StatsResponse
	strictDecode(t, raw, &goldenStats)
	if goldenStats.Totals.Requests != 1 || len(goldenStats.BySession) != 1 ||
		len(goldenStats.ByProject) != 1 {
		t.Errorf("shape stats = %+v", goldenStats)
	}

	// Y la secuencia completa funcional.
	runContract(t, c)
}

// TestContractEvolution prueba RNF-4: agregar un endpoint NUEVO al router
// NO rompe el contrato existente. Registra "GET /v1/ext-test" (endpoint de
// prueba) y RE-EJECUTA el mismo contrato (runContract) SIN modificar este
// archivo: agregar endpoint = Server.Register, nunca tocar handlers.
func TestContractEvolution(t *testing.T) {
	srv, c := setupDaemon(t)

	// Endpoint nuevo registrado como ruta (seam estructural ADR-0008).
	srv.Register("GET /v1/ext-test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]string{"ext": "ok"})
	}))

	// El endpoint nuevo responde.
	resp, err := http.Get("http://" + srv.Addr() + "/v1/ext-test")
	if err != nil {
		t.Fatalf("GET /v1/ext-test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ext-test status = %d, want 200", resp.StatusCode)
	}

	// Re-ejecución del MISMO contrato sin modificar contract_test.
	runContract(t, c)
}

// TestContractHealthShape congela también el shape de /v1/health dentro
// del contrato consumidor (el CLI lo usa para verificar vida).
func TestContractHealthShape(t *testing.T) {
	srv, _ := setupDaemon(t)
	status, raw := rawJSON(t, srv.Addr(), http.MethodGet, "/v1/health", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	var h daemon.HealthResponse
	strictDecode(t, raw, &h)
	if h.Status != "ok" || h.Version != "0.1.0" || h.DB != "ok" {
		t.Errorf("health = %+v", h)
	}
}

// hasProjectStat indica si el proyecto con id ya tiene una entrada de
// costo en el baseline de stats (para las assertions relativas de ES-4).
func hasProjectStat(projects []daemon.ProjectStat, id int64) bool {
	for _, p := range projects {
		if p.ProjectID == id {
			return true
		}
	}
	return false
}

// TestContractSyncClaude congela el contrato de POST /v1/sync/claude
// (T-13, SC-10): con el scanner REAL sobre un dir temp (setupDaemonWithDir,
// T-12) se escribe un transcript pendiente con actividad vieja (>24h, para
// que el umbral default no lo saltee) y se POSTea el endpoint. El response
// se decodifica con strictDecode: cualquier campo NUEVO en el wire rompe el
// test (RNF-4). Los 400 de la tabla de errores del design (since inválido,
// threshold_hours negativo) también son parte del contrato.
func TestContractSyncClaude(t *testing.T) {
	srv, _, projectsDir := setupDaemonWithDir(t)

	// Transcript pendiente con actividad vieja (48h): dedupe → no existe,
	// umbral 24h → no salta. cwd de la línea init = raíz del proyecto (D9);
	// el filtro --project por PREFIJO (D9) debe matchear.
	old := time.Now().Add(-48 * time.Hour).Format(time.RFC3339Nano)
	writeTranscript(t, projectsDir, "personal-1a2b3c", "abc-def-123", []string{
		initLine(`C:\repo\personal`, old),
		assistantLineTS("claude-opus-4-8", old, 100, 40, 10, 20, "req-1", "msg-1"),
	})

	// Shape congelado del response 200 con un body de filtros (SC-10): un
	// campo desconocido en el wire rompe strictDecode (RNF-4).
	status, raw := rawJSON(t, srv.Addr(), http.MethodPost, "/v1/sync/claude",
		daemon.SyncClaudeRequest{Project: `C:\repo`})
	if status != http.StatusOK {
		t.Fatalf("POST /v1/sync/claude status = %d, want 200\nbody: %s", status, raw)
	}
	var golden daemon.SyncClaudeResponse
	strictDecode(t, raw, &golden)
	if golden.Scanned != 1 || golden.Synced != 1 || golden.Skipped != 0 || golden.Errors != 0 {
		t.Errorf("shape sync/claude = %+v, want scanned 1/synced 1/skipped 0/errors 0", golden)
	}
	if !reflect.DeepEqual(golden.Sessions, []string{"abc-def-123"}) {
		t.Errorf("Sessions = %v, want [abc-def-123]", golden.Sessions)
	}

	// 400 since inválido (tabla de errores del design).
	status, raw = rawJSON(t, srv.Addr(), http.MethodPost, "/v1/sync/claude",
		daemon.SyncClaudeRequest{Since: "ayer"})
	if status != http.StatusBadRequest {
		t.Errorf("since inválido status = %d, want 400\nbody: %s", status, raw)
	}

	// 400 threshold_hours negativo.
	status, raw = rawJSON(t, srv.Addr(), http.MethodPost, "/v1/sync/claude",
		daemon.SyncClaudeRequest{ThresholdHours: -1})
	if status != http.StatusBadRequest {
		t.Errorf("threshold_hours negativo status = %d, want 400\nbody: %s", status, raw)
	}
}
