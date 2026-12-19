package mcpserver_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memwallet/internal/claude"
	"memwallet/internal/daemon"
	"memwallet/internal/mcpserver"
	"memwallet/internal/memory"
	"memwallet/internal/opencode"
	"memwallet/internal/redact"
	"memwallet/internal/sprint"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// testShutdownTimeout es el plazo del shutdown graceful del daemon de test
// (mismo criterio que testTimeout en cmd/memwallet/cli_test.go).
const testShutdownTimeout = 2 * time.Second

// stubClaudeScanner/stubOpencodeScanner satisfacen daemon.ClaudeScanner /
// daemon.OpencodeScanner (daemon.New panickea si son nil) — los tools de
// este paquete no ejercitan sync, así que un stub inerte alcanza.
type stubClaudeScanner struct{}

func (stubClaudeScanner) Run(context.Context, claude.ScanOptions) (claude.ScanResult, error) {
	return claude.ScanResult{}, nil
}

type stubOpencodeScanner struct{}

func (stubOpencodeScanner) Run(context.Context, opencode.ScanOptions) (opencode.ScanResult, error) {
	return opencode.ScanResult{}, nil
}

// setupDaemon levanta un daemon REAL sobre DB temp (mismo criterio que
// internal/daemon/helpers_test.go y cmd/memwallet/cli_test.go — cada
// paquete arma su propia composición root porque Go no comparte helpers de
// test entre paquetes sin un paquete de soporte exportado) y devuelve el
// Client apuntando a su puerto efímero.
func setupDaemon(t *testing.T) *daemon.Client {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "mcpserver-test.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	pricing, err := wallet.LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}
	memSvc := memory.New(memory.RedactorFunc(redact.Redact),
		store.NewMemoryRepo(st.DB()), store.NewSessionRepo(st.DB()))
	sprintSvc := sprint.New(sprint.Deps{
		Sprints:  store.NewSprintRepo(st.DB()),
		Memories: store.NewMemoryRepo(st.DB()),
		Projects: store.NewProjectRepo(st.DB()),
		Pricing:  pricing,
	})

	srv := daemon.New(daemon.Deps{
		Store:           st,
		Sessions:        store.NewSessionRepo(st.DB()),
		Requests:        store.NewRequestRepo(st.DB()),
		Projects:        store.NewProjectRepo(st.DB()),
		Stats:           store.NewStatsRepo(st.DB()),
		Pricer:          wallet.NewPricer(pricing),
		Memory:          memSvc,
		Scanner:         stubClaudeScanner{},
		OpencodeScanner: stubOpencodeScanner{},
		Sprints:         sprintSvc,
	})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testShutdownTimeout)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return daemon.NewClient("http://" + srv.Addr())
}

// textOf extrae el texto de un *mcp.CallToolResult de un solo bloque —
// todos los tools de este paquete devuelven exactamente uno vía
// textResult/errResult (tools.go). Cadena vacía si el shape no coincide
// (los tests comparan contra el texto esperado, así que un shape
// inesperado ya falla el assert sin necesitar t acá).
func textOf(res *mcp.CallToolResult) string {
	if len(res.Content) == 0 {
		return ""
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		return ""
	}
	return tc.Text
}

// --- remember ---------------------------------------------------------------

func TestRememberRequiereRootPathYContent(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	tests := []struct {
		name string
		args mcpserver.RememberArgs
		want string
	}{
		{"sin root_path", mcpserver.RememberArgs{Content: "nota"}, "root_path"},
		{"sin content", mcpserver.RememberArgs{RootPath: `C:\proj`}, "content"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, _, err := tools.Remember(context.Background(), nil, tt.args)
			if err != nil {
				t.Fatalf("Remember() error de protocolo = %v, want nil (falla-suave)", err)
			}
			if !res.IsError {
				t.Fatal("IsError = false, want true (validación fallida)")
			}
			if got := textOf(res); !strings.Contains(got, tt.want) {
				t.Errorf("mensaje = %q, want contener %q", got, tt.want)
			}
		})
	}
}

func TestRememberGuardaYDevuelveID(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	res, _, err := tools.Remember(context.Background(), nil, mcpserver.RememberArgs{
		RootPath: `C:\proj\demo`,
		Content:  "el daemon bindea solo en loopback",
	})
	if err != nil {
		t.Fatalf("Remember() error = %v", err)
	}
	if res.IsError {
		t.Fatalf("IsError = true, want false: %s", textOf(res))
	}
	if got := textOf(res); !strings.Contains(got, "memoria #") {
		t.Errorf("resultado = %q, want mencionar el id de la memoria", got)
	}
}

func TestRememberProjectNameDefaultDeRootPath(t *testing.T) {
	// ProjectName vacío → filepath.Base(RootPath) (mismo criterio que
	// cmdRemember del CLI, que usa filepath.Base(cwd)).
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	res, _, err := tools.Remember(context.Background(), nil, mcpserver.RememberArgs{
		RootPath: `C:\proj\memwallet`,
		Content:  "nota sin project_name explícito",
	})
	if err != nil || res.IsError {
		t.Fatalf("Remember() error = %v, IsError = %v (%s)", err, res.IsError, textOf(res))
	}
	list, err := tools.Client.ListMemories(context.Background(), daemon.ListMemoriesQuery{})
	if err != nil {
		t.Fatalf("ListMemories() error = %v", err)
	}
	if list.Total != 1 {
		t.Fatalf("ListMemories().Total = %d, want 1", list.Total)
	}
}

// --- context --------------------------------------------------------------

func TestContextSinNotaPrevia(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	res, _, err := tools.Context(context.Background(), nil, mcpserver.ContextArgs{RootPath: `C:\proj\nuevo`})
	if err != nil {
		t.Fatalf("Context() error de protocolo = %v, want nil (no_context no es falla)", err)
	}
	if res.IsError {
		t.Fatalf("IsError = true, want false: %s", textOf(res))
	}
	if got := textOf(res); !strings.Contains(got, "sin nota") {
		t.Errorf("resultado = %q, want mencionar que no hay nota previa", got)
	}
}

func TestContextRequiereRootPath(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	res, _, err := tools.Context(context.Background(), nil, mcpserver.ContextArgs{})
	if err != nil {
		t.Fatalf("Context() error = %v, want nil", err)
	}
	if !res.IsError {
		t.Fatal("IsError = false, want true (root_path vacío)")
	}
}

// --- memory_list ------------------------------------------------------------

func TestMemoryListVacioReportaCero(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	res, _, err := tools.MemoryList(context.Background(), nil, mcpserver.MemoryListArgs{})
	if err != nil || res.IsError {
		t.Fatalf("MemoryList() error = %v, IsError = %v (%s)", err, res.IsError, textOf(res))
	}
	// Formato compartido con el CLI (daemon.RenderMemoryList): "0
	// memoria(s)\n" sin item alguno, no un caso especial propio del tool.
	if got := textOf(res); got != "0 memoria(s)\n" {
		t.Errorf("resultado = %q, want %q", got, "0 memoria(s)\n")
	}
}

func TestMemoryListDespuesDeRemember(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	if _, _, err := tools.Remember(context.Background(), nil, mcpserver.RememberArgs{
		RootPath: `C:\proj\x`, Content: "una nota",
	}); err != nil {
		t.Fatalf("Remember() setup error = %v", err)
	}
	res, _, err := tools.MemoryList(context.Background(), nil, mcpserver.MemoryListArgs{})
	if err != nil || res.IsError {
		t.Fatalf("MemoryList() error = %v, IsError = %v (%s)", err, res.IsError, textOf(res))
	}
	if got := textOf(res); !strings.Contains(got, "1 memoria") {
		t.Errorf("resultado = %q, want mencionar 1 memoria", got)
	}
}

// --- memory_search ----------------------------------------------------------

func TestMemorySearchRequiereQuery(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	res, _, err := tools.MemorySearch(context.Background(), nil, mcpserver.MemorySearchArgs{})
	if err != nil {
		t.Fatalf("MemorySearch() error = %v, want nil", err)
	}
	if !res.IsError {
		t.Fatal("IsError = false, want true (query vacío)")
	}
}

func TestMemorySearchEncuentraConDiacriticos(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	if _, _, err := tools.Remember(context.Background(), nil, mcpserver.RememberArgs{
		RootPath: `C:\proj\search`, Content: "sesión de arquitectura con SQLite FTS5",
	}); err != nil {
		t.Fatalf("Remember() setup error = %v", err)
	}
	res, _, err := tools.MemorySearch(context.Background(), nil, mcpserver.MemorySearchArgs{Query: "sesion SQLite"})
	if err != nil || res.IsError {
		t.Fatalf("MemorySearch() error = %v, IsError = %v (%s)", err, res.IsError, textOf(res))
	}
	if got := textOf(res); !strings.Contains(got, "1 resultado(s)") || !strings.Contains(got, "FTS5") {
		t.Errorf("resultado = %q, want 1 resultado FTS5", got)
	}
}

// --- stats ------------------------------------------------------------------

func TestStatsVacioNoRompe(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	res, _, err := tools.Stats(context.Background(), nil, mcpserver.StatsArgs{})
	if err != nil || res.IsError {
		t.Fatalf("Stats() error = %v, IsError = %v (%s)", err, res.IsError, textOf(res))
	}
	if got := textOf(res); !strings.Contains(got, "requests:") {
		t.Errorf("resultado = %q, want incluir el header de requests", got)
	}
}

func TestStatsFromPosteriorAToEsError(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	res, _, err := tools.Stats(context.Background(), nil, mcpserver.StatsArgs{
		From: "2026-08-20T00:00:00Z",
		To:   "2026-08-10T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("Stats() error de protocolo = %v, want nil (falla-suave)", err)
	}
	if !res.IsError {
		t.Fatal("IsError = false, want true (from posterior a to)")
	}
}

func TestStatsFromInvalidoEsError(t *testing.T) {
	tools := &mcpserver.Tools{Client: setupDaemon(t)}
	res, _, err := tools.Stats(context.Background(), nil, mcpserver.StatsArgs{From: "no-es-una-fecha"})
	if err != nil {
		t.Fatalf("Stats() error de protocolo = %v, want nil", err)
	}
	if !res.IsError {
		t.Fatal("IsError = false, want true (from no parseable como RFC3339)")
	}
}

// --- Supervisor (ADR-0017 + hallazgo de /code-review) -----------------------

// TestToolConSupervisorCaidoNoLlegaAlClient verifica que cuando el
// Supervisor no puede asegurar el daemon, el handler corta ANTES de tocar
// el Client — Stats() contra un client cuyo daemon real ni siquiera está
// levantado confirmaría lo mismo por accidente (connection refused), así
// que el Client acá SÍ apunta a un daemon real y vivo: lo que se prueba es
// que el error del Supervisor gana igual, sin llegar a usarlo.
func TestToolConSupervisorCaidoNoLlegaAlClient(t *testing.T) {
	tools := &mcpserver.Tools{
		Client: setupDaemon(t), // daemon real y sano — si el handler lo llamara, funcionaría
		Supervisor: &mcpserver.DaemonSupervisor{
			Client: daemon.NewClient("http://127.0.0.1:1"), // puerto que nadie escucha
			Spawn:  func() error { return errors.New("no hay binario que lanzar en este test") },
		},
	}
	res, _, err := tools.Stats(context.Background(), nil, mcpserver.StatsArgs{})
	if err != nil {
		t.Fatalf("Stats() error de protocolo = %v, want nil (falla-suave)", err)
	}
	if !res.IsError {
		t.Fatal("IsError = false, want true (Supervisor no pudo asegurar el daemon)")
	}
	if got := textOf(res); !strings.Contains(got, "daemon no disponible") {
		t.Errorf("mensaje = %q, want contener %q", got, "daemon no disponible")
	}
}

// TestToolConSupervisorSanoLlegaAlClient confirma el otro lado: un
// Supervisor que SÍ puede asegurar el daemon (porque ya está sano) no
// bloquea al handler — Client y Supervisor apuntan al mismo daemon real.
func TestToolConSupervisorSanoLlegaAlClient(t *testing.T) {
	client := setupDaemon(t)
	tools := &mcpserver.Tools{
		Client:     client,
		Supervisor: &mcpserver.DaemonSupervisor{Client: client},
	}
	res, _, err := tools.Stats(context.Background(), nil, mcpserver.StatsArgs{})
	if err != nil || res.IsError {
		t.Fatalf("Stats() error = %v, IsError = %v (%s)", err, res.IsError, textOf(res))
	}
}

func TestMCPv2InstructionsAnnotationsAndConsolidatedTools(t *testing.T) {
	ctx := context.Background()
	daemonClient := setupDaemon(t)
	server := mcpserver.Build(daemonClient, nil)

	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, t1, nil); err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := mcpClient.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	initRes := session.InitializeResult()
	if initRes == nil || strings.TrimSpace(initRes.Instructions) == "" {
		t.Fatalf("esperaba ServerOptions.Instructions no vacío: %+v", initRes)
	}

	listed, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	wantTools := map[string]bool{
		"context":       true,
		"remember":      false,
		"memory_search": true,
		"memory_list":   true,
		"memory_evolve": false,
		"sprint":        false,
		"stats":         true,
	}
	if len(listed.Tools) != len(wantTools) {
		t.Fatalf("len(Tools) = %d, want %d", len(listed.Tools), len(wantTools))
	}
	for _, tool := range listed.Tools {
		wantRO, ok := wantTools[tool.Name]
		if !ok {
			t.Errorf("tool inesperado: %q", tool.Name)
			continue
		}
		if tool.Annotations == nil {
			t.Errorf("tool %q sin Annotations", tool.Name)
			continue
		}
		if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Errorf("tool %q debía tener OpenWorldHint=false", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint != wantRO {
			t.Errorf("tool %q ReadOnlyHint=%v, want %v", tool.Name, tool.Annotations.ReadOnlyHint, wantRO)
		}
	}

	// Ejercitar remember con type/scope/tags, memory_evolve, sprint y stats(daily).
	root := filepath.Join(t.TempDir(), "proj-mcp")
	call := func(name string, args map[string]any) string {
		t.Helper()
		res, cErr := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if cErr != nil || res.IsError {
			t.Fatalf("CallTool(%s) err=%v isErr=%v text=%s", name, cErr, res.IsError, textOf(res))
		}
		return textOf(res)
	}

	r1 := call("remember", map[string]any{
		"root_path": root, "content": "usar postgres inicial", "type": "decision", "scope": "project", "tags": []string{"db"},
	})
	if !strings.Contains(r1, "memoria #1") {
		t.Fatalf("remember 1 inesperado: %s", r1)
	}
	call("remember", map[string]any{
		"root_path": root, "content": "usar sqlite modernc sin cgo", "type": "decision", "scope": "project", "tags": []string{"db"},
	})

	evSup := call("memory_evolve", map[string]any{
		"action": "supersede", "memory_id": 1, "superseded_by_id": 2, "reason": "local-first",
	})
	if !strings.Contains(evSup, "reemplazada por #2") {
		t.Fatalf("memory_evolve supersede inesperado: %s", evSup)
	}
	evHist := call("memory_evolve", map[string]any{"action": "history", "memory_id": 1})
	if !strings.Contains(evHist, "invalidada_por=#2") {
		t.Fatalf("memory_evolve history inesperado: %s", evHist)
	}

	spStart := call("sprint", map[string]any{"action": "start", "root_path": root, "goal": "MCP v2 universal"})
	if !strings.Contains(spStart, "sprint #1 iniciado") {
		t.Fatalf("sprint start inesperado: %s", spStart)
	}
	spStatus := call("sprint", map[string]any{"action": "status", "root_path": root})
	if !strings.Contains(spStatus, "MCP v2 universal") {
		t.Fatalf("sprint status inesperado: %s", spStatus)
	}
	spReport := call("sprint", map[string]any{"action": "report", "sprint_id": 1})
	if !strings.Contains(spReport, "cache_hit_rate:") {
		t.Fatalf("sprint report inesperado: %s", spReport)
	}
	spClose := call("sprint", map[string]any{"action": "close", "sprint_id": 1})
	if !strings.Contains(spClose, "cerrado") {
		t.Fatalf("sprint close inesperado: %s", spClose)
	}

	stDaily := call("stats", map[string]any{"mode": "daily", "days": 7})
	if !strings.Contains(stDaily, "sin actividad") && !strings.Contains(stDaily, "FECHA") {
		t.Fatalf("stats(daily) inesperado: %s", stDaily)
	}
}
