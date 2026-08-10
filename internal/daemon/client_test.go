package daemon_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"memwallet/internal/daemon"
)

// TestClientRoundTrip cubre T-16: el Client oficial del contrato (RNF-4)
// materializa los 8 endpoints tipados. Cada método decodifica la response
// del daemon real en el DTO del contrato.
func TestClientRoundTrip(t *testing.T) {
	_, c := setupDaemon(t)
	ctx := context.Background()

	t.Run("Health", func(t *testing.T) {
		h, err := c.Health(ctx)
		if err != nil {
			t.Fatalf("Health() error = %v", err)
		}
		if h.Status != "ok" || h.Version != "0.1.0" || h.DB != "ok" {
			t.Errorf("Health() = %+v", h)
		}
	})

	t.Run("CreateSession + AddRequest + CloseSession + LatestContext", func(t *testing.T) {
		sess, err := c.CreateSession(ctx, daemon.CreateSessionRequest{
			ProjectName: "personal", RootPath: `C:\projects\personal`,
			Agent: "opencode", Model: "kimi-k3",
		})
		if err != nil {
			t.Fatalf("CreateSession() error = %v", err)
		}

		req, err := c.AddRequest(ctx, sess.SessionID,
			daemon.AddRequestRequest{InputTokens: 120000, OutputTokens: 800, CachedTokens: 90000})
		if err != nil {
			t.Fatalf("AddRequest() error = %v", err)
		}
		if req.RequestID == 0 || req.CostUSD == nil || !req.CacheHit || req.ModelUsed != "kimi-k3" {
			t.Errorf("AddRequest() = %+v", req)
		}

		cr, err := c.CloseSession(ctx, sess.SessionID, "nota de cierre del client test")
		if err != nil {
			t.Fatalf("CloseSession() error = %v", err)
		}
		if cr.SessionID != sess.SessionID || cr.ContextNoteID == nil || cr.EndedAt.IsZero() {
			t.Errorf("CloseSession() = %+v", cr)
		}

		env, err := c.LatestContext(ctx, `C:\projects\personal`)
		if err != nil {
			t.Fatalf("LatestContext() error = %v", err)
		}
		if env.Manifest.Count != 1 || len(env.Dynamic) != 1 {
			t.Errorf("envelope = %+v, want 1 nota en dynamic", env)
		}
	})

	t.Run("SaveMemory + ListMemories + Stats", func(t *testing.T) {
		sess, err := c.CreateSession(ctx, daemon.CreateSessionRequest{
			ProjectName: "otro", RootPath: `C:\projects\otro`,
			Agent: "opencode", Model: "kimi-k3",
		})
		if err != nil {
			t.Fatalf("CreateSession() error = %v", err)
		}

		m, err := c.SaveMemory(ctx, daemon.SaveMemoryRequest{
			ProjectName: "otro", RootPath: `C:\projects\otro`,
			Content: "nota del client", Tags: []string{"test"},
		})
		if err != nil {
			t.Fatalf("SaveMemory() error = %v", err)
		}
		if m.MemoryID == 0 || m.ContentRedacted != "nota del client" {
			t.Errorf("SaveMemory() = %+v", m)
		}

		list, err := c.ListMemories(ctx, daemon.ListMemoriesQuery{
			ProjectID: &sess.ProjectID, Type: "fact", Scope: "session",
		})
		if err != nil {
			t.Fatalf("ListMemories() error = %v", err)
		}
		if list.Total != 1 || len(list.Memories) != 1 || list.Memories[0].ID != m.MemoryID {
			t.Errorf("ListMemories() = %+v", list)
		}

		st, err := c.Stats(ctx, daemon.StatsQuery{})
		if err != nil {
			t.Fatalf("Stats() error = %v", err)
		}
		// La DB la comparten los dos subtests: 1 request total (subtest 1),
		// 1 sesión con requests y 1 proyecto con requests — "otro" no
		// registró requests y by_* solo incluye los que tienen costo.
		if st.Totals.Requests != 1 || len(st.BySession) != 1 || len(st.ByProject) != 1 {
			t.Errorf("Stats() = %+v", st)
		}
	})
}

// TestClientAPIError cubre el mapeo de errores del contrato: un 4xx del
// daemon se materializa como *daemon.APIError con code/message/status.
func TestClientAPIError(t *testing.T) {
	srv, c := setupDaemon(t)
	_ = srv

	_, err := c.AddRequest(context.Background(), 999999,
		daemon.AddRequestRequest{InputTokens: 1})
	var apiErr *daemon.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v (%T), want *daemon.APIError", err, err)
	}
	if apiErr.Status != http.StatusNotFound || apiErr.Code != "not_found" || apiErr.Message == "" {
		t.Errorf("APIError = %+v, want 404/not_found con message", apiErr)
	}
}

// TestClientDefaultURL cubre la resolución de la base URL por env
// (MEMWALLET_URL con default http://127.0.0.1:4141, ADR-0001/RNF-7).
func TestClientDefaultURL(t *testing.T) {
	t.Setenv("MEMWALLET_URL", "")
	if got := daemon.DefaultURL(); got != "http://127.0.0.1:4141" {
		t.Errorf("DefaultURL() = %q, want default loopback", got)
	}
	t.Setenv("MEMWALLET_URL", "http://127.0.0.1:9999/")
	if got := daemon.DefaultURL(); got != "http://127.0.0.1:9999" {
		t.Errorf("DefaultURL() = %q, want env sin slash final", got)
	}
}
