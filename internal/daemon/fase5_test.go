package daemon_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"memwallet/internal/daemon"
)

func TestFase5_DailyStatsProjectsAndWebUI(t *testing.T) {
	ctx := context.Background()
	srv, c := setupDaemon(t)

	sess, err := c.CreateSession(ctx, daemon.CreateSessionRequest{
		ProjectName: "kadapa-connect",
		RootPath:    `c:/Users/Dev/kadapa-connect/`,
		Agent:       "opencode",
		Model:       "kimi-k3",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := c.AddRequest(ctx, sess.SessionID, daemon.AddRequestRequest{
		InputTokens:  40_000,
		OutputTokens: 1_000,
		CachedTokens: 35_000,
	}); err != nil {
		t.Fatalf("AddRequest: %v", err)
	}

	// GET /v1/projects
	projs, err := c.ListProjects(ctx)
	if err != nil || projs.Total != 1 || projs.Projects[0].Name != "kadapa-connect" {
		t.Fatalf("ListProjects = (%+v, %v)", projs, err)
	}

	// GET /v1/stats/daily
	daily, err := c.DailyStats(ctx, &sess.ProjectID, 7)
	if err != nil || daily.TotalDays != 1 || daily.Days[0].IORatio != 40 {
		t.Fatalf("DailyStats = (%+v, %v)", daily, err)
	}
	if rendered := daemon.RenderDailyStats(daily); !strings.Contains(rendered, "FECHA") || !strings.Contains(rendered, "total (1 días)") {
		t.Fatalf("RenderDailyStats inesperado: %s", rendered)
	}

	// GET / (dashboard embebido offline + headers de seguridad)
	resp, err := http.Get("http://" + srv.Addr() + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("CSP ausente o débil: %q", csp)
	}
	if xfo := resp.Header.Get("X-Frame-Options"); xfo != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", xfo)
	}
	if xcto := resp.Header.Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", xcto)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	body := strings.ToLower(string(bodyBytes))
	for _, forbidden := range []string{`src="http`, `href="http`, "cdn.", "unpkg.", "jsdelivr", "fonts.googleapis"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("Web UI contiene referencia externa prohibida %q", forbidden)
		}
	}
}
