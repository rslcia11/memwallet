package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"memwallet/internal/claude"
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

// openTestStore abre una DB temp real (archivo, no :memory: — las PRAGMAs
// WAL requieren archivo) y devuelve el store + su cleanup.
func openTestStore(t *testing.T) (*store.Store, func()) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "daemon-test.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	return st, func() { _ = st.Close() }
}

// depsForStore arma la composición del daemon para una store ya abierta
// (pricing default embebido + memory.Service con el redactor real + los
// repos concretos del store) SIN Scanner (los setupDaemon* lo inyectan; el
// test de composición nil→panic lo deja en nil a propósito). OpencodeScanner
// SÍ lleva un stub por default (ADR-0016): es requerido por New() y los
// tests de claude no lo ejercitan — setupDaemonWithOpencodeScanner lo
// pisa cuando hace falta.
func depsForStore(t *testing.T, st *store.Store) (daemon.Deps, wallet.Pricing) {
	t.Helper()
	pricing, err := wallet.LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}
	// Composición root igual que cmd/main.go: memory.Service con el
	// redactor real (seam #2, ADR-0006) y los repos concretos del store.
	memSvc := memory.New(memory.RedactorFunc(redact.Redact),
		store.NewMemoryRepo(st.DB()), store.NewSessionRepo(st.DB()))
	sprintSvc := sprint.New(sprint.Deps{
		Sprints:  store.NewSprintRepo(st.DB()),
		Memories: store.NewMemoryRepo(st.DB()),
		Projects: store.NewProjectRepo(st.DB()),
		Pricing:  pricing,
	})
	return daemon.Deps{
		Store:           st,
		Sessions:        store.NewSessionRepo(st.DB()),
		Requests:        store.NewRequestRepo(st.DB()),
		Projects:        store.NewProjectRepo(st.DB()),
		Stats:           store.NewStatsRepo(st.DB()),
		Pricer:          wallet.NewPricer(pricing),
		Memory:          memSvc,
		OpencodeScanner: &stubOpencodeScanner{},
		Sprints:         sprintSvc,
		Episodes:        store.NewEpisodeRepo(st.DB()),
		Extractor:       extractor.New(llm.NoopClient{}),
	}, pricing
}

// startDaemon arranca el Server sobre 127.0.0.1:0 (puerto efímero) con
// shutdown graceful en cleanup y devuelve Server + Client oficial del
// contrato (RNF-4).
func startDaemon(t *testing.T, deps daemon.Deps) (*daemon.Server, *daemon.Client) {
	t.Helper()
	srv := daemon.New(deps)
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return srv, daemon.NewClient("http://" + srv.Addr())
}

// setupDaemonWithScanner levanta un daemon REAL sobre DB temp con el
// scanner INYECTADO (stub para los tests de handler T-10, real para el
// contrato T-13).
func setupDaemonWithScanner(t *testing.T, scanner daemon.ClaudeScanner) (*daemon.Server, *daemon.Client) {
	t.Helper()
	st, cleanup := openTestStore(t)
	t.Cleanup(cleanup)
	deps, _ := depsForStore(t, st)
	deps.Scanner = scanner
	return startDaemon(t, deps)
}

// setupDaemonWithDir levanta un daemon REAL con scanner REAL sobre un dir
// de proyectos temp y devuelve también ese dir (fixture): los tests de
// contrato escriben transcripts ahí y hacen un scan real (T-13).
func setupDaemonWithDir(t *testing.T) (*daemon.Server, *daemon.Client, string) {
	t.Helper()
	st, cleanup := openTestStore(t)
	t.Cleanup(cleanup)
	deps, pricing := depsForStore(t, st)
	projectsDir := filepath.Join(t.TempDir(), "claude", "projects")
	deps.Scanner = claude.NewScanner(claude.ScannerDeps{
		// El MISMO syncer que usa el hook (D1): composición root única.
		Syncer: claude.NewSyncer(claude.SyncDeps{
			Sessions: store.NewSessionRepo(st.DB()),
			Requests: store.NewRequestRepo(st.DB()),
			Pricer:   wallet.NewPricer(pricing),
			Logger:   log.New(io.Discard, "claude/sync: ", 0),
		}),
		Logger:      log.New(io.Discard, "claude/scanner: ", 0),
		ProjectsDir: projectsDir,
	})
	srv, c := startDaemon(t, deps)
	return srv, c, projectsDir
}

// setupDaemon levanta un daemon REAL sobre DB temp (archivo real, no
// :memory: — las PRAGMAs WAL requieren archivo) con el pricing default
// embebido, el redactor real y el scanner REAL sobre un dir temp propio
// (los tests que necesitan escribir transcripts usan setupDaemonWithDir),
// y devuelve el Server + el Client oficial del contrato (RNF-4). Bind en
// 127.0.0.1:0 (puerto efímero) para tests.
func setupDaemon(t *testing.T) (*daemon.Server, *daemon.Client) {
	t.Helper()
	srv, c, _ := setupDaemonWithDir(t)
	return srv, c
}

// stubScanner es un ClaudeScanner fake para los tests de handler (T-10):
// registra las opciones recibidas y devuelve el resultado/error
// configurado. El daemon solo lo consume vía la interfaz (seam ADR-0008).
type stubScanner struct {
	result claude.ScanResult
	err    error
	opts   claude.ScanOptions
}

func (s *stubScanner) Run(_ context.Context, opts claude.ScanOptions) (claude.ScanResult, error) {
	s.opts = opts
	return s.result, s.err
}

// stubOpencodeScanner es el homólogo de stubScanner para el backfill de
// opencode.db (ADR-0016): registra las opciones recibidas y devuelve el
// resultado/error configurado.
type stubOpencodeScanner struct {
	result opencode.ScanResult
	err    error
	opts   opencode.ScanOptions
}

func (s *stubOpencodeScanner) Run(_ context.Context, opts opencode.ScanOptions) (opencode.ScanResult, error) {
	s.opts = opts
	return s.result, s.err
}

// setupDaemonWithOpencodeScanner levanta un daemon REAL sobre DB temp con
// el OpencodeScanner INYECTADO (stub para los tests de handler, ADR-0016).
func setupDaemonWithOpencodeScanner(t *testing.T, scanner daemon.OpencodeScanner) (*daemon.Server, *daemon.Client) {
	t.Helper()
	st, cleanup := openTestStore(t)
	t.Cleanup(cleanup)
	deps, _ := depsForStore(t, st)
	deps.Scanner = &stubScanner{}
	deps.OpencodeScanner = scanner
	return startDaemon(t, deps)
}

// mustCreateSession crea una sesión vía Client y falla el test si no da
// 201. Devuelve la respuesta del contrato.
func mustCreateSession(t *testing.T, c *daemon.Client, req daemon.CreateSessionRequest) daemon.SessionResponse {
	t.Helper()
	sess, err := c.CreateSession(context.Background(), req)
	if err != nil {
		t.Fatalf("CreateSession(%+v) error = %v", req, err)
	}
	if sess.SessionID == 0 || sess.ProjectID == 0 || sess.StartedAt.IsZero() {
		t.Fatalf("CreateSession response incompleta: %+v", sess)
	}
	return sess
}

// mustCloseSession cierra una sesión con nota vía Client.
func mustCloseSession(t *testing.T, c *daemon.Client, sessionID int64, note string) daemon.CloseResponse {
	t.Helper()
	closeResp, err := c.CloseSession(context.Background(), sessionID, note)
	if err != nil {
		t.Fatalf("CloseSession(%d) error = %v", sessionID, err)
	}
	return closeResp
}

// rawJSON hace un request HTTP crudo al daemon y devuelve status + body
// (los tests de shape del contrato no pasan por el Client: decodifican
// con DisallowUnknownFields para CONGELAR el wire format).
func rawJSON(t *testing.T, addr, method, path string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://"+addr+path, rd)
	if err != nil {
		t.Fatalf("NewRequest(%s %s): %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, b
}

// strictDecode decodifica body en out con DisallowUnknownFields: cualquier
// campo extra en el wire rompe el test — CONGELA el contrato (RNF-4).
func strictDecode[T any](t *testing.T, body []byte, out *T) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		t.Fatalf("strict decode: %v\nbody: %s", err, body)
	}
}

// approx compara floats con tolerancia (el costo viene de float64).
func approx(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-9
}

// --- fixtures de transcripts (T-12, T-13) -----------------------------------

// initLine construye la línea `subtype:"init"` del transcript de CC (D9):
// el cwd de la primera línea no-`memory/` es la raíz aproximada del
// proyecto. ts en RFC3339Nano.
func initLine(cwd, ts string) string {
	return fmt.Sprintf(
		`{"type":"system","subtype":"init","cwd":%q,"timestamp":%q}`,
		cwd, ts)
}

// assistantLineTS construye una línea de turno assistant con timestamp
// RFC3339Nano (G1: los turnos del backfill llevan su día real). keys son
// pares opcionales [requestId, message.id] (mismo patrón que el paquete
// claude).
func assistantLineTS(model, ts string, input, cacheRead, cacheCreation, output int, keys ...string) string {
	reqID, msgID := "", ""
	if len(keys) > 0 {
		reqID = keys[0]
	}
	if len(keys) > 1 {
		msgID = keys[1]
	}
	return fmt.Sprintf(
		`{"type":"assistant","requestId":%q,"timestamp":%q,"message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d,"output_tokens":%d}}}`,
		reqID, ts, msgID, model, input, cacheRead, cacheCreation, output)
}

// writeTranscript escribe las líneas a <projectsDir>/<proyecto>/<sessionID>.jsonl
// y devuelve el path (fixture del scan real: el glob del scanner es
// <dir>/*/*.jsonl, SOLO main — G6).
func writeTranscript(t *testing.T, projectsDir, project, sessionID string, lines []string) string {
	t.Helper()
	projectDir := filepath.Join(projectsDir, project)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", projectDir, err)
	}
	path := filepath.Join(projectDir, sessionID+".jsonl")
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
