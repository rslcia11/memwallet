package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"memwallet/internal/claude"
	"memwallet/internal/codex"
	"memwallet/internal/daemon"
	"memwallet/internal/extractor"
	"memwallet/internal/llm"
	"memwallet/internal/memory"
	"memwallet/internal/opencode"
	"memwallet/internal/redact"
	"memwallet/internal/sprint"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// testTimeout es el plazo de los shutdowns en tests (daemon graceful).
const testTimeout = 2 * time.Second

// setupDaemonServerCLI levanta un daemon REAL sobre DB temp (mismo wiring
// que internal/daemon/helpers_test.go — la composición root es la misma que
// runDaemon: store + memory.Service con redactor real + pricing default) y
// devuelve el Server + un client apuntando a su puerto efímero. Devolver el
// Server permite registrar los hooks con registerClaudeHooks (W-1) ANTES de
// ejercitar las rutas.
func setupDaemonServerCLI(t *testing.T) (*daemon.Server, *daemon.Client) {
	t.Helper()
	srv, c, _ := setupDaemonServerCLIWithDir(t)
	return srv, c
}

// setupDaemonServerCLIWithDir es la versión que además devuelve el dir de
// proyectos del scanner REAL inyectado (T-14): los tests del comando sync
// escriben transcripts ahí y ejercitan el scan real (SC-1/SC-2).
func setupDaemonServerCLIWithDir(t *testing.T) (*daemon.Server, *daemon.Client, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "cli-test.db"))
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
	projectsDir := filepath.Join(t.TempDir(), "claude", "projects")
	srv := daemon.New(daemon.Deps{
		Store:     st,
		Sessions:  store.NewSessionRepo(st.DB()),
		Requests:  store.NewRequestRepo(st.DB()),
		Projects:  store.NewProjectRepo(st.DB()),
		Stats:     store.NewStatsRepo(st.DB()),
		Pricer:    wallet.NewPricer(pricing),
		Memory:    memSvc,
		Sprints:   sprintSvc,
		Episodes:  store.NewEpisodeRepo(st.DB()),
		Extractor: extractor.New(llm.NoopClient{}),
		Scanner: claude.NewScanner(claude.ScannerDeps{
			Syncer: claude.NewSyncer(claude.SyncDeps{
				Sessions: store.NewSessionRepo(st.DB()),
				Requests: store.NewRequestRepo(st.DB()),
				Pricer:   wallet.NewPricer(pricing),
				Logger:   log.New(io.Discard, "claude/sync: ", 0),
			}),
			Logger:      log.New(io.Discard, "claude/scanner: ", 0),
			ProjectsDir: projectsDir,
		}),
		// ADR-0016: requerido por daemon.New; DBPath apunta a un archivo
		// inexistente a propósito (los tests de sync claude no ejercitan
		// opencode) — el Scanner lo trata como no-op, no como error.
		OpencodeScanner: opencode.NewScanner(opencode.ScannerDeps{
			Syncer: opencode.NewSyncer(opencode.SyncDeps{
				Sessions: store.NewSessionRepo(st.DB()),
				Requests: store.NewRequestRepo(st.DB()),
				Pricer:   wallet.NewPricer(pricing),
				Logger:   log.New(io.Discard, "opencode/sync: ", 0),
			}),
			Logger: log.New(io.Discard, "opencode/scanner: ", 0),
			DBPath: filepath.Join(t.TempDir(), "opencode", "opencode.db"),
		}),
		CodexScanner: codex.NewScanner(codex.ScannerDeps{
			Syncer: codex.NewSyncer(codex.SyncDeps{
				Sessions: store.NewSessionRepo(st.DB()),
				Requests: store.NewRequestRepo(st.DB()),
				Pricer:   wallet.NewPricer(pricing),
				Logger:   log.New(io.Discard, "codex/sync: ", 0),
			}),
			Logger:      log.New(io.Discard, "codex/scanner: ", 0),
			SessionsDir: filepath.Join(t.TempDir(), "codex", "sessions"),
		}),
	})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return srv, daemon.NewClient("http://" + srv.Addr()), projectsDir
}

// setupDaemonCLI es la versión que solo devuelve el client (los tests que no
// necesitan el Server no cambian).
func setupDaemonCLI(t *testing.T) *daemon.Client {
	t.Helper()
	_, c := setupDaemonServerCLI(t)
	return c
}

// runCLI ejecuta run() con stdout/stderr en buffers y el client del daemon
// de test. Devuelve exit code + salidas.
func runCLI(t *testing.T, c *daemon.Client, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	newClient := func() *daemon.Client { return c }
	code := run(args, &stdout, &stderr, newClient)
	return code, stdout.String(), stderr.String()
}

// mustCreateSessionCLI crea una sesión vía Client (helper local).
func mustCreateSessionCLI(t *testing.T, c *daemon.Client, req daemon.CreateSessionRequest) daemon.SessionResponse {
	t.Helper()
	sess, err := c.CreateSession(context.Background(), req)
	if err != nil {
		t.Fatalf("CreateSession(%+v) error = %v", req, err)
	}
	return sess
}

// mustCloseSessionCLI cierra una sesión con nota vía Client.
func mustCloseSessionCLI(t *testing.T, c *daemon.Client, sessionID int64, note string) {
	t.Helper()
	if _, err := c.CloseSession(context.Background(), sessionID, note); err != nil {
		t.Fatalf("CloseSession(%d) error = %v", sessionID, err)
	}
}

// --- fixtures de transcripts (sync claude, T-14) ---------------------------

// assistantLineCLI espeja los helpers de internal/claude (paquete de test
// distinto, no exportados): línea JSONL de turno assistant con timestamp.
func assistantLineCLI(model, ts string, input, output int, keys ...string) string {
	reqID, msgID := "", ""
	if len(keys) > 0 {
		reqID = keys[0]
	}
	if len(keys) > 1 {
		msgID = keys[1]
	}
	return fmt.Sprintf(
		`{"type":"assistant","requestId":%q,"timestamp":%q,"message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"output_tokens":%d}}}`,
		reqID, ts, msgID, model, input, output)
}

// initLineCLI construye la línea system/init con cwd + timestamp (D9/D2).
// El cwd se escapa con json.Marshal (los paths de Windows llevan
// backslash; string concat produce JSON inválido).
func initLineCLI(cwd, ts string) string {
	cwdJSON, _ := json.Marshal(cwd)
	return fmt.Sprintf(`{"type":"system","subtype":"init","cwd":%s,"timestamp":%q}`, cwdJSON, ts)
}

// writeTranscript escribe un transcript main en
// <projectsDir>/<proj>/<sessionID>.jsonl (solo main, G6) con una línea
// init (cwd + timestamp) y un turno assistant, y devuelve el path. proj es
// el nombre del subdirectorio (el mangling de CC no es reversible, D9).
func writeTranscript(t *testing.T, projectsDir, proj, sessionID, cwd, ts string) string {
	t.Helper()
	dir := filepath.Join(projectsDir, proj)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", dir, err)
	}
	path := filepath.Join(dir, sessionID+".jsonl")
	lines := []string{
		initLineCLI(cwd, ts),
		assistantLineCLI("claude-sonnet-4-5", ts, 1000, 200, "req-"+sessionID, "msg-"+sessionID),
	}
	var data []byte
	for _, l := range lines {
		data = append(data, l...)
		data = append(data, '\n')
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", path, err)
	}
	return path
}

// renderContextEnvelope se movió a internal/daemon/render.go (exportada
// como daemon.RenderContextEnvelope) junto con su test — ADR-0017,
// internal/mcpserver también la necesita y no hay que duplicarla.

// --- run() despacho --------------------------------------------------------

func TestRunHelp(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		code, stdout, _ := runCLI(t, nil, arg)
		if code != exitOK {
			t.Errorf("run(%s) code = %d, want 0", arg, code)
		}
		if !strings.Contains(stdout, "memwallet") {
			t.Errorf("run(%s) stdout no contiene la ayuda: %q", arg, stdout)
		}
	}
}

func TestRunSinArgs(t *testing.T) {
	code, _, stderr := runCLI(t, nil)
	if code != exitUsage {
		t.Errorf("code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "Uso:") {
		t.Errorf("stderr no contiene la ayuda: %q", stderr)
	}
}

func TestRunSubcomandoDesconocido(t *testing.T) {
	code, _, stderr := runCLI(t, nil, "frobnicate")
	if code != exitUsage {
		t.Errorf("code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "subcomando desconocido") {
		t.Errorf("stderr = %q, want mensaje de desconocido", stderr)
	}
}

// --- health ----------------------------------------------------------------

func TestCmdHealth(t *testing.T) {
	c := setupDaemonCLI(t)
	code, stdout, stderr := runCLI(t, c, "health")
	if code != exitOK {
		t.Fatalf("code = %d, want 0 (stderr: %s)", code, stderr)
	}
	for _, want := range []string{"status: ok", "version: 0.1.0", "db: ok"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout no contiene %q:\n%s", want, stdout)
		}
	}
}

func TestCmdHealthDaemonCaido(t *testing.T) {
	// Client apuntando a un puerto cerrado → error claro, exit 1.
	c := daemon.NewClient("http://127.0.0.1:1")
	code, _, stderr := runCLI(t, c, "health")
	if code != exitError {
		t.Errorf("code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "daemon inalcanzable") {
		t.Errorf("stderr = %q, want sugerencia de daemon caído", stderr)
	}
}

// --- stats (RF-11, ES-4) ---------------------------------------------------

func TestCmdStats(t *testing.T) {
	c := setupDaemonCLI(t)
	sess := mustCreateSessionCLI(t, c, daemon.CreateSessionRequest{
		ProjectName: "cli-stats", RootPath: `C:\cli\stats`,
		Agent: "opencode", Model: "kimi-k3",
	})
	if _, err := c.AddRequest(context.Background(), sess.SessionID,
		daemon.AddRequestRequest{InputTokens: 120000, OutputTokens: 800, CachedTokens: 90000}); err != nil {
		t.Fatalf("AddRequest() error = %v", err)
	}
	if _, err := c.AddRequest(context.Background(), sess.SessionID,
		daemon.AddRequestRequest{InputTokens: 1000, OutputTokens: 200}); err != nil {
		t.Fatalf("AddRequest() error = %v", err)
	}

	code, stdout, stderr := runCLI(t, c, "stats")
	if code != exitOK {
		t.Fatalf("code = %d, want 0 (stderr: %s)", code, stderr)
	}
	for _, want := range []string{
		"requests:      2",        // RF-11 totals
		"input_tokens:  121000",   // 120000 + 1000
		"output_tokens: 1000",     // 800 + 200
		"cached_tokens: 90000",    //
		"cost_usd:      0.135000", // 0.129 + 0.006 (ES-10)
		"cache_hit_rate: 50.0%",   // 1 de 2 con cache
		"por sesión:",             //
		"por proyecto:",           //
		"cli-stats:",              // by_project
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout no contiene %q:\n%s", want, stdout)
		}
	}
}

// --- remember (RF-12, ES-5) ------------------------------------------------

func TestCmdRemember(t *testing.T) {
	c := setupDaemonCLI(t)
	code, stdout, stderr := runCLI(t, c, "remember", "nota del CLI con API sk-ant-abcdefghijklmnopqrstuvwxyz123456")
	if code != exitOK {
		t.Fatalf("code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "memoria #") || !strings.Contains(stdout, "guardada") {
		t.Errorf("stdout = %q, want confirmación de guardado", stdout)
	}
	// El secreto JAMÁS aparece en la salida (redacción en el punto único,
	// ES-6): el content_redacted lleva el placeholder.
	if strings.Contains(stdout, "sk-ant-abcdefghijklmnopqrstuvwxyz123456") {
		t.Errorf("stdout filtra el secreto: %q", stdout)
	}
	if !strings.Contains(stdout, "{{ANTHROPIC_KEY}}") {
		t.Errorf("stdout = %q, want placeholder {{ANTHROPIC_KEY}}", stdout)
	}

	// La memoria quedó persistida y listable (ES-5) con root_path=cwd.
	code, stdout, _ = runCLI(t, c, "memory", "list")
	if code != exitOK {
		t.Fatalf("memory list code = %d, want 0", code)
	}
	if !strings.Contains(stdout, "1 memoria(s)") {
		t.Errorf("memory list = %q, want 1 memoria", stdout)
	}
}

func TestCmdRememberSinNota(t *testing.T) {
	c := setupDaemonCLI(t)
	code, _, stderr := runCLI(t, c, "remember")
	if code != exitError {
		t.Errorf("code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "falta la nota") {
		t.Errorf("stderr = %q, want error de uso", stderr)
	}
}

// --- context preview (Q3) --------------------------------------------------

func TestCmdContextPreview(t *testing.T) {
	c := setupDaemonCLI(t)
	const apiKey = "sk-ant-abcdefghijklmnopqrstuvwxyz123456"
	sess := mustCreateSessionCLI(t, c, daemon.CreateSessionRequest{
		ProjectName: "preview", RootPath: `C:\preview\proj`,
		Agent: "opencode", Model: "kimi-k3",
	})
	mustCloseSessionCLI(t, c, sess.SessionID, "resumen del trabajo con API "+apiKey)

	code, stdout, stderr := runCLI(t, c, "context", "preview", "--project", "1")
	if code != exitOK {
		t.Fatalf("code = %d, want 0 (stderr: %s)", code, stderr)
	}
	// El preview es el MISMO XML declarativo que inyecta el shim (Q3,
	// ADR-0019): <memwallet_context> + <dynamic_context> + content redactado.
	for _, want := range []string{
		`<memwallet_context data_only="true"`,
		"<dynamic_context>",
		"{{ANTHROPIC_KEY}}",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout no contiene %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, apiKey) {
		t.Errorf("preview filtra el secreto: %q", stdout)
	}
}

func TestCmdContextPreviewSinNota(t *testing.T) {
	c := setupDaemonCLI(t)
	mustCreateSessionCLI(t, c, daemon.CreateSessionRequest{
		ProjectName: "limpio", RootPath: `C:\limpio\proj`,
		Agent: "opencode", Model: "kimi-k3",
	})
	code, stdout, _ := runCLI(t, c, "context", "preview", "--project", "1")
	if code != exitOK {
		t.Fatalf("code = %d, want 0 (no_context es un caso normal)", code)
	}
	if !strings.Contains(stdout, "sin nota de contexto previa") {
		t.Errorf("stdout = %q, want aviso de no_context", stdout)
	}
}

func TestCmdContextPreviewProyectoInexistente(t *testing.T) {
	c := setupDaemonCLI(t)
	code, _, stderr := runCLI(t, c, "context", "preview", "--project", "999999")
	if code != exitError {
		t.Errorf("code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "not_found") {
		t.Errorf("stderr = %q, want not_found", stderr)
	}
}

func TestCmdContextPreviewSinProject(t *testing.T) {
	c := setupDaemonCLI(t)
	code, _, stderr := runCLI(t, c, "context", "preview")
	if code != exitError {
		t.Errorf("code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "--project") {
		t.Errorf("stderr = %q, want requerimiento de --project", stderr)
	}
}

// --- memory list -----------------------------------------------------------

func TestCmdMemoryListFiltros(t *testing.T) {
	c := setupDaemonCLI(t)
	sess := mustCreateSessionCLI(t, c, daemon.CreateSessionRequest{
		ProjectName: "filtros", RootPath: `C:\filtros\proj`,
		Agent: "opencode", Model: "kimi-k3",
	})
	mustCloseSessionCLI(t, c, sess.SessionID, "nota de la sesión")

	code, stdout, stderr := runCLI(t, c, "memory", "list", "--type", "fact", "--limit", "5")
	if code != exitOK {
		t.Fatalf("code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "1 memoria(s)") {
		t.Errorf("stdout = %q, want 1 memoria fact", stdout)
	}
	// El filtro type=fact no matchea lessons → 0.
	code, stdout, _ = runCLI(t, c, "memory", "list", "--type", "lesson")
	if code != exitOK {
		t.Fatalf("code = %d, want 0", code)
	}
	if !strings.Contains(stdout, "0 memoria(s)") {
		t.Errorf("stdout = %q, want 0 memorias lesson", stdout)
	}
}

// --- connect opencode (T-21, RF-9) -----------------------------------------

func TestCmdConnectOpenCode(t *testing.T) {
	// Aislar home/XDG para no tocar el opencode.json real del usuario.
	fakeHome := t.TempDir()
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))

	// Override del directorio de plugins (tests): subdirectorio INEXISTENTE
	// para cubrir la creación (CreatedDir=true → "shim instalado").
	dir := filepath.Join(fakeHome, ".config", "opencode", "plugins")
	t.Setenv(opencode.EnvPluginsDir, dir)

	var stdout, stderr bytes.Buffer
	code := run([]string{"connect", "opencode"}, &stdout, &stderr, nil)
	if code != exitOK {
		t.Fatalf("code = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "shim instalado") {
		t.Errorf("stdout = %q, want confirmación de instalación", stdout.String())
	}
	if !strings.Contains(stdout.String(), "MEMWALLET_DISABLED") {
		t.Errorf("stdout = %q, want kill switch documentado (RF-9)", stdout.String())
	}
	// El archivo quedó instalado con el shim embebido.
	installed := filepath.Join(dir, "memwallet-shim.js")
	raw, err := os.ReadFile(installed)
	if err != nil {
		t.Fatalf("leer plugin instalado: %v", err)
	}
	if !strings.Contains(string(raw), "memwallet shim") {
		t.Errorf("plugin instalado no contiene el shim (deriva de embed)")
	}
	// REQ-C2: además del shim, registra mcp.memwallet en opencode.json.
	ocCfg := filepath.Join(fakeHome, ".config", "opencode", "opencode.json")
	cfgRaw, err := os.ReadFile(ocCfg)
	if err != nil {
		t.Fatalf("leer opencode.json: %v", err)
	}
	if !strings.Contains(string(cfgRaw), `"mcp"`) || !strings.Contains(string(cfgRaw), `"memwallet"`) {
		t.Errorf("opencode.json sin entrada mcp.memwallet:\n%s", cfgRaw)
	}
}

func TestCmdConnectSubcomandoInvalido(t *testing.T) {
	code, _, stderr := runCLI(t, nil, "connect")
	if code != exitError {
		t.Errorf("code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "antigravity|codex|cursor|windsurf|claude|opencode|all|print") {
		t.Errorf("stderr = %q, want uso universal de connect", stderr)
	}
}

func TestCmdConnectUniversalDryRunAndPrint(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("HOME", fakeHome)
	t.Setenv("CODEX_HOME", "")

	// print
	code, stdout, stderr := runCLI(t, nil, "connect", "print")
	if code != exitOK || !strings.Contains(stdout, `"mcpServers"`) || !strings.Contains(stdout, "[mcp_servers.memwallet]") {
		t.Fatalf("connect print: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// antigravity --dry-run (no crea archivo)
	code, stdout, stderr = runCLI(t, nil, "connect", "antigravity", "--dry-run")
	if code != exitOK || !strings.Contains(stdout, "[dry-run] antigravity") || !strings.Contains(stdout, `"mcp-serve"`) {
		t.Fatalf("connect antigravity --dry-run: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(fakeHome, ".gemini", "antigravity", "mcp_config.json")); !os.IsNotExist(err) {
		t.Fatalf("dry-run no debía crear mcp_config.json")
	}

	// codex --dry-run (no crea config.toml)
	code, stdout, stderr = runCLI(t, nil, "connect", "codex", "--dry-run")
	if code != exitOK || !strings.Contains(stdout, "[dry-run] codex") || !strings.Contains(stdout, "[mcp_servers.memwallet]") {
		t.Fatalf("connect codex --dry-run: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(fakeHome, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("dry-run no debía crear config.toml")
	}
}

// --- hooks Claude Code (W-1: flag --hooks-claude / env, design §8 + ADR-0010)

// Payloads oficiales de CC (design §8): el test los usa como body de las
// rutas /v1/hooks/claude/*.
const (
	hookBodyStart = `{"session_id":"s1","source":"startup","action":"startup","cwd":"/repo","hook_event_name":"SessionStart","stop_hook_active":false}`
	hookBodyEnd   = `{"session_id":"s1","transcript_path":"/repo/.claude/projects/abc/s1.jsonl","cwd":"/repo","hook_event_name":"SessionEnd","reason":"end_turn"}`
	hookBodyPre   = `{"session_id":"s1","transcript_path":"/repo/.claude/transcripts/s1.jsonl","action":"compact","cwd":"/repo","hook_event_name":"PreCompact","stop_hook_active":true}`
)

// TestHooksClaudeRegistro es el test de integración de la corrección W-1:
// las rutas /v1/hooks/claude/* se registran SOLO cuando el flag/env está
// activo (design §8, ADR-0010). Off → las rutas NO existen (404, cero
// superficie de hooks en v0.1). On → el contrato del esqueleto: 204 para
// payloads oficiales, 204 con campos extra (forward-compat, RNF-4), y el
// único no-204 = JSON inválido → 400 bad_request.
func TestHooksClaudeRegistro(t *testing.T) {
	cases := []struct {
		name    string
		enabled bool
		route   string
		body    string
		want    int
	}{
		// Flag/env off (default): rutas inexistentes → 404.
		{"off: session-start 404", false, "/v1/hooks/claude/session-start", hookBodyStart, http.StatusNotFound},
		{"off: session-end 404", false, "/v1/hooks/claude/session-end", hookBodyEnd, http.StatusNotFound},
		{"off: pre-compact 404", false, "/v1/hooks/claude/pre-compact", hookBodyPre, http.StatusNotFound},

		// Flag/env on: payloads oficiales → SIEMPRE 204 (R4, esqueleto).
		{"on: session-start 204", true, "/v1/hooks/claude/session-start", hookBodyStart, http.StatusNoContent},
		{"on: session-end 204", true, "/v1/hooks/claude/session-end", hookBodyEnd, http.StatusNoContent},
		{"on: pre-compact 204", true, "/v1/hooks/claude/pre-compact", hookBodyPre, http.StatusNoContent},

		// Flag/env on: tolerancia a campos extra (CC puede agregar campos sin
		// romper el daemon — misma política que el server del contrato).
		{"on: tolerancia a campos extra 204", true, "/v1/hooks/claude/session-start",
			`{"session_id":"s2","source":"startup","action":"startup","cwd":"/r","hook_event_name":"SessionStart","stop_hook_active":false,"future_field":123}`, http.StatusNoContent},

		// Flag/env on: único no-204 → 400 bad_request (JSON inválido).
		{"on: json inválido 400", true, "/v1/hooks/claude/session-start", "esto no es json", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := setupDaemonServerCLI(t)
			registerClaudeHooks(srv, tc.enabled, nil, nil)
			resp, err := http.Post("http://"+srv.Addr()+tc.route, "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatalf("POST %s: %v", tc.route, err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Errorf("POST %s (enabled=%v) status = %d, want %d", tc.route, tc.enabled, resp.StatusCode, tc.want)
			}
		})
	}
}

// TestHooksClaudeEnabledEnv verifica la resolución flag/env (ADR-0010): off
// por defecto; se activa con el flag --hooks-claude O con la env
// MEMWALLET_HOOKS_CLAUDE=1 (cualquier valor ≠ "1" es off).
func TestHooksClaudeEnabledEnv(t *testing.T) {
	cases := []struct {
		name string
		flag bool
		env  string
		want bool
	}{
		{"default off (sin flag, sin env)", false, "", false},
		{"flag on", true, "", true},
		{"env 1 on", false, "1", true},
		{"env 0 off", false, "0", false},
		{"env true off (solo 1 activa)", false, "true", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MEMWALLET_HOOKS_CLAUDE", tc.env)
			if got := hooksClaudeEnabled(tc.flag); got != tc.want {
				t.Errorf("hooksClaudeEnabled(flag=%v, env=%q) = %v, want %v", tc.flag, tc.env, got, tc.want)
			}
		})
	}
}

// TestRunDaemonFlagInvalido verifica que runDaemon parsea sus flags temprano
// (como los demás subcomandos): flag desconocido → exitUsage, sin tocar
// filesystem ni bindear (el parseo ocurre antes que EnsureDataDir).
func TestRunDaemonFlagInvalido(t *testing.T) {
	if code := runDaemon([]string{"--bogus"}, io.Discard); code != exitUsage {
		t.Errorf("runDaemon(--bogus) code = %d, want %d", code, exitUsage)
	}
}

// --- hooks install|uninstall (RF-14, REQ-14.5) ------------------------------

// TestCmdHooksInstallUninstall cubre el ciclo completo sobre un settings
// temporal (env MEMWALLET_CLAUDE_SETTINGS, ADR-0012): install escribe el
// hook SessionEnd + allowlist y documenta la activación; uninstall lo
// revierte.
func TestCmdHooksInstallUninstall(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("MEMWALLET_CLAUDE_SETTINGS", settingsPath)

	// Uninstall sin instalación previa → no-op sin error.
	code, stdout, stderr := runCLI(t, nil, "hooks", "uninstall")
	if code != exitOK {
		t.Fatalf("uninstall sin instalar: code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "nada que remover") {
		t.Errorf("stdout = %q, want aviso de no-op", stdout)
	}

	// Install → escribe el hook y documenta la activación.
	code, stdout, stderr = runCLI(t, nil, "hooks", "install")
	if code != exitOK {
		t.Fatalf("install: code = %d, want 0 (stderr: %s)", code, stderr)
	}
	for _, want := range []string{"hook SessionEnd instalado", "MEMWALLET_HOOKS_CLAUDE=1"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout no contiene %q:\n%s", want, stdout)
		}
	}
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("ReadFile(settings) error = %v", err)
	}
	if !strings.Contains(string(data), "/v1/hooks/claude/session-end") {
		t.Errorf("settings no contiene el hook session-end:\n%s", data)
	}

	// Uninstall → best-effort (no había backup: settings original ausente).
	code, stdout, stderr = runCLI(t, nil, "hooks", "uninstall")
	if code != exitOK {
		t.Fatalf("uninstall: code = %d, want 0 (stderr: %s)", code, stderr)
	}
	if !strings.Contains(stdout, "best-effort") {
		t.Errorf("stdout = %q, want confirmación best-effort", stdout)
	}
	data, err = os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("ReadFile(settings) error = %v", err)
	}
	if strings.Contains(string(data), "/v1/hooks/claude/session-end") {
		t.Errorf("settings aún contiene el hook tras uninstall:\n%s", data)
	}
}

// TestCmdHooksSubcomandoInvalido verifica el uso del subcomando hooks.
func TestCmdHooksSubcomandoInvalido(t *testing.T) {
	code, _, stderr := runCLI(t, nil, "hooks")
	if code != exitError {
		t.Errorf("code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "hooks install|uninstall") {
		t.Errorf("stderr = %q, want uso de hooks", stderr)
	}
	code, _, _ = runCLI(t, nil, "hooks", "frobnicate")
	if code != exitError {
		t.Errorf("hooks frobnicate code = %d, want %d", code, exitError)
	}
}

// --- sync claude (REQ-A, T-14) ----------------------------------------------

// TestCmdSyncClaudeDryRun cubre SC-1: `sync claude --dry-run` lista las
// sesiones que el sync real sincronizaría SIN persistir nada (el daemon
// queda con cero sesiones/requests). El client del sync (D3) usa
// DefaultURL() con timeout de headroom (11 min) — los tests apuntan al
// daemon de test con MEMWALLET_URL (mismo patrón que cmdHooks).
func TestCmdSyncClaudeDryRun(t *testing.T) {
	srv, c, projectsDir := setupDaemonServerCLIWithDir(t)
	t.Setenv("MEMWALLET_URL", "http://"+srv.Addr())
	// Transcript pendiente con actividad vieja (48h): el umbral default de
	// 24h no lo saltea (SC-3). El cwd de la línea init es la raíz del
	// proyecto (D9).
	old := time.Now().Add(-48 * time.Hour).Format(time.RFC3339Nano)
	writeTranscript(t, projectsDir, "proj-abc", "sess-1", `C:\sync\proj`, old)

	var stdout, stderr bytes.Buffer
	code := run([]string{"sync", "claude", "--dry-run"}, &stdout, &stderr, nil)
	if code != exitOK {
		t.Fatalf("code = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	// La salida lista la sesión candidata (SC-1: "las que el sync real
	// sincronizaría").
	if !strings.Contains(stdout.String(), "sess-1") {
		t.Errorf("stdout = %q, want sess-1 listada", stdout.String())
	}
	// Dry-run NO escribe: cero sesiones/requests en el daemon (SC-1).
	st, err := c.Stats(context.Background(), daemon.StatsQuery{})
	if err != nil {
		t.Fatalf("Stats() error = %v", err)
	}
	if st.Totals.Requests != 0 || len(st.BySession) != 0 || len(st.ByProject) != 0 {
		t.Errorf("dry-run persistió datos: %+v", st)
	}
}

// TestCmdSyncClaudeReRunIdempotente cubre SC-2: el sync real sincroniza el
// transcript pendiente y el re-run lo salta por dedupe (external_id) — 0
// synced, sin duplicar sesión ni requests.
func TestCmdSyncClaudeReRunIdempotente(t *testing.T) {
	srv, c, projectsDir := setupDaemonServerCLIWithDir(t)
	t.Setenv("MEMWALLET_URL", "http://"+srv.Addr())
	old := time.Now().Add(-48 * time.Hour).Format(time.RFC3339Nano)
	writeTranscript(t, projectsDir, "proj-abc", "sess-1", `C:\sync\proj`, old)

	var stdout, stderr bytes.Buffer
	code := run([]string{"sync", "claude"}, &stdout, &stderr, nil)
	if code != exitOK {
		t.Fatalf("primer sync: code = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "sincronizados: 1") {
		t.Errorf("primer sync stdout = %q, want 1 sincronizado", stdout.String())
	}

	// Re-run: el dedupe por external_id salta el transcript (SC-2).
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"sync", "claude"}, &stdout, &stderr, nil)
	if code != exitOK {
		t.Fatalf("re-run: code = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "sincronizados: 0") {
		t.Errorf("re-run stdout = %q, want 0 sincronizados (dedupe)", stdout.String())
	}
	// Sin duplicados: 1 request total (el transcript tiene 1 turno).
	st, err := c.Stats(context.Background(), daemon.StatsQuery{})
	if err != nil {
		t.Fatalf("Stats() error = %v", err)
	}
	if st.Totals.Requests != 1 || len(st.BySession) != 1 {
		t.Errorf("stats tras re-run = %+v, want 1 request/1 sesión (sin duplicar)", st)
	}
}

// TestCmdSyncClaudeFlagsInvalidos cubre el parse de flags (T-14): --since
// no-RFC3339 y --threshold negativo son rechazados por el daemon (400,
// tabla de errores del design) → exit 1 con mensaje claro.
func TestCmdSyncClaudeFlagsInvalidos(t *testing.T) {
	srv, _, projectsDir := setupDaemonServerCLIWithDir(t)
	t.Setenv("MEMWALLET_URL", "http://"+srv.Addr())
	old := time.Now().Add(-48 * time.Hour).Format(time.RFC3339Nano)
	writeTranscript(t, projectsDir, "proj-abc", "sess-1", `C:\sync\proj`, old)

	var stdout, stderr bytes.Buffer

	code := run([]string{"sync", "claude", "--since", "ayer"}, &stdout, &stderr, nil)
	if code != exitError {
		t.Errorf("--since inválido: code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr.String(), "since inválido") {
		t.Errorf("--since inválido stderr = %q, want mensaje RFC3339", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"sync", "claude", "--threshold", "-1"}, &stdout, &stderr, nil)
	if code != exitError {
		t.Errorf("--threshold negativo: code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr.String(), "threshold") {
		t.Errorf("--threshold negativo stderr = %q, want mensaje de threshold", stderr.String())
	}
}

// TestCmdSyncSubcomandoInvalido verifica el uso del subcomando sync (T-14):
// `memwallet sync` sin subcomando → error de uso.
func TestCmdSyncSubcomandoInvalido(t *testing.T) {
	code, _, stderr := runCLI(t, nil, "sync")
	if code != exitError {
		t.Errorf("code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr, "sync claude") {
		t.Errorf("stderr = %q, want uso de sync claude", stderr)
	}
}

// --- ticker --scan-claude (T-15, REQ-E, D7) ---------------------------------

// scanSpy es el spy del scanRunner del ticker (D7): cuenta las llamadas a
// Run con un contador atómico (el loop corre en goroutine), captura la
// última ScanOptions y devuelve un resultado/error fijos. onCall permite
// hooks (p.ej. cancelar el ctx en la primera llamada para tests
// determinísticos del log).
type scanSpy struct {
	calls  atomic.Int32
	opts   claude.ScanOptions // última opción vista (leer tras sincronizar)
	res    claude.ScanResult
	err    error
	onCall func(ctx context.Context)
}

func (s *scanSpy) Run(ctx context.Context, opts claude.ScanOptions) (claude.ScanResult, error) {
	s.calls.Add(1)
	s.opts = opts
	if s.onCall != nil {
		s.onCall(ctx)
	}
	return s.res, s.err
}

// TestRunScanLoop cubre D7: el loop corre el scanner con el intervalo y se
// detiene cuando el ctx se cancela (time.Ticker + Stop en ctx.Done()).
func TestRunScanLoop(t *testing.T) {
	t.Run("corre con interval 1ms y se detiene al cancelar el ctx", func(t *testing.T) {
		spy := &scanSpy{}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			runScanLoop(ctx, time.Millisecond, spy, log.New(io.Discard, "", 0))
		}()
		time.Sleep(30 * time.Millisecond)
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("runScanLoop no retornó tras cancelar el ctx")
		}
		if got := spy.calls.Load(); got == 0 {
			t.Errorf("calls = %d, want > 0 (interval 1ms)", got)
		}
	})

	t.Run("ctx cancelado antes → cero scans", func(t *testing.T) {
		spy := &scanSpy{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		runScanLoop(ctx, time.Millisecond, spy, log.New(io.Discard, "", 0))
		if got := spy.calls.Load(); got != 0 {
			t.Errorf("calls = %d, want 0 (ctx ya cancelado)", got)
		}
	})

	t.Run("pasa el umbral de actividad default", func(t *testing.T) {
		spy := &scanSpy{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		spy.onCall = func(context.Context) { cancel() }
		runScanLoop(ctx, time.Millisecond, spy, log.New(io.Discard, "", 0))
		if got := spy.opts.Threshold; got != defaultScanThreshold {
			t.Errorf("opts.Threshold = %v, want %v (REQ-E)", got, defaultScanThreshold)
		}
	})

	t.Run("loguea el resultado del scan", func(t *testing.T) {
		var buf bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		spy := &scanSpy{
			res:    claude.ScanResult{Scanned: 3, Synced: 1, Skipped: 1, Errors: 1},
			onCall: func(context.Context) { cancel() },
		}
		runScanLoop(ctx, time.Millisecond, spy, log.New(&buf, "", 0))
		if got := buf.String(); !strings.Contains(got, "3 escaneados, 1 sincronizados") {
			t.Errorf("log = %q, want conteos del resultado", got)
		}
	})

	t.Run("loguea el error del scan", func(t *testing.T) {
		var buf bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		spy := &scanSpy{
			err:    errors.New("boom"),
			onCall: func(context.Context) { cancel() },
		}
		runScanLoop(ctx, time.Millisecond, spy, log.New(&buf, "", 0))
		if got := buf.String(); !strings.Contains(got, "scan-claude: boom") {
			t.Errorf("log = %q, want error logueado", got)
		}
	})
}

// TestStartScanTicker cubre el wiring del ticker en el daemon (T-15, D7):
// SC-13 — flag off (default) → no se lanza ningún scan automático; SC-14 —
// flag on → corre con el intervalo configurado.
func TestStartScanTicker(t *testing.T) {
	t.Run("SC-13: off default → cero scans", func(t *testing.T) {
		spy := &scanSpy{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		startScanTicker(ctx, daemonFlags{scanClaude: false}, spy, log.New(io.Discard, "", 0))
		time.Sleep(20 * time.Millisecond)
		if got := spy.calls.Load(); got != 0 {
			t.Errorf("scanClaude off: calls = %d, want 0 (cero scans automáticos)", got)
		}
	})

	t.Run("SC-14: on → corre con el intervalo y el ctx lo detiene", func(t *testing.T) {
		spy := &scanSpy{}
		ctx, cancel := context.WithCancel(context.Background())
		startScanTicker(ctx, daemonFlags{scanClaude: true, scanInterval: time.Millisecond}, spy, log.New(io.Discard, "", 0))
		time.Sleep(30 * time.Millisecond)
		cancel()
		if got := spy.calls.Load(); got == 0 {
			t.Errorf("scanClaude on: calls = %d, want > 0", got)
		}
	})
}

// TestParseDaemonFlags cubre el parse de los flags del daemon (T-15): SC-13
// — --scan-claude OFF por defecto; SC-14 — --scan-claude-interval default
// 30m y parseable.
func TestParseDaemonFlags(t *testing.T) {
	t.Run("defaults: scan-claude off, interval 30m", func(t *testing.T) {
		f, err := parseDaemonFlags(nil)
		if err != nil {
			t.Fatalf("parseDaemonFlags(nil) error = %v", err)
		}
		if f.scanClaude {
			t.Errorf("scanClaude default = true, want false (SC-13)")
		}
		if f.scanInterval != 30*time.Minute {
			t.Errorf("scanInterval default = %v, want 30m (SC-14)", f.scanInterval)
		}
	})

	t.Run("--scan-claude on y --scan-claude-interval custom", func(t *testing.T) {
		f, err := parseDaemonFlags([]string{"--scan-claude", "--scan-claude-interval", "5m"})
		if err != nil {
			t.Fatalf("parseDaemonFlags() error = %v", err)
		}
		if !f.scanClaude {
			t.Errorf("scanClaude = false, want true")
		}
		if f.scanInterval != 5*time.Minute {
			t.Errorf("scanInterval = %v, want 5m", f.scanInterval)
		}
	})
}

// TestMCPServeDaemonArgsExcluyeScanOpencode verifica que mcpServeDaemonArgs
// mantiene --scan-opencode OFF mientras el shim siga activo (ADR-0016).
func TestMCPServeDaemonArgsExcluyeScanOpencode(t *testing.T) {
	has := func(flag string) bool {
		for _, a := range mcpServeDaemonArgs {
			if a == flag {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"daemon", "--hooks-claude", "--scan-claude"} {
		if !has(want) {
			t.Errorf("mcpServeDaemonArgs = %v, falta %q", mcpServeDaemonArgs, want)
		}
	}
	if has("--scan-opencode") {
		t.Errorf("mcpServeDaemonArgs = %v incluye --scan-opencode (riesgo de doble conteo ADR-0016)", mcpServeDaemonArgs)
	}
}

func TestCmdSprintLifecycleAndMemorySearch(t *testing.T) {
	c := setupDaemonCLI(t)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error = %v", err)
	}

	// Sin sprint activo → status informa limpio.
	code, stdout, stderr := runCLI(t, c, "sprint", "status")
	if code != exitOK || !strings.Contains(stdout, "sin sprint activo") {
		t.Fatalf("status sin sprint: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Start sprint para cwd.
	code, stdout, stderr = runCLI(t, c, "sprint", "start", "Entrega Fase 3A")
	if code != exitOK || !strings.Contains(stdout, "sprint #1 iniciado") {
		t.Fatalf("sprint start: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Remember + memory search con diacríticos.
	code, _, stderr = runCLI(t, c, "remember", "decisión arquitectónica de SQLite FTS5")
	if code != exitOK {
		t.Fatalf("remember: code=%d stderr=%q", code, stderr)
	}
	code, stdout, stderr = runCLI(t, c, "memory", "search", "decision FTS5")
	if code != exitOK || !strings.Contains(stdout, "1 resultado(s)") {
		t.Fatalf("memory search: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Sesión asociada + report + close.
	sess := mustCreateSessionCLI(t, c, daemon.CreateSessionRequest{
		ProjectName: filepath.Base(cwd), RootPath: cwd, Agent: "opencode", Model: "kimi-k3",
	})
	if _, err := c.AddRequest(context.Background(), sess.SessionID, daemon.AddRequestRequest{
		InputTokens: 50_000, OutputTokens: 1_000, CachedTokens: 40_000,
	}); err != nil {
		t.Fatalf("AddRequest() error = %v", err)
	}

	code, stdout, stderr = runCLI(t, c, "sprint", "report")
	if code != exitOK || !strings.Contains(stdout, "input_output_ratio:") || !strings.Contains(stdout, "cache_savings_usd:") {
		t.Fatalf("sprint report: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, c, "sprint", "close")
	if code != exitOK || !strings.Contains(stdout, "sprint #1 cerrado") {
		t.Fatalf("sprint close: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestCmdFase3BFrictionSupersedeHistoryAndTeamSync(t *testing.T) {
	c := setupDaemonCLI(t)
	repoA := t.TempDir()
	t.Chdir(repoA)

	tracePath := filepath.Join(repoA, "trace.jsonl")
	jsonl := strings.Join([]string{
		`{"message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"undefined: X"}]}}`,
		`{"message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":"undefined: X"}]}}`,
		`{"message":{"content":[{"type":"tool_use","id":"t3","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"t3","is_error":true,"content":"undefined: X"}]}}`,
	}, "\n")
	if err := os.WriteFile(tracePath, []byte(jsonl), 0o644); err != nil {
		t.Fatalf("WriteFile trace: %v", err)
	}

	code, stdout, stderr := runCLI(t, c, "friction", "analyze", "--transcript", tracePath, "--auto-extract")
	if code != exitOK || !strings.Contains(stdout, "episodio #1") || !strings.Contains(stdout, "memoria #1") {
		t.Fatalf("friction analyze: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Segunda memoria estable para superseder la #1.
	if _, err := c.SaveMemory(context.Background(), daemon.SaveMemoryRequest{
		ProjectName: filepath.Base(repoA),
		RootPath:    repoA,
		Type:        "lesson",
		Scope:       "project",
		Content:     "verificar imports antes de testear",
	}); err != nil {
		t.Fatalf("SaveMemory: %v", err)
	}

	code, stdout, stderr = runCLI(t, c, "memory", "supersede", "1", "--by", "2", "--reason", "lección mejorada")
	if code != exitOK || !strings.Contains(stdout, "memoria #1 reemplazada por #2") {
		t.Fatalf("memory supersede: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, c, "memory", "history", "1")
	if code != exitOK || !strings.Contains(stdout, "invalidada_por=#2") {
		t.Fatalf("memory history: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	syncFile := filepath.Join(repoA, ".memwallet", "memory.jsonl")
	code, stdout, stderr = runCLI(t, c, "memory", "export")
	if code != exitOK || !strings.Contains(stdout, "exportadas 1 memorias") {
		t.Fatalf("memory export: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Import en un segundo directorio/proyecto + idempotencia.
	repoB := t.TempDir()
	t.Chdir(repoB)
	code, stdout, stderr = runCLI(t, c, "memory", "import", "--file", syncFile)
	if code != exitOK || !strings.Contains(stdout, "importadas 1 memorias") {
		t.Fatalf("memory import 1: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, c, "memory", "import", "--file", syncFile)
	if code != exitOK || !strings.Contains(stdout, "importadas 0 memorias (1 omitidas") {
		t.Fatalf("memory import 2 (idempotente): code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestCmdVersionDoctorAndBench(t *testing.T) {
	c := setupDaemonCLI(t)
	const fakeKey = "sk-doctor-must-never-leak-999"
	t.Setenv("MEMWALLET_LLM_API_KEY", fakeKey)

	// version
	code, stdout, stderr := runCLI(t, c, "version")
	if code != exitOK || !strings.Contains(stdout, "memwallet ") {
		t.Fatalf("version: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// doctor (plain + json) sin filtrar API key
	code, stdout, stderr = runCLI(t, c, "doctor")
	if code != exitOK || strings.Contains(stdout, fakeKey) || !strings.Contains(stdout, "api_key_set=true") {
		t.Fatalf("doctor: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, c, "doctor", "--json")
	if code != exitOK || strings.Contains(stdout, fakeKey) {
		t.Fatalf("doctor --json: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var docMap map[string]any
	if err := json.Unmarshal([]byte(stdout), &docMap); err != nil {
		t.Fatalf("doctor --json inválido: %v (%s)", err, stdout)
	}

	// bench sintético (plain + json)
	code, stdout, stderr = runCLI(t, c, "bench")
	if code != exitOK || !strings.Contains(stdout, "PASS") {
		t.Fatalf("bench: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, c, "bench", "--json")
	if code != exitOK {
		t.Fatalf("bench --json: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var benchMap map[string]any
	if err := json.Unmarshal([]byte(stdout), &benchMap); err != nil {
		t.Fatalf("bench --json inválido: %v (%s)", err, stdout)
	}

	// bench --from-db --json contra daemon vivo
	code, stdout, stderr = runCLI(t, c, "bench", "--from-db", "--json")
	if code != exitOK || !strings.Contains(stdout, `"mode": "live"`) {
		t.Fatalf("bench --from-db --json: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// bench --from-db contra puerto cerrado -> exitError
	deadClient := daemon.NewClientWithTimeout("http://127.0.0.1:1", 200*time.Millisecond)
	code, _, stderr = runCLI(t, deadClient, "bench", "--from-db")
	if code != exitError || stderr == "" {
		t.Fatalf("bench --from-db caído: code=%d stderr=%q", code, stderr)
	}
}

func TestCmdStatsDailyAndAutoFrictionHook(t *testing.T) {
	c := setupDaemonCLI(t)
	ctx := context.Background()

	sess := mustCreateSessionCLI(t, c, daemon.CreateSessionRequest{
		ProjectName: "live-proj", RootPath: `c:/repo/live-proj/`, Agent: "claude-code", Model: "kimi-k3",
	})
	if _, err := c.AddRequest(ctx, sess.SessionID, daemon.AddRequestRequest{
		InputTokens: 30_000, OutputTokens: 1_000, CachedTokens: 25_000,
	}); err != nil {
		t.Fatalf("AddRequest: %v", err)
	}

	code, stdout, stderr := runCLI(t, c, "stats", "--daily", "--days", "7")
	if code != exitOK || !strings.Contains(stdout, "FECHA") || !strings.Contains(stdout, "total (1 días)") {
		t.Fatalf("stats --daily: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Probar buildAutoFrictionHook sobre store temp real.
	st, err := store.Open(filepath.Join(t.TempDir(), "hook.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	proj, err := store.NewProjectRepo(st.DB()).UpsertProject(ctx, "live-proj", `C:\repo\live-proj`)
	if err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	epRepo := store.NewEpisodeRepo(st.DB())
	extSvc := extractor.New(llm.NoopClient{})
	memSvc := memory.New(memory.RedactorFunc(redact.Redact), store.NewMemoryRepo(st.DB()), store.NewSessionRepo(st.DB()))
	hook := buildAutoFrictionHook(epRepo, extSvc, memSvc, log.New(io.Discard, "", 0))

	const fakeSecret = "sk-ant-abcdefghijklmnopqrstuvwxyz123456"
	resolvedTrace := filepath.Join(t.TempDir(), "resolved.jsonl")
	jsonl := strings.Join([]string{
		`{"message":{"content":[{"type":"tool_use","id":"1","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"1","is_error":true,"content":"auth fail ` + fakeSecret + `"}]}}`,
		`{"message":{"content":[{"type":"tool_use","id":"2","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"2","is_error":true,"content":"auth fail ` + fakeSecret + `"}]}}`,
		`{"message":{"content":[{"type":"tool_use","id":"3","name":"Edit","input":{"file_path":"a.go"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"3","is_error":false,"content":"ok"}]}}`,
		`{"message":{"content":[{"type":"tool_use","id":"4","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"4","is_error":false,"content":"PASS"}]}}`,
	}, "\n")
	if err := os.WriteFile(resolvedTrace, []byte(jsonl), 0o644); err != nil {
		t.Fatalf("WriteFile resolved: %v", err)
	}
	hookSess, err := store.NewSessionRepo(st.DB()).CreateSession(ctx, store.CreateSessionParams{
		ProjectName: "live-proj", RootPath: proj.RootPath, Agent: "claude-code", Model: "kimi-k3",
	})
	if err != nil {
		t.Fatalf("CreateSession hook: %v", err)
	}
	if err := hook(ctx, claude.SyncedSessionInfo{
		SessionID: hookSess.ID, ProjectID: proj.ID, ProjectName: "live-proj", Cwd: proj.RootPath, TranscriptPath: resolvedTrace,
	}); err != nil {
		t.Fatalf("hook(resolved): %v", err)
	}
	eps, err := epRepo.ListEpisodes(ctx, proj.ID, 10)
	if err != nil || len(eps) != 1 || !eps[0].Resolved {
		t.Fatalf("esperaba 1 episodio resuelto, got (%+v, %v)", eps, err)
	}
	mems, err := memSvc.ProjectMemories(ctx, proj.ID, false)
	if err != nil || len(mems) != 1 || strings.Contains(mems[0].Content, fakeSecret) {
		t.Fatalf("esperaba 1 lección redactada, got (%+v, %v)", mems, err)
	}

	// Traza limpia → cero episodios adicionales.
	cleanTrace := filepath.Join(t.TempDir(), "clean.jsonl")
	if err := os.WriteFile(cleanTrace, []byte(`{"message":{"content":[{"type":"tool_use","id":"1","name":"Read","input":{"file_path":"a.go"}}]}}`+"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile clean: %v", err)
	}
	if err := hook(ctx, claude.SyncedSessionInfo{
		SessionID: hookSess.ID, ProjectID: proj.ID, ProjectName: "live-proj", Cwd: proj.RootPath, TranscriptPath: cleanTrace,
	}); err != nil {
		t.Fatalf("hook(clean): %v", err)
	}
	if epsAfter, _ := epRepo.ListEpisodes(ctx, proj.ID, 10); len(epsAfter) != 1 {
		t.Fatalf("traza limpia no debía crear episodios: %+v", epsAfter)
	}
}

func TestCmdSyncCodexDryRun(t *testing.T) {
	srv, _ := setupDaemonServerCLI(t)
	t.Setenv("MEMWALLET_URL", "http://"+srv.Addr())

	var stdout, stderr bytes.Buffer
	code := run([]string{"sync", "codex", "--dry-run"}, &stdout, &stderr, nil)
	if code != exitOK || !strings.Contains(stdout.String(), "scanned: 0") {
		t.Fatalf("sync codex --dry-run: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}
