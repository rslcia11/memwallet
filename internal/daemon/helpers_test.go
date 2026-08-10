package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"memwallet/internal/daemon"
	"memwallet/internal/memory"
	"memwallet/internal/redact"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// setupDaemon levanta un daemon REAL sobre DB temp (archivo real, no
// :memory: — las PRAGMAs WAL requieren archivo) con el pricing default
// embebido y el redactor real, y devuelve el Server + el Client oficial
// del contrato (RNF-4). Bind en 127.0.0.1:0 (puerto efímero) para tests.
func setupDaemon(t *testing.T) (*daemon.Server, *daemon.Client) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "daemon-test.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	pricing, err := wallet.LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}

	// Composición root igual que cmd/main.go: memory.Service con el
	// redactor real (seam #2, ADR-0006) y los repos concretos del store.
	memSvc := memory.New(memory.RedactorFunc(redact.Redact),
		store.NewMemoryRepo(st.DB()), store.NewSessionRepo(st.DB()))

	srv := daemon.New(daemon.Deps{
		Store:    st,
		Sessions: store.NewSessionRepo(st.DB()),
		Requests: store.NewRequestRepo(st.DB()),
		Projects: store.NewProjectRepo(st.DB()),
		Stats:    store.NewStatsRepo(st.DB()),
		Pricer:   wallet.NewPricer(pricing),
		Memory:   memSvc,
	})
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

// --- helpers del store para queries de verificación ------------------------

// queryInt lee un COUNT(*) de la DB real (verificación RNF-10 en DB).
func queryInt(t *testing.T, st *store.Store, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(sql, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return n
}
